package resolvers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strings"

	"github.com/ardiandideyashidiq/ikan-kod/internal/media"
	"github.com/ardiandideyashidiq/ikan-kod/internal/media/extractors"
	"github.com/ardiandideyashidiq/ikan-kod/internal/media/registry"
)

var (
	xHostRe   = regexp.MustCompile(`(?i)^https?://(?:www\.|mobile\.)?(?:x|twitter|fxtwitter|vxtwitter|fixupx|fixvx)\.com/`)
	xStatusRe = regexp.MustCompile(`/status/(\d+)`)
)

// XResolver resolves X/Twitter posts via the public syndication endpoint.
type XResolver struct{}

func (XResolver) Name() string            { return "x-syndication" }
func (XResolver) Platform() media.Platform { return media.PlatformX }
func (XResolver) CanHandle(rawURL string) bool {
	return xHostRe.MatchString(rawURL) && xStatusRe.MatchString(rawURL)
}

func (XResolver) Resolve(ctx context.Context, rctx *registry.ResolveContext, rawURL string) (*media.MediaResult, error) {
	m := xStatusRe.FindStringSubmatch(rawURL)
	if len(m) < 2 {
		return nil, media.ErrUnsupportedURL
	}
	tweetID := m[1]

	tokBytes := make([]byte, 4)
	_, _ = rand.Read(tokBytes)
	q := url.Values{
		"id":    {tweetID},
		"lang":  {"en"},
		"token": {hex.EncodeToString(tokBytes)},
	}
	endpoint := "https://cdn.syndication.twimg.com/tweet-result?" + q.Encode()

	headers := map[string]string{
		"Accept": "application/json",
	}
	if cookieHdr := rctx.Cookies.CookieHeader(string(media.PlatformX)); cookieHdr != "" {
		headers["Cookie"] = cookieHdr
	}

	resp, err := rctx.Client.Get(ctx, endpoint, headers)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("syndication HTTP %d", resp.StatusCode)
	}

	var payload struct {
		Text              string `json:"text"`
		FavoriteCount     int64  `json:"favorite_count"`
		ConversationCount int64  `json:"conversation_count"`
		User              struct {
			Name       string `json:"name"`
			ScreenName string `json:"screen_name"`
		} `json:"user"`
		MediaDetails []struct {
			MediaURLHTTPS string `json:"media_url_https"`
			VideoInfo     *struct {
				Variants []struct {
					Bitrate     int    `json:"bitrate"`
					ContentType string `json:"content_type"`
					URL         string `json:"url"`
				} `json:"variants"`
			} `json:"video_info"`
		} `json:"mediaDetails"`
	}
	if err := json.Unmarshal(resp.Body, &payload); err != nil {
		return nil, err
	}

	seen := make(map[string]struct{})
	var items []media.MediaItem
	for idx, md := range payload.MediaDetails {
		var chosen string
		kind := media.KindImage
		ext := ".jpg"

		if md.VideoInfo != nil {
			bestBitrate := -1
			for _, v := range md.VideoInfo.Variants {
				if v.ContentType == "video/mp4" && v.URL != "" && v.Bitrate >= bestBitrate {
					bestBitrate = v.Bitrate
					chosen = html.UnescapeString(v.URL)
					kind = media.KindVideo
					ext = ".mp4"
				}
			}
		}
		if chosen == "" && md.MediaURLHTTPS != "" {
			chosen = html.UnescapeString(md.MediaURLHTTPS)
		}
		if !strings.HasPrefix(chosen, "http") {
			continue
		}
		if _, dup := seen[chosen]; dup {
			continue
		}
		seen[chosen] = struct{}{}

		items = append(items, media.MediaItem{
			Kind:     kind,
			URL:      chosen,
			Filename: fmt.Sprintf("x_%s_%d%s", tweetID, idx, ext),
			Headers:  map[string]string{"Referer": "https://twitter.com/"},
		})
	}

	if len(items) == 0 {
		return nil, media.ErrNoMedia
	}

	author := payload.User.ScreenName
	if author != "" {
		author = "@" + author
	} else {
		author = payload.User.Name
	}
	return &media.MediaResult{
		Platform:  media.PlatformX,
		SourceURL: rawURL,
		Resolver:  "x-syndication",
		Author:    author,
		Caption:   extractors.CleanCaption(payload.Text),
		Stats: media.MediaStats{
			Likes:    payload.FavoriteCount,
			Comments: payload.ConversationCount,
		},
		Items: items,
	}, nil
}

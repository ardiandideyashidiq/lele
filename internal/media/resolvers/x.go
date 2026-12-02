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

	"github.com/ardiandideyashidiq/lele/internal/media"
	"github.com/ardiandideyashidiq/lele/internal/media/extractors"
	"github.com/ardiandideyashidiq/lele/internal/media/registry"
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
		if rctx.Settings.AllowThirdParty {
			if fb, fbErr := fetchFXTwitter(ctx, rctx, rawURL, tweetID); fbErr == nil && fb != nil {
				return fb, nil
			}
		}
		return nil, err
	}
	if resp.StatusCode != 200 {
		if rctx.Settings.AllowThirdParty {
			if fb, fbErr := fetchFXTwitter(ctx, rctx, rawURL, tweetID); fbErr == nil && fb != nil {
				return fb, nil
			}
		}
		return nil, fmt.Errorf("syndication HTTP %d", resp.StatusCode)
	}

	type syndMediaDetail struct {
		MediaURLHTTPS string `json:"media_url_https"`
		OriginalInfo  struct {
			Width  int `json:"width"`
			Height int `json:"height"`
		} `json:"original_info"`
		VideoInfo *struct {
			DurationMillis int64 `json:"duration_millis"`
			Variants       []struct {
				Bitrate     int    `json:"bitrate"`
				ContentType string `json:"content_type"`
				URL         string `json:"url"`
			} `json:"variants"`
		} `json:"video_info"`
	}

	var payload struct {
		Text              string `json:"text"`
		FavoriteCount     int64  `json:"favorite_count"`
		ConversationCount int64  `json:"conversation_count"`
		RetweetCount      int64  `json:"retweet_count"`
		Views             *struct {
			Count any `json:"count"`
		} `json:"views"`
		User struct {
			Name       string `json:"name"`
			ScreenName string `json:"screen_name"`
		} `json:"user"`
		MediaDetails []syndMediaDetail `json:"mediaDetails"`
		QuotedTweet  *struct {
			Text         string            `json:"text"`
			MediaDetails []syndMediaDetail `json:"mediaDetails"`
		} `json:"quoted_tweet"`
	}
	if err := json.Unmarshal(resp.Body, &payload); err != nil {
		return nil, err
	}

	details := payload.MediaDetails
	if len(details) == 0 && payload.QuotedTweet != nil {
		details = payload.QuotedTweet.MediaDetails
	}

	seen := make(map[string]struct{})
	var items []media.MediaItem
	for idx, md := range details {
		var chosen string
		kind := media.KindImage
		ext := ".jpg"
		var duration float64

		if md.VideoInfo != nil {
			if md.VideoInfo.DurationMillis > 0 {
				duration = float64(md.VideoInfo.DurationMillis) / 1000.0
			}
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
			Width:    md.OriginalInfo.Width,
			Height:   md.OriginalInfo.Height,
			Duration: duration,
			Headers:  map[string]string{"Referer": "https://twitter.com/"},
		})
	}

	caption := extractors.CleanCaption(payload.Text)
	if len(items) == 0 {
		if rctx.Settings.AllowThirdParty {
			if fb, fbErr := fetchFXTwitter(ctx, rctx, rawURL, tweetID); fbErr == nil && fb != nil && len(fb.Items) > 0 {
				return fb, nil
			}
		}
		if caption == "" {
			return nil, media.ErrNoMedia
		}
	}

	author := payload.User.ScreenName
	if author != "" {
		author = "@" + author
	} else {
		author = payload.User.Name
	}
	var views int64
	if payload.Views != nil {
		views = toInt64(payload.Views.Count)
	}
	return &media.MediaResult{
		Platform:  media.PlatformX,
		SourceURL: rawURL,
		Resolver:  "x-syndication",
		Author:    author,
		Caption:   caption,
		Stats: media.MediaStats{
			Likes:    payload.FavoriteCount,
			Comments: payload.ConversationCount,
			Shares:   payload.RetweetCount,
			Views:    views,
		},
		Items: items,
	}, nil
}

func fetchFXTwitter(ctx context.Context, rctx *registry.ResolveContext, rawURL, tweetID string) (*media.MediaResult, error) {
	resp, err := rctx.Client.Get(ctx, "https://api.fxtwitter.com/status/"+tweetID, map[string]string{
		"Accept": "application/json",
	})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("fxtwitter HTTP %d", resp.StatusCode)
	}
	var out struct {
		Code  int `json:"code"`
		Tweet struct {
			Text     string `json:"text"`
			Likes    int64  `json:"likes"`
			Replies  int64  `json:"replies"`
			Retweets int64  `json:"retweets"`
			Views    int64  `json:"views"`
			Author   struct {
				Name       string `json:"name"`
				ScreenName string `json:"screen_name"`
			} `json:"author"`
			Media *struct {
				All []struct {
					Type     string  `json:"type"`
					URL      string  `json:"url"`
					Width    int     `json:"width"`
					Height   int     `json:"height"`
					Duration float64 `json:"duration"`
				} `json:"all"`
			} `json:"media"`
		} `json:"tweet"`
	}
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		return nil, err
	}
	var items []media.MediaItem
	if out.Tweet.Media != nil {
		for idx, m := range out.Tweet.Media.All {
			if !strings.HasPrefix(m.URL, "http") {
				continue
			}
			kind := media.KindImage
			ext := ".jpg"
			if m.Type == "video" || m.Type == "gif" {
				kind = media.KindVideo
				ext = ".mp4"
			}
			items = append(items, media.MediaItem{
				Kind:     kind,
				URL:      m.URL,
				Filename: fmt.Sprintf("x_%s_%d%s", tweetID, idx, ext),
				Width:    m.Width,
				Height:   m.Height,
				Duration: m.Duration,
				Headers:  map[string]string{"Referer": "https://twitter.com/"},
			})
		}
	}
	caption := extractors.CleanCaption(out.Tweet.Text)
	if len(items) == 0 && caption == "" {
		return nil, media.ErrNoMedia
	}

	author := out.Tweet.Author.ScreenName
	if author != "" {
		author = "@" + author
	} else {
		author = out.Tweet.Author.Name
	}
	return &media.MediaResult{
		Platform:  media.PlatformX,
		SourceURL: rawURL,
		Resolver:  "x-fxtwitter-fallback",
		Author:    author,
		Caption:   caption,
		Stats: media.MediaStats{
			Likes:    out.Tweet.Likes,
			Comments: out.Tweet.Replies,
			Shares:   out.Tweet.Retweets,
			Views:    out.Tweet.Views,
		},
		Items: items,
	}, nil
}

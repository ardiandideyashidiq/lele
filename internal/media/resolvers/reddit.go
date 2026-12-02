package resolvers

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"

	"github.com/ardiandideyashidiq/lele/internal/media"
	"github.com/ardiandideyashidiq/lele/internal/media/extractors"
	"github.com/ardiandideyashidiq/lele/internal/media/registry"
)

var (
	redditHostRe       = regexp.MustCompile(`(?i)^https?://(?:(?:www|old|new|m|v|i)\.)?(?:reddit|redd|rxddit|vxreddit)\.(?:com|it)/`)
	redditMirrorRe     = regexp.MustCompile(`(?i)^(https?://)(?:www\.)?(?:rxddit|vxreddit)\.com/`)
	redditCommentsRe   = regexp.MustCompile(`(?i)/comments/([a-z0-9]+)(?:[/?#]|$)`)
	ogMetaRe           = regexp.MustCompile(`(?i)<meta[^>]+property=["'](og:[^"']+)["'][^>]+content=["']([^"']*)["']`)
	vxAuthorSubRe      = regexp.MustCompile(`(?i)(u/[^\s-]+)\s+on\s+(r/[^\s-]+)`)
	vxLikesRe          = regexp.MustCompile(`⬆️\s*([\d,.]+[KkMm]?)`)
	vxCommentsRe       = regexp.MustCompile(`💬\s*([\d,.]+[KkMm]?)`)
)

const (
	redditUA   = "go:lele:0.1 (by /u/anonymous)"
	vxRedditUA = "Mozilla/5.0 (compatible; Discordbot/2.0; +https://discordapp.com)"
)

// RedditResolver resolves Reddit posts via old.reddit.com JSON API.
type RedditResolver struct{}

func (RedditResolver) Name() string            { return "reddit-json" }
func (RedditResolver) Platform() media.Platform { return media.PlatformReddit }
func (RedditResolver) CanHandle(rawURL string) bool {
	return redditHostRe.MatchString(rawURL)
}

func (RedditResolver) Resolve(ctx context.Context, rctx *registry.ResolveContext, rawURL string) (*media.MediaResult, error) {
	u := redditMirrorRe.ReplaceAllString(rawURL, "${1}www.reddit.com/")
	m := redditCommentsRe.FindStringSubmatch(u)
	if len(m) < 2 {
		// Expand /s/ share links or redd.it shortlinks using Firefox TLS SSR client.
		var expHeaders map[string]string
		if rctx != nil && rctx.Cookies != nil {
			if cookieHdr := rctx.Cookies.CookieHeader(string(media.PlatformReddit)); cookieHdr != "" {
				expHeaders = map[string]string{"Cookie": cookieHdr}
			}
		}
		if expResp, expErr := rctx.Client.GetSSR(ctx, u, expHeaders); expErr == nil {
			if expResp.URL != "" {
				m = redditCommentsRe.FindStringSubmatch(expResp.URL)
			}
			if len(m) < 2 {
				if loc := expResp.Headers.Get("Location"); loc != "" {
					m = redditCommentsRe.FindStringSubmatch(loc)
				}
			}
			if len(m) < 2 {
				m = redditCommentsRe.FindStringSubmatch(string(expResp.Body))
			}
		}
	}
	if len(m) < 2 {
		return nil, media.ErrUnsupportedURL
	}
	postID := m[1]
	endpoint := fmt.Sprintf("https://old.reddit.com/comments/%s/.json?raw_json=1&limit=1&depth=0", postID)

	headers := map[string]string{
		"User-Agent": redditUA,
		"Accept":     "application/json",
	}
	if rctx != nil && rctx.Cookies != nil {
		if cookieHdr := rctx.Cookies.CookieHeader(string(media.PlatformReddit)); cookieHdr != "" {
			headers["Cookie"] = cookieHdr
		}
	}

	resp, err := rctx.Client.Get(ctx, endpoint, headers)
	if err != nil || resp.StatusCode != 200 {
		if fb, fbErr := resolveVxRedditOG(ctx, rctx, rawURL, postID); fbErr == nil {
			return fb, nil
		}
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == 429 {
			return nil, media.ErrRateLimited
		}
		return nil, fmt.Errorf("reddit HTTP %d", resp.StatusCode)
	}

	var listings []struct {
		Data struct {
			Children []struct {
				Data map[string]any `json:"data"`
			} `json:"children"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.Body, &listings); err != nil || len(listings) == 0 || len(listings[0].Data.Children) == 0 {
		return nil, media.ErrNoMedia
	}

	post := listings[0].Data.Children[0].Data
	title, _ := post["title"].(string)
	selftext, _ := post["selftext"].(string)

	items := extractRedditMedia(post, postID)

	// Crosspost fallback: if the crosspost itself carries no media, inspect crosspost_parent_list[0].
	if parents, ok := post["crosspost_parent_list"].([]any); ok && len(parents) > 0 {
		if parent, ok := parents[0].(map[string]any); ok {
			if len(items) == 0 {
				items = extractRedditMedia(parent, postID)
			}
			if selftext == "" {
				selftext, _ = parent["selftext"].(string)
			}
		}
	}

	// Fallback to vxreddit OpenGraph if JSON had no media
	if len(items) == 0 {
		if fb, fbErr := resolveVxRedditOG(ctx, rctx, rawURL, postID); fbErr == nil {
			return fb, nil
		}
		if strings.TrimSpace(title) == "" && strings.TrimSpace(selftext) == "" {
			return nil, media.ErrNoMedia
		}
	}

	author, _ := post["author"].(string)
	sub, _ := post["subreddit"].(string)
	switch {
	case sub != "" && author != "":
		author = fmt.Sprintf("r/%s · u/%s", sub, author)
	case author != "":
		author = "u/" + author
	case sub != "":
		author = "r/" + sub
	}

	ups, _ := post["ups"].(float64)
	if ups == 0 {
		ups, _ = post["score"].(float64)
	}
	numComments, _ := post["num_comments"].(float64)
	numCrossposts, _ := post["num_crossposts"].(float64)
	viewCount, _ := post["view_count"].(float64)

	return &media.MediaResult{
		Platform:    media.PlatformReddit,
		SourceURL:   rawURL,
		Resolver:    "reddit-json",
		Title:       extractors.CleanCaption(title),
		Author:      author,
		Caption:     extractors.CleanCaption(title),
		Description: extractors.CleanCaption(selftext),
		Stats: media.MediaStats{
			Likes:    int64(ups),
			Comments: int64(numComments),
			Shares:   int64(numCrossposts),
			Views:    int64(viewCount),
		},
		Items: items,
	}, nil
}

func extractRedditMedia(post map[string]any, postID string) []media.MediaItem {
	var items []media.MediaItem

	// 1. Reddit hosted video (secure_media, media, or preview.reddit_video_preview)
	rv := digMap(post, "secure_media", "reddit_video")
	if rv == nil {
		rv = digMap(post, "media", "reddit_video")
	}
	if rv == nil {
		rv = digMap(post, "preview", "reddit_video_preview")
	}
	if rv != nil {
		if fb, ok := rv["fallback_url"].(string); ok && strings.HasPrefix(fb, "http") {
			w, _ := rv["width"].(float64)
			h, _ := rv["height"].(float64)
			items = append(items, media.MediaItem{
				Kind:     media.KindVideo,
				URL:      html.UnescapeString(fb),
				Filename: fmt.Sprintf("reddit_%s.mp4", postID),
				Width:    int(w),
				Height:   int(h),
			})
		}
	}

	// 2. Reddit gallery (gallery_data + media_metadata)
	if len(items) == 0 {
		if meta, ok := post["media_metadata"].(map[string]any); ok && len(meta) > 0 {
			var order []string
			if gd := digMap(post, "gallery_data"); gd != nil {
				if rawItems, ok := gd["items"].([]any); ok {
					for _, ri := range rawItems {
						if im, ok := ri.(map[string]any); ok {
							if id, ok := im["media_id"].(string); ok && id != "" {
								order = append(order, id)
							}
						}
					}
				}
			}
			if len(order) == 0 {
				for k := range meta {
					order = append(order, k)
				}
			}
			for _, id := range order {
				entry, ok := meta[id].(map[string]any)
				if !ok {
					continue
				}
				src := digMap(entry, "s")
				if src == nil {
					continue
				}
				kind := media.KindImage
				ext := "jpg"
				u, _ := src["u"].(string)
				if u == "" {
					if mp4, ok := src["mp4"].(string); ok && mp4 != "" {
						u = mp4
						kind = media.KindVideo
						ext = "mp4"
					} else {
						u, _ = src["gif"].(string)
						ext = "gif"
					}
				}
				u = html.UnescapeString(u)
				if !strings.HasPrefix(u, "http") {
					continue
				}
				w, _ := src["x"].(float64)
				h, _ := src["y"].(float64)
				items = append(items, media.MediaItem{
					Kind:     kind,
					URL:      u,
					Filename: fmt.Sprintf("reddit_%s_%02d.%s", postID, len(items), ext),
					Width:    int(w),
					Height:   int(h),
				})
				if len(items) >= 10 {
					break
				}
			}
		}
	}

	// 3. Direct image/video URL
	if len(items) == 0 {
		direct, _ := post["url_overridden_by_dest"].(string)
		if direct == "" {
			direct, _ = post["url"].(string)
		}
		if strings.HasPrefix(direct, "http") {
			lower := strings.ToLower(direct)
			switch {
			case strings.Contains(lower, ".mp4"):
				items = append(items, media.MediaItem{
					Kind:     media.KindVideo,
					URL:      html.UnescapeString(direct),
					Filename: fmt.Sprintf("reddit_%s.mp4", postID),
				})
			case strings.Contains(lower, ".jpg"), strings.Contains(lower, ".jpeg"),
				strings.Contains(lower, ".png"), strings.Contains(lower, ".gif"),
				strings.Contains(lower, ".webp"):
				items = append(items, media.MediaItem{
					Kind:     media.KindImage,
					URL:      html.UnescapeString(direct),
					Filename: fmt.Sprintf("reddit_%s.jpg", postID),
				})
			}
		}
	}

	// 4. Preview image fallback
	if len(items) == 0 {
		if prev := digMap(post, "preview"); prev != nil {
			if imgs, ok := prev["images"].([]any); ok && len(imgs) > 0 {
				if first, ok := imgs[0].(map[string]any); ok {
					if src := digMap(first, "source"); src != nil {
						if u, ok := src["url"].(string); ok && strings.HasPrefix(u, "http") {
							w, _ := src["width"].(float64)
							h, _ := src["height"].(float64)
							items = append(items, media.MediaItem{
								Kind:     media.KindImage,
								URL:      html.UnescapeString(u),
								Filename: fmt.Sprintf("reddit_%s.jpg", postID),
								Width:    int(w),
								Height:   int(h),
							})
						}
					}
				}
			}
		}
	}

	return items
}

func resolveVxRedditOG(ctx context.Context, rctx *registry.ResolveContext, rawURL, postID string) (*media.MediaResult, error) {
	endpoint := fmt.Sprintf("https://vxreddit.com/comments/%s", postID)
	resp, err := rctx.Client.Get(ctx, endpoint, map[string]string{
		"User-Agent": vxRedditUA,
		"Accept":     "text/html",
	})
	if err != nil || resp.StatusCode != 200 {
		return nil, media.ErrNoMedia
	}

	og := make(map[string]string)
	for _, mm := range ogMetaRe.FindAllStringSubmatch(string(resp.Body), -1) {
		og[strings.ToLower(mm[1])] = html.UnescapeString(mm[2])
	}

	var items []media.MediaItem
	if v := og["og:video"]; strings.HasPrefix(v, "http") {
		items = append(items, media.MediaItem{
			Kind:     media.KindVideo,
			URL:      v,
			Filename: fmt.Sprintf("reddit_%s.mp4", postID),
		})
	} else if img := og["og:image"]; strings.HasPrefix(img, "http") {
		items = append(items, media.MediaItem{
			Kind:     media.KindImage,
			URL:      img,
			Filename: fmt.Sprintf("reddit_%s.jpg", postID),
		})
	}
	if len(items) == 0 {
		return nil, media.ErrNoMedia
	}

	title := extractors.CleanCaption(og["og:title"])
	desc := extractors.CleanCaption(og["og:description"])
	siteName := og["og:site_name"]

	var author string
	if am := vxAuthorSubRe.FindStringSubmatch(siteName); len(am) >= 3 {
		author = fmt.Sprintf("%s · %s", am[2], am[1])
	}
	var stats media.MediaStats
	if lm := vxLikesRe.FindStringSubmatch(siteName); len(lm) >= 2 {
		stats.Likes = parseCompactCount(lm[1])
	}
	if cm := vxCommentsRe.FindStringSubmatch(siteName); len(cm) >= 2 {
		stats.Comments = parseCompactCount(cm[1])
	}

	return &media.MediaResult{
		Platform:    media.PlatformReddit,
		SourceURL:   rawURL,
		Resolver:    "vxreddit-og",
		Title:       title,
		Author:      author,
		Caption:     title,
		Description: desc,
		Stats:       stats,
		Items:       items,
	}, nil
}

func parseCompactCount(s string) int64 {
	s = strings.TrimSpace(strings.ReplaceAll(s, ",", ""))
	if s == "" {
		return 0
	}
	mult := 1.0
	last := s[len(s)-1]
	switch last {
	case 'K', 'k':
		mult = 1e3
		s = s[:len(s)-1]
	case 'M', 'm':
		mult = 1e6
		s = s[:len(s)-1]
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return int64(v * mult)
}

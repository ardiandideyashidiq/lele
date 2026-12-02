package resolvers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/ardiandideyashidiq/lele/internal/media"
	"github.com/ardiandideyashidiq/lele/internal/media/extractors"
	"github.com/ardiandideyashidiq/lele/internal/media/registry"
)

var (
	ttHostRe        = regexp.MustCompile(`(?i)^https?://(?:(?:www|m|vm|vt|t)\.)?(?:tiktok|vxtiktok|tnktok|tfxktok)\.com/`)
	ttMirrorRe      = regexp.MustCompile(`(?i)^(https?://)(?:(?:www|m)\.)?(?:vxtiktok|tnktok|tfxktok)\.com/`)
	ttMobileRe      = regexp.MustCompile(`(?i)^(https?://)m\.tiktok\.com/`)
	ttShortMirrorRe = regexp.MustCompile(`(?i)^(https?://)(vm|vt|t)\.(?:vxtiktok|tnktok|tfxktok)\.com/`)
)

// TikTokResolver resolves TikTok videos via early-abort SSR and optional tikwm fallback.
type TikTokResolver struct{}

func (TikTokResolver) Name() string            { return "tiktok-ssr" }
func (TikTokResolver) Platform() media.Platform { return media.PlatformTikTok }
func (TikTokResolver) CanHandle(rawURL string) bool {
	return ttHostRe.MatchString(rawURL)
}

func (TikTokResolver) Resolve(ctx context.Context, rctx *registry.ResolveContext, rawURL string) (*media.MediaResult, error) {
	targetURL := ttShortMirrorRe.ReplaceAllString(rawURL, "${1}${2}.tiktok.com/")
	targetURL = ttMirrorRe.ReplaceAllString(targetURL, "${1}www.tiktok.com/")
	targetURL = ttMobileRe.ReplaceAllString(targetURL, "${1}www.tiktok.com/")

	headers := map[string]string{}
	if cookieHdr := rctx.Cookies.CookieHeader(string(media.PlatformTikTok)); cookieHdr != "" {
		headers["Cookie"] = cookieHdr
	}

	stop := extractors.MakeScriptStop(
		[]byte("__UNIVERSAL_DATA_FOR_REHYDRATION__"),
		[]byte("SIGI_STATE"),
	)
	resp, err := rctx.Client.StreamUntil(ctx, targetURL, headers, 4*1024*1024, stop)
	if err != nil {
		return nil, err
	}

	page := string(resp.Body)
	parsed := parseTikTokSSR(page)
	if len(parsed.items) > 0 {
		dlHeaders := map[string]string{
			"Referer":    "https://www.tiktok.com/",
			"User-Agent": "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:120.0) Gecko/20100101 Firefox/120.0",
		}
		if ck := mergeCookies(headers["Cookie"], resp.Headers.Values("Set-Cookie")); ck != "" {
			dlHeaders["Cookie"] = ck
		}
		for i := range parsed.items {
			parsed.items[i].Headers = dlHeaders
		}
		return &media.MediaResult{
			Platform:  media.PlatformTikTok,
			SourceURL: rawURL,
			Resolver:  "tiktok-ssr",
			Author:    parsed.author,
			Caption:   parsed.caption,
			Stats:     parsed.stats,
			Items:     parsed.items,
		}, nil
	}

	lower := strings.ToLower(page)
	if strings.Contains(lower, "slardar") || strings.Contains(lower, "captcha") {
		if !rctx.Settings.AllowThirdParty {
			return nil, media.ErrAuthRequired
		}
		finalURL := resp.URL
		if finalURL == "" {
			finalURL = targetURL
		}
		fbRes, err := fetchTikWM(ctx, rctx, rawURL, finalURL)
		if err != nil {
			return nil, err
		}
		if fbRes != nil && len(fbRes.Items) > 0 {
			return fbRes, nil
		}
	}

	return nil, media.ErrNoMedia
}

type ttParsed struct {
	items   []media.MediaItem
	caption string
	author  string
	stats   media.MediaStats
}

func parseTikTokSSR(page string) ttParsed {
	marker := ""
	if strings.Contains(page, "__UNIVERSAL_DATA_FOR_REHYDRATION__") {
		marker = "__UNIVERSAL_DATA_FOR_REHYDRATION__"
	} else if strings.Contains(page, "SIGI_STATE") {
		marker = "SIGI_STATE"
	} else {
		return ttParsed{}
	}

	data := extractors.BalancedObject(page, marker)
	if data == nil {
		return ttParsed{}
	}

	var item map[string]any
	if strings.HasPrefix(marker, "__UNIVERSAL") {
		item = digMap(data, "__DEFAULT_SCOPE__", "webapp.video-detail", "itemInfo", "itemStruct")
	} else {
		if mod, ok := data["ItemModule"].(map[string]any); ok {
			for _, v := range mod {
				if m, ok := v.(map[string]any); ok {
					item = m
					break
				}
			}
		}
	}
	if item == nil {
		return ttParsed{}
	}

	var items []media.MediaItem

	// Photo slideshow (imagePost.images) takes precedence when present.
	if imgPost, ok := item["imagePost"].(map[string]any); ok {
		if imgs, ok := imgPost["images"].([]any); ok {
			for idx, rawImg := range imgs {
				im, ok := rawImg.(map[string]any)
				if !ok {
					continue
				}
				var urls []string
				if imgURL, ok := im["imageURL"].(map[string]any); ok {
					urls = append(urls, stringSlice(imgURL["urlList"])...)
				}
				urls = dedupHTTP(urls)
				if len(urls) == 0 {
					continue
				}
				items = append(items, media.MediaItem{
					Kind:     media.KindImage,
					URL:      urls[0],
					Filename: fmt.Sprintf("tiktok_photo_%d.jpg", idx+1),
					Width:    int(toInt64(im["imageWidth"])),
					Height:   int(toInt64(im["imageHeight"])),
				})
			}
		}
	}

	if len(items) == 0 {
		var sources []string
		var width, height int
		var duration float64
		if video, ok := item["video"].(map[string]any); ok {
			width = int(toInt64(video["width"]))
			height = int(toInt64(video["height"]))
			duration = float64(toInt64(video["duration"]))
			switch addr := video["playAddr"].(type) {
			case string:
				sources = append(sources, addr)
			case map[string]any:
				sources = append(sources, stringSlice(addr["urlList"])...)
			}
			if ps, ok := video["PlayAddrStruct"].(map[string]any); ok {
				sources = append(sources, stringSlice(ps["UrlList"])...)
			}
			if bi, ok := video["bitrateInfo"].([]any); ok {
				for _, v := range bi {
					vm, ok := v.(map[string]any)
					if !ok {
						continue
					}
					for _, key := range []string{"PlayAddr", "playAddr"} {
						if pa, ok := vm[key].(map[string]any); ok {
							sources = append(sources, stringSlice(pa["UrlList"])...)
							sources = append(sources, stringSlice(pa["urlList"])...)
						}
					}
				}
			}
		}
		sources = dedupHTTP(sources)
		if len(sources) > 0 {
			items = append(items, media.MediaItem{
				Kind:     media.KindVideo,
				URL:      sources[0],
				Filename: "tiktok_video.mp4",
				Width:    width,
				Height:   height,
				Duration: duration,
			})
		}
	}

	desc, _ := item["desc"].(string)
	author := ""
	switch am := item["author"].(type) {
	case map[string]any:
		if uid, ok := am["uniqueId"].(string); ok && uid != "" {
			author = "@" + uid
		} else if nick, ok := am["nickname"].(string); ok && nick != "" {
			author = nick
		}
	case string:
		if am != "" {
			author = "@" + strings.TrimPrefix(am, "@")
		}
	}

	var st media.MediaStats
	for _, key := range []string{"stats", "statsV2"} {
		if sm, ok := item[key].(map[string]any); ok {
			if st.Likes == 0 {
				st.Likes = toInt64(sm["diggCount"])
			}
			if st.Comments == 0 {
				st.Comments = toInt64(sm["commentCount"])
			}
			if st.Shares == 0 {
				st.Shares = toInt64(sm["shareCount"])
			}
			if st.Views == 0 {
				st.Views = toInt64(sm["playCount"])
			}
		}
	}

	return ttParsed{
		items:   items,
		caption: extractors.CleanCaption(desc),
		author:  author,
		stats:   st,
	}
}

func toInt64(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	case string:
		if parsed, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64); err == nil {
			return parsed
		}
	}
	return 0
}

func fetchTikWM(ctx context.Context, rctx *registry.ResolveContext, rawURL, targetURL string) (*media.MediaResult, error) {
	q := url.Values{"url": {targetURL}, "hd": {"1"}}
	resp, err := rctx.Client.Get(ctx, "https://www.tikwm.com/api/?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Title        string   `json:"title"`
			HDPlay       string   `json:"hdplay"`
			Play         string   `json:"play"`
			Images       []string `json:"images"`
			Duration     int64    `json:"duration"`
			DiggCount    int64    `json:"digg_count"`
			CommentCount int64    `json:"comment_count"`
			ShareCount   int64    `json:"share_count"`
			PlayCount    int64    `json:"play_count"`
			Author       struct {
				UniqueID string `json:"unique_id"`
				Nickname string `json:"nickname"`
			} `json:"author"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		return nil, err
	}
	if out.Code != 0 {
		return nil, fmt.Errorf("tikwm: %s", out.Msg)
	}

	dlHeaders := map[string]string{"Referer": "https://www.tiktok.com/"}
	var items []media.MediaItem
	if imgs := dedupHTTP(out.Data.Images); len(imgs) > 0 {
		for idx, u := range imgs {
			items = append(items, media.MediaItem{
				Kind:     media.KindImage,
				URL:      u,
				Filename: fmt.Sprintf("tiktok_photo_%d.jpg", idx+1),
				Headers:  dlHeaders,
			})
		}
	} else if srcs := dedupHTTP([]string{out.Data.HDPlay, out.Data.Play}); len(srcs) > 0 {
		items = append(items, media.MediaItem{
			Kind:     media.KindVideo,
			URL:      srcs[0],
			Filename: "tiktok_video.mp4",
			Duration: float64(out.Data.Duration),
			Headers:  dlHeaders,
		})
	}
	if len(items) == 0 {
		return nil, nil
	}

	author := ""
	if out.Data.Author.UniqueID != "" {
		author = "@" + out.Data.Author.UniqueID
	} else if out.Data.Author.Nickname != "" {
		author = out.Data.Author.Nickname
	}

	return &media.MediaResult{
		Platform:  media.PlatformTikTok,
		SourceURL: rawURL,
		Resolver:  "tikwm-fallback",
		Author:    author,
		Caption:   extractors.CleanCaption(out.Data.Title),
		Stats: media.MediaStats{
			Likes:    out.Data.DiggCount,
			Comments: out.Data.CommentCount,
			Shares:   out.Data.ShareCount,
			Views:    out.Data.PlayCount,
		},
		Items: items,
	}, nil
}

func digMap(m map[string]any, keys ...string) map[string]any {
	cur := m
	for _, k := range keys {
		next, ok := cur[k].(map[string]any)
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

func stringSlice(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, el := range arr {
		if s, ok := el.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func dedupHTTP(urls []string) []string {
	seen := make(map[string]struct{}, len(urls))
	var out []string
	for _, u := range urls {
		if !strings.HasPrefix(u, "http") {
			continue
		}
		if _, ok := seen[u]; ok {
			continue
		}
		seen[u] = struct{}{}
		out = append(out, u)
	}
	return out
}

func mergeCookies(existing string, setCookies []string) string {
	var parts []string
	if existing != "" {
		parts = append(parts, existing)
	}
	for _, sc := range setCookies {
		if nv, _, _ := strings.Cut(sc, ";"); strings.Contains(nv, "=") {
			parts = append(parts, strings.TrimSpace(nv))
		}
	}
	return strings.Join(parts, "; ")
}

package resolvers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/ardiandideyashidiq/ikan-kod/internal/media"
	"github.com/ardiandideyashidiq/ikan-kod/internal/media/extractors"
	"github.com/ardiandideyashidiq/ikan-kod/internal/media/registry"
)

var (
	ttHostRe   = regexp.MustCompile(`(?i)^https?://(?:(?:www|m|vm|vt|t)\.)?(?:tiktok|vxtiktok|tnktok|tfxktok)\.com/`)
	ttMirrorRe = regexp.MustCompile(`(?i)^(https?://)(?:www\.)?(?:vxtiktok|tnktok|tfxktok)\.com/`)
)

// TikTokResolver resolves TikTok videos via early-abort SSR and optional tikwm fallback.
type TikTokResolver struct{}

func (TikTokResolver) Name() string            { return "tiktok-ssr" }
func (TikTokResolver) Platform() media.Platform { return media.PlatformTikTok }
func (TikTokResolver) CanHandle(rawURL string) bool {
	return ttHostRe.MatchString(rawURL)
}

func (TikTokResolver) Resolve(ctx context.Context, rctx *registry.ResolveContext, rawURL string) (*media.MediaResult, error) {
	targetURL := ttMirrorRe.ReplaceAllString(rawURL, "${1}www.tiktok.com/")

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
	sources, caption, author, stats := parseTikTokSSR(page)
	if len(sources) > 0 {
		dlHeaders := map[string]string{
			"Referer":    "https://www.tiktok.com/",
			"User-Agent": "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:120.0) Gecko/20100101 Firefox/120.0",
		}
		if ck := mergeCookies(headers["Cookie"], resp.Headers.Values("Set-Cookie")); ck != "" {
			dlHeaders["Cookie"] = ck
		}
		return &media.MediaResult{
			Platform:  media.PlatformTikTok,
			SourceURL: rawURL,
			Resolver:  "tiktok-ssr",
			Author:    author,
			Caption:   caption,
			Stats:     stats,
			Items: []media.MediaItem{{
				Kind:     media.KindVideo,
				URL:      sources[0],
				Filename: "tiktok_video.mp4",
				Headers:  dlHeaders,
			}},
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
		fbSources, fbCaption, err := fetchTikWM(ctx, rctx, finalURL)
		if err != nil {
			return nil, err
		}
		if len(fbSources) > 0 {
			return &media.MediaResult{
				Platform:  media.PlatformTikTok,
				SourceURL: rawURL,
				Resolver:  "tikwm-fallback",
				Caption:   fbCaption,
				Items: []media.MediaItem{{
					Kind:     media.KindVideo,
					URL:      fbSources[0],
					Filename: "tiktok_video.mp4",
					Headers:  map[string]string{"Referer": "https://www.tiktok.com/"},
				}},
			}, nil
		}
	}

	return nil, media.ErrNoMedia
}

func parseTikTokSSR(page string) ([]string, string, string, media.MediaStats) {
	marker := ""
	if strings.Contains(page, "__UNIVERSAL_DATA_FOR_REHYDRATION__") {
		marker = "__UNIVERSAL_DATA_FOR_REHYDRATION__"
	} else if strings.Contains(page, "SIGI_STATE") {
		marker = "SIGI_STATE"
	} else {
		return nil, "", "", media.MediaStats{}
	}

	data := extractors.BalancedObject(page, marker)
	if data == nil {
		return nil, "", "", media.MediaStats{}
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
		return nil, "", "", media.MediaStats{}
	}

	var sources []string
	if video, ok := item["video"].(map[string]any); ok {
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

	desc, _ := item["desc"].(string)
	author := ""
	if am, ok := item["author"].(map[string]any); ok {
		if uid, ok := am["uniqueId"].(string); ok && uid != "" {
			author = "@" + uid
		}
	}
	var st media.MediaStats
	if sm, ok := item["stats"].(map[string]any); ok {
		st.Likes = toInt64(sm["diggCount"])
		st.Comments = toInt64(sm["commentCount"])
		st.Shares = toInt64(sm["shareCount"])
		st.Views = toInt64(sm["playCount"])
	}
	return dedupHTTP(sources), extractors.CleanCaption(desc), author, st
}

func toInt64(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	}
	return 0
}

func fetchTikWM(ctx context.Context, rctx *registry.ResolveContext, targetURL string) ([]string, string, error) {
	q := url.Values{"url": {targetURL}, "hd": {"1"}}
	resp, err := rctx.Client.Get(ctx, "https://www.tikwm.com/api/?"+q.Encode(), nil)
	if err != nil {
		return nil, "", err
	}
	var out struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Title  string `json:"title"`
			HDPlay string `json:"hdplay"`
			Play   string `json:"play"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		return nil, "", err
	}
	if out.Code != 0 {
		return nil, "", fmt.Errorf("tikwm: %s", out.Msg)
	}
	return dedupHTTP([]string{out.Data.HDPlay, out.Data.Play}), extractors.CleanCaption(out.Data.Title), nil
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

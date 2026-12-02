package resolvers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"strings"

	"github.com/ardiandideyashidiq/lele/internal/media"
	"github.com/ardiandideyashidiq/lele/internal/media/extractors"
	"github.com/ardiandideyashidiq/lele/internal/media/registry"
)

var (
	igHostRe      = regexp.MustCompile(`(?i)^https?://(?:[a-z0-9-]+\.)*(?:instagram|ddinstagram|kkinstagram|eeinstagram|instagramez)\.com/`)
	igMirrorRe    = regexp.MustCompile(`(?i)^(https?://)(?:[a-z0-9-]+\.)*(?:ddinstagram|kkinstagram|eeinstagram|instagramez)\.com/`)
	igShortcodeRe = regexp.MustCompile(`(?i)/(?:p|reel|reels|tv)/([A-Za-z0-9_-]+)`)
	igEmbedImgRe  = regexp.MustCompile(`(?i)class=["'][^"']*EmbeddedMediaImage[^"']*["'][^>]+src=["'](https?://[^"']+)["']`)
	igEmbedUserRe = regexp.MustCompile(`(?i)class=["'][^"']*UsernameText[^"']*["'][^>]*>([^<]+)<`)
	igOGStatsRe   = regexp.MustCompile(`(?i)^([\d.,]+\s*[KMBkmb]?)\s+likes?,\s+([\d.,]+\s*[KMBkmb]?)\s+comments?\s*-\s*([^\s]+)\s+on\s+[^:]+:\s*"?([\s\S]*?)"?$`)
	igOGTitleAtRe = regexp.MustCompile(`\(@([A-Za-z0-9._]+)\)`)
)

// InstagramResolver resolves Instagram reels, photos, and carousels via early-abort embedded JSON.
type InstagramResolver struct{}

func (InstagramResolver) Name() string            { return "instagram-embedded-graphql" }
func (InstagramResolver) Platform() media.Platform { return media.PlatformInstagram }
func (InstagramResolver) CanHandle(rawURL string) bool {
	return igHostRe.MatchString(rawURL)
}

func (InstagramResolver) Resolve(ctx context.Context, rctx *registry.ResolveContext, rawURL string) (*media.MediaResult, error) {
	targetURL := igMirrorRe.ReplaceAllString(rawURL, "${1}www.instagram.com/")
	// Always resolve Instagram anonymously (no Cookie header) to avoid account bans.
	headers := map[string]string{}

	needles := [][]byte{
		[]byte("video_versions"),
		[]byte("image_versions2"),
		[]byte("carousel_media"),
	}
	resp, err := rctx.Client.StreamUntil(ctx, targetURL, headers, 6*1024*1024, extractors.MakeScriptStop(needles...))
	if err != nil {
		return nil, err
	}

	nodes := scanJSONScripts(resp.Body, needles)
	referer := map[string]string{"Referer": "https://www.instagram.com/"}

	// 1. Carousel
	if node := findNode(nodes, func(m map[string]any) bool {
		arr, ok := m["carousel_media"].([]any)
		return ok && len(arr) > 0
	}); node != nil {
		var items []media.MediaItem
		for idx, rawSlide := range node["carousel_media"].([]any) {
			slide, ok := rawSlide.(map[string]any)
			if !ok {
				continue
			}
			if u := bestByArea(slide["video_versions"]); u != "" {
				items = append(items, media.MediaItem{
					Kind: media.KindVideo, URL: u, Filename: fmt.Sprintf("instagram_%02d.mp4", idx), Headers: referer,
				})
				continue
			}
			if iv, ok := slide["image_versions2"].(map[string]any); ok {
				if u := bestByArea(iv["candidates"]); u != "" {
					items = append(items, media.MediaItem{
						Kind: media.KindImage, URL: u, Filename: fmt.Sprintf("instagram_%02d.jpg", idx), Headers: referer,
					})
				}
			}
		}
		if len(items) > 0 {
			author, stats := igMeta(node)
			return &media.MediaResult{
				Platform: media.PlatformInstagram, SourceURL: rawURL, Resolver: "instagram-embedded-graphql",
				Author: author, Caption: igCaption(node), Stats: stats, Items: items,
			}, nil
		}
	}

	// 2. Single video / reel
	if node := findNode(nodes, func(m map[string]any) bool {
		arr, ok := m["video_versions"].([]any)
		return ok && len(arr) > 0
	}); node != nil {
		if u := bestByArea(node["video_versions"]); u != "" {
			author, stats := igMeta(node)
			return &media.MediaResult{
				Platform: media.PlatformInstagram, SourceURL: rawURL, Resolver: "instagram-embedded-graphql",
				Author: author, Caption: igCaption(node), Stats: stats,
				Items: []media.MediaItem{{
					Kind: media.KindVideo, URL: u, Filename: "instagram_reel.mp4", Headers: referer,
				}},
			}, nil
		}
	}

	// 3. Single photo
	if node := findNode(nodes, func(m map[string]any) bool {
		iv, ok := m["image_versions2"].(map[string]any)
		if !ok {
			return false
		}
		arr, ok := iv["candidates"].([]any)
		return ok && len(arr) > 0
	}); node != nil {
		iv := node["image_versions2"].(map[string]any)
		if u := bestByArea(iv["candidates"]); u != "" {
			author, stats := igMeta(node)
			return &media.MediaResult{
				Platform: media.PlatformInstagram, SourceURL: rawURL, Resolver: "instagram-embedded-graphql",
				Author: author, Caption: igCaption(node), Stats: stats,
				Items: []media.MediaItem{{
					Kind: media.KindImage, URL: u, Filename: "instagram_photo.jpg", Headers: referer,
				}},
			}, nil
		}
	}

	// 4. Anonymous /p/<shortcode>/embed/captioned/ fallback (cookie-less, resilient on datacenter IPs)
	if m := igShortcodeRe.FindStringSubmatch(targetURL); len(m) == 2 {
		embedURL := fmt.Sprintf("https://www.instagram.com/p/%s/embed/captioned/", m[1])
		if eResp, eErr := rctx.Client.GetSSR(ctx, embedURL, nil); eErr == nil && eResp.StatusCode == 200 {
			if fb := parseInstagramEmbed(eResp.Body, rawURL); fb != nil {
				return fb, nil
			}
		}
	}

	// 5. OpenGraph fallback (direct page, then kkinstagram.com for datacenter IPs)
	if fb := parseInstagramOG(resp.Body, rawURL, "instagram-og"); fb != nil {
		return fb, nil
	}
	kkURL := strings.Replace(targetURL, "www.instagram.com", "kkinstagram.com", 1)
	if kkResp, kkErr := rctx.Client.Get(ctx, kkURL, map[string]string{
		"User-Agent": vxRedditUA,
		"Accept":     "text/html",
	}); kkErr == nil && kkResp.StatusCode == 200 {
		if fb := parseInstagramOG(kkResp.Body, rawURL, "kkinstagram-og"); fb != nil {
			return fb, nil
		}
	}

	return nil, media.ErrNoMedia
}

func parseInstagramOG(body []byte, rawURL, via string) *media.MediaResult {
	og := make(map[string]string)
	for _, mm := range ogMetaRe.FindAllStringSubmatch(string(body), -1) {
		og[strings.ToLower(mm[1])] = html.UnescapeString(mm[2])
	}
	referer := map[string]string{"Referer": "https://www.instagram.com/"}
	var items []media.MediaItem
	if v := og["og:video"]; strings.HasPrefix(v, "http") {
		items = append(items, media.MediaItem{
			Kind: media.KindVideo, URL: v, Filename: "instagram_reel.mp4", Headers: referer,
		})
	} else if img := og["og:image"]; strings.HasPrefix(img, "http") && !strings.Contains(img, "static.cdninstagram.com/rsrc.php") {
		items = append(items, media.MediaItem{
			Kind: media.KindImage, URL: img, Filename: "instagram_photo.jpg", Headers: referer,
		})
	}
	if len(items) == 0 {
		return nil
	}
	rawDesc := extractors.CleanCaption(og["og:description"])
	caption := rawDesc
	var author string
	var stats media.MediaStats
	if m := igOGStatsRe.FindStringSubmatch(rawDesc); len(m) == 5 {
		stats.Likes = parseMetaCompactCount(m[1])
		stats.Comments = parseMetaCompactCount(m[2])
		author = "@" + strings.TrimPrefix(m[3], "@")
		if c := extractors.CleanCaption(m[4]); c != "" {
			caption = c
		}
	}
	if author == "" {
		if m := igOGTitleAtRe.FindStringSubmatch(og["og:title"]); len(m) == 2 {
			author = "@" + m[1]
		}
	}
	if caption == "" {
		caption = extractors.CleanCaption(og["og:title"])
	}
	return &media.MediaResult{
		Platform:  media.PlatformInstagram,
		SourceURL: rawURL,
		Resolver:  via,
		Author:    author,
		Caption:   caption,
		Stats:     stats,
		Items:     items,
	}
}

func parseInstagramEmbed(body []byte, rawURL string) *media.MediaResult {
	page := string(body)
	referer := map[string]string{"Referer": "https://www.instagram.com/"}

	if idx := strings.Index(page, "gql_data"); idx >= 0 {
		if obj := extractors.BalancedObject(page[idx:], "gql_data"); obj != nil {
			var nodes []map[string]any
			collectMaps(obj, &nodes)
			if node := findNode(nodes, func(m map[string]any) bool {
				u, _ := m["video_url"].(string)
				return strings.HasPrefix(u, "http")
			}); node != nil {
				u, _ := node["video_url"].(string)
				author, stats := igMeta(node)
				return &media.MediaResult{
					Platform: media.PlatformInstagram, SourceURL: rawURL, Resolver: "instagram-embed",
					Author: author, Caption: igCaption(node), Stats: stats,
					Items: []media.MediaItem{{
						Kind: media.KindVideo, URL: u, Filename: "instagram_reel.mp4", Headers: referer,
					}},
				}
			}
			if node := findNode(nodes, func(m map[string]any) bool {
				u, _ := m["display_url"].(string)
				return strings.HasPrefix(u, "http")
			}); node != nil {
				u, _ := node["display_url"].(string)
				author, stats := igMeta(node)
				return &media.MediaResult{
					Platform: media.PlatformInstagram, SourceURL: rawURL, Resolver: "instagram-embed",
					Author: author, Caption: igCaption(node), Stats: stats,
					Items: []media.MediaItem{{
						Kind: media.KindImage, URL: u, Filename: "instagram_photo.jpg", Headers: referer,
					}},
				}
			}
		}
	}

	if m := igEmbedImgRe.FindStringSubmatch(page); len(m) == 2 {
		img := html.UnescapeString(m[1])
		if strings.HasPrefix(img, "http") && !strings.Contains(img, "static.cdninstagram.com/rsrc.php") {
			author := ""
			if um := igEmbedUserRe.FindStringSubmatch(page); len(um) == 2 {
				author = "@" + strings.TrimSpace(um[1])
			}
			return &media.MediaResult{
				Platform: media.PlatformInstagram, SourceURL: rawURL, Resolver: "instagram-embed",
				Author: author,
				Items: []media.MediaItem{{
					Kind: media.KindImage, URL: img, Filename: "instagram_photo.jpg", Headers: referer,
				}},
			}
		}
	}
	return nil
}

func scanJSONScripts(page []byte, needles [][]byte) []map[string]any {
	marker := []byte(`<script type="application/json"`)
	endTag := []byte(`</script>`)
	var out []map[string]any
	pos := 0
	for {
		idx := bytes.Index(page[pos:], marker)
		if idx < 0 {
			break
		}
		idx += pos
		gt := bytes.IndexByte(page[idx+len(marker):], '>')
		if gt < 0 {
			break
		}
		start := idx + len(marker) + gt + 1
		end := bytes.Index(page[start:], endTag)
		if end < 0 {
			break
		}
		raw := page[start : start+end]
		pos = start + end + len(endTag)

		matched := false
		for _, n := range needles {
			if bytes.Contains(raw, n) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		var doc any
		if err := json.Unmarshal(raw, &doc); err != nil {
			continue
		}
		collectMaps(doc, &out)
	}
	return out
}

func collectMaps(v any, out *[]map[string]any) {
	switch t := v.(type) {
	case map[string]any:
		*out = append(*out, t)
		for _, val := range t {
			collectMaps(val, out)
		}
	case []any:
		for _, el := range t {
			collectMaps(el, out)
		}
	}
}

func findNode(nodes []map[string]any, pred func(map[string]any) bool) map[string]any {
	for _, n := range nodes {
		if pred(n) {
			return n
		}
	}
	return nil
}

func bestByArea(v any) string {
	arr, ok := v.([]any)
	if !ok {
		return ""
	}
	bestURL := ""
	bestArea := -1.0
	for _, el := range arr {
		m, ok := el.(map[string]any)
		if !ok {
			continue
		}
		u, _ := m["url"].(string)
		if !strings.HasPrefix(u, "http") {
			continue
		}
		w, _ := m["width"].(float64)
		h, _ := m["height"].(float64)
		area := w * h
		if area >= bestArea {
			bestArea = area
			bestURL = u
		}
	}
	return bestURL
}

func igCaption(node map[string]any) string {
	if capMap, ok := node["caption"].(map[string]any); ok {
		if txt, ok := capMap["text"].(string); ok && txt != "" {
			return extractors.CleanCaption(txt)
		}
	}
	if desc, ok := node["description"].(string); ok && desc != "" {
		return extractors.CleanCaption(desc)
	}
	return ""
}

func igMeta(node map[string]any) (string, media.MediaStats) {
	author := ""
	if u, ok := node["user"].(map[string]any); ok {
		if uname, ok := u["username"].(string); ok && uname != "" {
			author = "@" + uname
		}
	}
	if author == "" {
		if o, ok := node["owner"].(map[string]any); ok {
			if uname, ok := o["username"].(string); ok && uname != "" {
				author = "@" + uname
			}
		}
	}
	views := toInt64(node["play_count"])
	if views == 0 {
		views = toInt64(node["view_count"])
	}
	shares := toInt64(node["reshare_count"])
	if shares == 0 {
		shares = toInt64(node["share_count"])
	}
	st := media.MediaStats{
		Likes:    toInt64(node["like_count"]),
		Comments: toInt64(node["comment_count"]),
		Shares:   shares,
		Views:    views,
	}
	if tpa, ok := node["text_post_app_info"].(map[string]any); ok {
		if c := toInt64(tpa["direct_reply_count"]); c > st.Comments {
			st.Comments = c
		}
		if s := toInt64(tpa["repost_count"]); s > st.Shares {
			st.Shares = s
		}
		if r := toInt64(tpa["reshare_count"]); r > st.Shares {
			st.Shares = r
		}
	}
	return author, st
}

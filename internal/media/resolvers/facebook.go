package resolvers

import (
	"context"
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
	fbHostRe     = regexp.MustCompile(`(?i)^https?://(?:(?:www|m|mbasic|web)\.)?(?:facebook\.com|fb\.watch|fb\.com)/`)
	fbHDRe       = regexp.MustCompile(`"(?:browser_native_hd_url|playable_url_quality_hd)"\s*:\s*"(https?:[^"]+)"`)
	fbSDRe       = regexp.MustCompile(`"(?:browser_native_sd_url|playable_url|progressive_url)"\s*:\s*"(https?:[^"]+)"`)
	fbPhotoRe    = regexp.MustCompile(`"(?:photo_image|viewer_image|image)"\s*:\s*\{\s*"uri"\s*:\s*"(https?:\\?/\\?/scontent[^"]+)"`)
	fbOGRe          = regexp.MustCompile(`(?i)<meta[^>]+property=["']og:title["'][^>]+content=["']([^"']*)["']`)
	fbOGDescRe      = regexp.MustCompile(`(?i)<meta[^>]+property=["']og:description["'][^>]+content=["']([^"']*)["']`)
	fbOGImageRe     = regexp.MustCompile(`(?i)<meta[^>]+property=["']og:image["'][^>]+content=["']([^"']*)["']`)
	fbMarketTitleRe = regexp.MustCompile(`"marketplace_listing_title"\s*:\s*"([^"]+)"`)
	fbMarketDescRe  = regexp.MustCompile(`"redacted_description"\s*:\s*\{\s*"text"\s*:\s*"([^"]+)"`)
	fbPriceAnyRe    = regexp.MustCompile(`"formatted_amount(?:_zeros_stripped)?"\s*:\s*"([^"]+)"`)
	fbMessageTextRe = regexp.MustCompile(`"message"\s*:\s*\{\s*"text"\s*:\s*"([^"]+)"`)
	fbActorNameRe   = regexp.MustCompile(`"actors"\s*:\s*\[\s*\{[^}]*"name"\s*:\s*"([^"]+)"`)
	fbSellerNameRe  = regexp.MustCompile(`"marketplace_listing_seller"\s*:\s*\{[^}]*"name"\s*:\s*"([^"]+)"`)
	fbReactCountRe  = regexp.MustCompile(`"reaction_count"\s*:\s*\{\s*"count"\s*:\s*(\d+)`)
	fbCommentCntRe  = regexp.MustCompile(`"total_comment_count"\s*:\s*(\d+)`)
	fbShareCntRe    = regexp.MustCompile(`"share_count"\s*:\s*\{\s*"count"\s*:\s*(\d+)`)
)

// FacebookResolver resolves Facebook videos/reels via early-abort SSR HTML scanning.
type FacebookResolver struct{}

func (FacebookResolver) Name() string            { return "facebook-ssr" }
func (FacebookResolver) Platform() media.Platform { return media.PlatformFacebook }
func (FacebookResolver) CanHandle(rawURL string) bool {
	return fbHostRe.MatchString(rawURL)
}

func (FacebookResolver) Resolve(ctx context.Context, rctx *registry.ResolveContext, rawURL string) (*media.MediaResult, error) {
	headers := map[string]string{
		"Accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
	}
	if cookieHdr := rctx.Cookies.CookieHeader(string(media.PlatformFacebook)); cookieHdr != "" {
		headers["Cookie"] = cookieHdr
	}

	hasVideo := extractors.MakeScriptStop(
		[]byte("browser_native_hd_url"),
		[]byte("browser_native_sd_url"),
		[]byte("playable_url_quality_hd"),
		[]byte("playable_url"),
		[]byte("progressive_url"),
		[]byte("photo_image"),
	)
	hasMeta := extractors.MakeScriptStop(
		[]byte(`"message":{"text"`),
		[]byte(`"redacted_description"`),
	)
	stop := func(acc []byte) bool {
		if !hasVideo(acc) {
			return false
		}
		return hasMeta(acc) || len(acc) >= 2*1024*1024
	}
	resp, err := rctx.Client.StreamUntil(ctx, rawURL, headers, 6*1024*1024, stop)
	if err != nil {
		return nil, err
	}

	page := string(resp.Body)
	caption := extractFacebookCaption(page)
	author, stats := extractFacebookMeta(page)
	referer := map[string]string{"Referer": "https://www.facebook.com/"}

	// 1. Video (HD preferred over SD)
	var chosen string
	if m := fbHDRe.FindStringSubmatch(page); len(m) == 2 {
		chosen = unescapeJSONURL(m[1])
	} else if m := fbSDRe.FindStringSubmatch(page); len(m) == 2 {
		chosen = unescapeJSONURL(m[1])
	}
	if strings.HasPrefix(chosen, "http") {
		return &media.MediaResult{
			Platform:  media.PlatformFacebook,
			SourceURL: rawURL,
			Resolver:  "facebook-ssr",
			Author:    author,
			Caption:   caption,
			Stats:     stats,
			Items: []media.MediaItem{{
				Kind:     media.KindVideo,
				URL:      chosen,
				Filename: "facebook_video.mp4",
				Headers:  referer,
			}},
		}, nil
	}

	// 2. Photos from embedded JSON
	seen := make(map[string]struct{})
	var items []media.MediaItem
	for _, mm := range fbPhotoRe.FindAllStringSubmatch(page, -1) {
		u := unescapeJSONURL(mm[1])
		if !strings.HasPrefix(u, "http") {
			continue
		}
		if _, dup := seen[u]; dup {
			continue
		}
		seen[u] = struct{}{}
		items = append(items, media.MediaItem{
			Kind:     media.KindImage,
			URL:      u,
			Filename: fmt.Sprintf("facebook_photo_%02d.jpg", len(items)),
			Headers:  referer,
		})
		if len(items) >= 10 {
			break
		}
	}

	// 3. OpenGraph image fallback
	if len(items) == 0 {
		if m := fbOGImageRe.FindStringSubmatch(page); len(m) == 2 {
			u := html.UnescapeString(m[1])
			if strings.HasPrefix(u, "http") {
				items = append(items, media.MediaItem{
					Kind:     media.KindImage,
					URL:      u,
					Filename: "facebook_photo.jpg",
					Headers:  referer,
				})
			}
		}
	}

	if len(items) == 0 {
		return nil, media.ErrNoMedia
	}

	return &media.MediaResult{
		Platform:  media.PlatformFacebook,
		SourceURL: rawURL,
		Resolver:  "facebook-ssr",
		Author:    author,
		Caption:   caption,
		Stats:     stats,
		Items:     items,
	}, nil
}

func unescapeJSONURL(raw string) string {
	s := strings.ReplaceAll(raw, `\/`, `/`)
	s = strings.ReplaceAll(s, `\u0025`, `%`)
	s = strings.ReplaceAll(s, `\u0026`, `&`)
	return html.UnescapeString(s)
}

func extractFacebookCaption(page string) string {
	var title, price, desc string
	if m := fbMarketTitleRe.FindStringSubmatch(page); len(m) == 2 {
		title = unescapeJSONText(m[1])
	} else if m := fbOGRe.FindStringSubmatch(page); len(m) == 2 {
		title = extractors.CleanCaption(m[1])
	}
	if m := fbPriceAnyRe.FindStringSubmatch(page); len(m) == 2 {
		price = unescapeJSONText(m[1])
	}
	if m := fbMarketDescRe.FindStringSubmatch(page); len(m) == 2 {
		desc = unescapeJSONText(m[1])
	} else if m := fbMessageTextRe.FindStringSubmatch(page); len(m) == 2 {
		desc = unescapeJSONText(m[1])
	} else if m := fbOGDescRe.FindStringSubmatch(page); len(m) == 2 {
		desc = extractors.CleanCaption(m[1])
	}

	var parts []string
	if title != "" && price != "" {
		parts = append(parts, title+" — "+price)
	} else if title != "" {
		parts = append(parts, title)
	} else if price != "" {
		parts = append(parts, price)
	}
	if desc != "" {
		parts = append(parts, desc)
	}
	return strings.Join(parts, "\n\n")
}

func extractFacebookMeta(page string) (string, media.MediaStats) {
	author := ""
	if m := fbSellerNameRe.FindStringSubmatch(page); len(m) == 2 {
		author = unescapeJSONText(m[1])
	} else if m := fbActorNameRe.FindStringSubmatch(page); len(m) == 2 {
		author = unescapeJSONText(m[1])
	}
	var st media.MediaStats
	if m := fbReactCountRe.FindStringSubmatch(page); len(m) == 2 {
		st.Likes, _ = strconv.ParseInt(m[1], 10, 64)
	}
	if m := fbCommentCntRe.FindStringSubmatch(page); len(m) == 2 {
		st.Comments, _ = strconv.ParseInt(m[1], 10, 64)
	}
	if m := fbShareCntRe.FindStringSubmatch(page); len(m) == 2 {
		st.Shares, _ = strconv.ParseInt(m[1], 10, 64)
	}
	return author, st
}

func unescapeJSONText(raw string) string {
	if unquoted, err := strconv.Unquote(`"` + raw + `"`); err == nil {
		return extractors.CleanCaption(unquoted)
	}
	s := strings.ReplaceAll(raw, `\n`, "\n")
	s = strings.ReplaceAll(s, `\/`, `/`)
	s = strings.ReplaceAll(s, `\"`, `"`)
	s = strings.ReplaceAll(s, `\u0025`, `%`)
	return extractors.CleanCaption(s)
}

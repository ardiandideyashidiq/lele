package resolvers

import (
	"context"
	"html"
	"regexp"
	"strings"

	"github.com/ardiandideyashidiq/ikan-kod/internal/media"
	"github.com/ardiandideyashidiq/ikan-kod/internal/media/extractors"
	"github.com/ardiandideyashidiq/ikan-kod/internal/media/registry"
)

var (
	fbHostRe = regexp.MustCompile(`(?i)^https?://(?:(?:www|m|mbasic|web)\.)?(?:facebook\.com|fb\.watch|fb\.com)/`)
	fbHDRe   = regexp.MustCompile(`"browser_native_hd_url"\s*:\s*"([^"]+)"`)
	fbSDRe   = regexp.MustCompile(`"browser_native_sd_url"\s*:\s*"([^"]+)"`)
	fbOGRe   = regexp.MustCompile(`(?i)<meta[^>]+property=["']og:title["'][^>]+content=["']([^"']*)["']`)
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

	stop := extractors.MakeScriptStop(
		[]byte("browser_native_hd_url"),
		[]byte("browser_native_sd_url"),
	)
	resp, err := rctx.Client.StreamUntil(ctx, rawURL, headers, 6*1024*1024, stop)
	if err != nil {
		return nil, err
	}

	page := string(resp.Body)
	var chosen string
	if m := fbHDRe.FindStringSubmatch(page); len(m) == 2 {
		chosen = unescapeJSONURL(m[1])
	} else if m := fbSDRe.FindStringSubmatch(page); len(m) == 2 {
		chosen = unescapeJSONURL(m[1])
	}
	if !strings.HasPrefix(chosen, "http") {
		return nil, media.ErrNoMedia
	}

	caption := ""
	if m := fbOGRe.FindStringSubmatch(page); len(m) == 2 {
		caption = extractors.CleanCaption(m[1])
	}

	return &media.MediaResult{
		Platform:  media.PlatformFacebook,
		SourceURL: rawURL,
		Resolver:  "facebook-ssr",
		Caption:   caption,
		Items: []media.MediaItem{{
			Kind:     media.KindVideo,
			URL:      chosen,
			Filename: "facebook_video.mp4",
			Headers:  map[string]string{"Referer": "https://www.facebook.com/"},
		}},
	}, nil
}

func unescapeJSONURL(raw string) string {
	s := strings.ReplaceAll(raw, `\/`, `/`)
	s = strings.ReplaceAll(s, `\u0025`, `%`)
	s = strings.ReplaceAll(s, `\u0026`, `&`)
	return html.UnescapeString(s)
}

package resolvers

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/ardiandideyashidiq/ikan-kod/internal/media"
	"github.com/ardiandideyashidiq/ikan-kod/internal/media/extractors"
	"github.com/ardiandideyashidiq/ikan-kod/internal/media/registry"
)

var (
	fbMarketHostRe = regexp.MustCompile(`(?i)^https?://(?:(?:www|m|web)\.)?facebook\.com/marketplace/item/(\d+)`)
	fbMarketImgRe  = regexp.MustCompile(`"image"\s*:\s*\{\s*"uri"\s*:\s*"(https?:\\?/\\?/[^"]+)"`)
	fbMarketPriceRe = regexp.MustCompile(`"formatted_amount"\s*:\s*"([^"]+)"`)
)

// FacebookMarketplaceResolver resolves Facebook Marketplace listing photos and metadata.
type FacebookMarketplaceResolver struct{}

func (FacebookMarketplaceResolver) Name() string            { return "facebook-marketplace" }
func (FacebookMarketplaceResolver) Platform() media.Platform { return media.PlatformFacebook }
func (FacebookMarketplaceResolver) CanHandle(rawURL string) bool {
	return fbMarketHostRe.MatchString(rawURL)
}

func (FacebookMarketplaceResolver) Resolve(ctx context.Context, rctx *registry.ResolveContext, rawURL string) (*media.MediaResult, error) {
	m := fbMarketHostRe.FindStringSubmatch(rawURL)
	if len(m) < 2 {
		return nil, media.ErrUnsupportedURL
	}
	itemID := m[1]

	headers := map[string]string{
		"Accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
	}
	if cookieHdr := rctx.Cookies.CookieHeader(string(media.PlatformFacebook)); cookieHdr != "" {
		headers["Cookie"] = cookieHdr
	}

	stop := extractors.MakeScriptStop([]byte("listing_photos"), []byte("formatted_amount"))
	resp, err := rctx.Client.StreamUntil(ctx, rawURL, headers, 6*1024*1024, stop)
	if err != nil {
		return nil, err
	}

	page := string(resp.Body)
	matches := fbMarketImgRe.FindAllStringSubmatch(page, -1)
	seen := make(map[string]struct{})
	var items []media.MediaItem
	for _, mm := range matches {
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
			Filename: fmt.Sprintf("fb_market_%s_%02d.jpg", itemID, len(items)),
			Headers:  map[string]string{"Referer": "https://www.facebook.com/"},
		})
		if len(items) >= 10 {
			break
		}
	}
	if len(items) == 0 {
		return nil, media.ErrNoMedia
	}

	var capParts []string
	if tm := fbOGRe.FindStringSubmatch(page); len(tm) == 2 && tm[1] != "" {
		capParts = append(capParts, extractors.CleanCaption(tm[1]))
	}
	if pm := fbMarketPriceRe.FindStringSubmatch(page); len(pm) == 2 && pm[1] != "" {
		capParts = append(capParts, extractors.CleanCaption(pm[1]))
	}

	return &media.MediaResult{
		Platform:  media.PlatformFacebook,
		SourceURL: rawURL,
		Resolver:  "facebook-marketplace",
		Caption:   strings.Join(capParts, " — "),
		Items:     items,
	}, nil
}

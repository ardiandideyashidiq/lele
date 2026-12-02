package resolvers

import (
	"context"
	"fmt"
	"html"
	"regexp"
	"strings"

	"github.com/ardiandideyashidiq/lele/internal/media"
	"github.com/ardiandideyashidiq/lele/internal/media/extractors"
	"github.com/ardiandideyashidiq/lele/internal/media/registry"
)

var (
	threadsHostRe = regexp.MustCompile(`(?i)^https?://(?:www\.)?threads\.(?:com|net)/`)
	threadsNetRe  = regexp.MustCompile(`(?i)^(https?://(?:www\.)?)threads\.net/`)
)

// ThreadsResolver resolves Meta Threads posts (videos, photos, carousels) via
// early-abort embedded JSON scanning, with cookies/threads.txt support.
type ThreadsResolver struct{}

func (ThreadsResolver) Name() string            { return "threads-embedded-graphql" }
func (ThreadsResolver) Platform() media.Platform { return media.PlatformThreads }
func (ThreadsResolver) CanHandle(rawURL string) bool {
	return threadsHostRe.MatchString(rawURL)
}

func (ThreadsResolver) Resolve(ctx context.Context, rctx *registry.ResolveContext, rawURL string) (*media.MediaResult, error) {
	targetURL := threadsNetRe.ReplaceAllString(rawURL, "${1}threads.com/")
	headers := map[string]string{
		"Accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
	}
	if cookieHdr := rctx.Cookies.CookieHeader(string(media.PlatformThreads)); cookieHdr != "" {
		headers["Cookie"] = cookieHdr
	}

	needles := [][]byte{
		[]byte("video_versions"),
		[]byte("image_versions2"),
		[]byte("carousel_media"),
		[]byte("text_post_app_info"),
	}
	resp, err := rctx.Client.StreamUntil(ctx, targetURL, headers, 6*1024*1024, extractors.MakeScriptStop(needles...))
	if err != nil {
		return nil, err
	}

	nodes := scanJSONScripts(resp.Body, needles)
	referer := map[string]string{"Referer": "https://www.threads.com/"}

	// 1. Carousel post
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
					Kind: media.KindVideo, URL: u, Filename: fmt.Sprintf("threads_%02d.mp4", idx), Headers: referer,
				})
				continue
			}
			if iv, ok := slide["image_versions2"].(map[string]any); ok {
				if u := bestByArea(iv["candidates"]); u != "" {
					items = append(items, media.MediaItem{
						Kind: media.KindImage, URL: u, Filename: fmt.Sprintf("threads_%02d.jpg", idx), Headers: referer,
					})
				}
			}
		}
		if len(items) > 0 {
			author, stats := igMeta(node)
			return &media.MediaResult{
				Platform: media.PlatformThreads, SourceURL: rawURL, Resolver: "threads-embedded-graphql",
				Author: author, Caption: igCaption(node), Stats: stats, Items: items,
			}, nil
		}
	}

	// 2. Single video
	if node := findNode(nodes, func(m map[string]any) bool {
		arr, ok := m["video_versions"].([]any)
		return ok && len(arr) > 0
	}); node != nil {
		if u := bestByArea(node["video_versions"]); u != "" {
			author, stats := igMeta(node)
			return &media.MediaResult{
				Platform: media.PlatformThreads, SourceURL: rawURL, Resolver: "threads-embedded-graphql",
				Author: author, Caption: igCaption(node), Stats: stats,
				Items: []media.MediaItem{{
					Kind: media.KindVideo, URL: u, Filename: "threads_video.mp4", Headers: referer,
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
				Platform: media.PlatformThreads, SourceURL: rawURL, Resolver: "threads-embedded-graphql",
				Author: author, Caption: igCaption(node), Stats: stats,
				Items: []media.MediaItem{{
					Kind: media.KindImage, URL: u, Filename: "threads_photo.jpg", Headers: referer,
				}},
			}, nil
		}
	}

	// 4. Text-only post from embedded JSON
	if node := findNode(nodes, func(m map[string]any) bool {
		_, hasTPA := m["text_post_app_info"].(map[string]any)
		return hasTPA && igCaption(m) != ""
	}); node != nil {
		author, stats := igMeta(node)
		return &media.MediaResult{
			Platform: media.PlatformThreads, SourceURL: rawURL, Resolver: "threads-embedded-graphql",
			Author: author, Caption: igCaption(node), Stats: stats,
		}, nil
	}

	// 5. OpenGraph fallback (media or text-only)
	og := make(map[string]string)
	for _, mm := range ogMetaRe.FindAllStringSubmatch(string(resp.Body), -1) {
		og[strings.ToLower(mm[1])] = html.UnescapeString(mm[2])
	}
	var ogItems []media.MediaItem
	if v := og["og:video"]; strings.HasPrefix(v, "http") {
		ogItems = append(ogItems, media.MediaItem{
			Kind: media.KindVideo, URL: v, Filename: "threads_video.mp4", Headers: referer,
		})
	} else if img := og["og:image"]; strings.HasPrefix(img, "http") && !strings.Contains(img, "static.cdninstagram.com/rsrc.php") {
		ogItems = append(ogItems, media.MediaItem{
			Kind: media.KindImage, URL: img, Filename: "threads_photo.jpg", Headers: referer,
		})
	}
	ogDesc := extractors.CleanCaption(og["og:description"])
	if len(ogItems) > 0 || ogDesc != "" {
		author := ""
		if m := igOGTitleAtRe.FindStringSubmatch(og["og:title"]); len(m) == 2 {
			author = "@" + m[1]
		}
		return &media.MediaResult{
			Platform:  media.PlatformThreads,
			SourceURL: rawURL,
			Resolver:  "threads-og",
			Author:    author,
			Caption:   ogDesc,
			Items:     ogItems,
		}, nil
	}

	return nil, media.ErrNoMedia
}

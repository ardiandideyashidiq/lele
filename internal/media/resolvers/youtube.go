package resolvers

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/kkdai/youtube/v2"

	"github.com/ardiandideyashidiq/lele/internal/media"
	"github.com/ardiandideyashidiq/lele/internal/media/extractors"
	"github.com/ardiandideyashidiq/lele/internal/media/registry"
)

var (
	ytHostRe = regexp.MustCompile(`(?i)^https?://(?:(?:www|m|music)\.)?(?:youtube\.com|youtu\.be)/`)
	ytIDRe   = regexp.MustCompile(`(?:v=|/shorts/|/embed/|/live/|youtu\.be/)([A-Za-z0-9_-]{11})`)
)

// ytFetcher abstracts kkdai/youtube/v2 so unit tests stay 100% offline.
type ytFetcher interface {
	GetVideoContext(ctx context.Context, url string) (*youtube.Video, error)
	GetStreamURLContext(ctx context.Context, video *youtube.Video, format *youtube.Format) (string, error)
}

// YouTubeResolver resolves YouTube videos in 100% pure Go using kkdai/youtube/v2.
type YouTubeResolver struct {
	fetcher ytFetcher
}

func (YouTubeResolver) Name() string            { return "youtube-kkdai" }
func (YouTubeResolver) Platform() media.Platform { return media.PlatformYouTube }
func (YouTubeResolver) CanHandle(rawURL string) bool {
	return ytHostRe.MatchString(rawURL) && ytIDRe.MatchString(rawURL)
}

func (y YouTubeResolver) Resolve(ctx context.Context, rctx *registry.ResolveContext, rawURL string) (*media.MediaResult, error) {
	m := ytIDRe.FindStringSubmatch(rawURL)
	if len(m) < 2 {
		return nil, media.ErrUnsupportedURL
	}
	videoID := m[1]

	client := y.fetcher
	if client == nil {
		ytClient := &youtube.Client{}
		baseTransport := http.DefaultTransport.(*http.Transport).Clone()
		proxyStr := ""
		if rctx != nil {
			if pp, ok := rctx.Client.(interface{ EffectiveProxyURL() string }); ok {
				proxyStr = pp.EffectiveProxyURL()
			}
			if proxyStr == "" {
				proxyStr = rctx.Settings.Proxy
			}
		}
		if proxyStr != "" {
			if pURL, err := url.Parse(proxyStr); err == nil && (pURL.Scheme == "http" || pURL.Scheme == "https" || pURL.Scheme == "socks5") {
				baseTransport.Proxy = http.ProxyURL(pURL)
			}
		}
		var rt http.RoundTripper = baseTransport
		if rctx != nil && rctx.Cookies != nil {
			if cookieHdr := rctx.Cookies.CookieHeader(string(media.PlatformYouTube)); cookieHdr != "" {
				rt = &cookieRoundTripper{base: baseTransport, cookie: cookieHdr}
			}
		}
		timeout := rctx.Settings.Timeout
		ytClient.HTTPClient = &http.Client{
			Timeout:   timeout,
			Transport: rt,
		}
		client = ytClient
	}

	video, err := client.GetVideoContext(ctx, videoID)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "live stream") {
			return nil, media.ErrUnsupportedURL
		}
		return nil, err
	}
	if video.Duration == 0 && (video.HLSManifestURL != "" || strings.Contains(strings.ToLower(rawURL), "/live/")) {
		return nil, media.ErrUnsupportedURL
	}

	format := pickBestMP4Format(video.Formats)
	if format == nil {
		return nil, media.ErrNoMedia
	}

	streamURL, err := client.GetStreamURLContext(ctx, video, format)
	if err != nil || !strings.HasPrefix(streamURL, "http") {
		if err != nil {
			return nil, err
		}
		return nil, media.ErrNoMedia
	}

	title := extractors.CleanCaption(video.Title)
	author := video.Author
	if author == "" {
		author = video.ChannelHandle
	}
	return &media.MediaResult{
		Platform:    media.PlatformYouTube,
		SourceURL:   rawURL,
		Resolver:    "youtube-kkdai",
		Title:       title,
		Author:      author,
		Caption:     title,
		Description: extractors.CleanCaption(video.Description),
		Stats: media.MediaStats{
			Views: int64(video.Views),
		},
		Items: []media.MediaItem{{
			Kind:     media.KindVideo,
			URL:      streamURL,
			Filename: fmt.Sprintf("yt_%s.mp4", videoID),
			Width:    format.Width,
			Height:   format.Height,
		}},
	}, nil
}

func pickBestMP4Format(formats youtube.FormatList) *youtube.Format {
	// Prefer muxed MP4 with audio so no ffmpeg re-muxing is required on 1 vCPU VPS.
	withAudio := formats.WithAudioChannels()
	if best := bestMP4(withAudio); best != nil {
		return best
	}
	if len(withAudio) > 0 {
		return &withAudio[0]
	}
	return bestMP4(formats)
}

func bestMP4(list youtube.FormatList) *youtube.Format {
	var best *youtube.Format
	for i := range list {
		f := &list[i]
		if !strings.Contains(strings.ToLower(f.MimeType), "video/mp4") {
			continue
		}
		if best == nil || f.Height > best.Height || (f.Height == best.Height && f.Bitrate > best.Bitrate) {
			best = f
		}
	}
	return best
}

type cookieRoundTripper struct {
	base   http.RoundTripper
	cookie string
}

func (c *cookieRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	if clone.Header.Get("Cookie") == "" {
		clone.Header.Set("Cookie", c.cookie)
	}
	return c.base.RoundTrip(clone)
}

package resolvers

import (
	"context"
	"net/http"
	"testing"

	"github.com/kkdai/youtube/v2"

	"github.com/ardiandideyashidiq/ikan-kod/internal/media"
	"github.com/ardiandideyashidiq/ikan-kod/internal/media/auth"
	"github.com/ardiandideyashidiq/ikan-kod/internal/media/registry"
	"github.com/ardiandideyashidiq/ikan-kod/internal/media/transport"
)

type fakeClient struct {
	getFn    func(rawURL string) (*transport.Response, error)
	streamFn func(rawURL string) (*transport.Response, error)
}

func (f *fakeClient) Get(_ context.Context, rawURL string, _ map[string]string) (*transport.Response, error) {
	return f.getFn(rawURL)
}
func (f *fakeClient) Post(_ context.Context, rawURL string, _ map[string]string, _ []byte) (*transport.Response, error) {
	return f.getFn(rawURL)
}
func (f *fakeClient) GetSSR(_ context.Context, rawURL string, _ map[string]string) (*transport.Response, error) {
	return f.streamFn(rawURL)
}
func (f *fakeClient) StreamUntil(_ context.Context, rawURL string, _ map[string]string, _ int64, _ func([]byte) bool) (*transport.Response, error) {
	return f.streamFn(rawURL)
}
func (f *fakeClient) DownloadToFile(_ context.Context, _ string, _ map[string]string, _ string, _ int64, _ transport.ProgressFunc) (int64, error) {
	return 0, nil
}
func (f *fakeClient) Close() error { return nil }

func TestXResolver(t *testing.T) {
	fc := &fakeClient{
		getFn: func(rawURL string) (*transport.Response, error) {
			return &transport.Response{
				StatusCode: http.StatusOK,
				URL:        rawURL,
				Body: []byte(`{
					"text": "Hello &amp; world",
					"mediaDetails": [{
						"video_info": {
							"variants": [
								{"bitrate": 100, "content_type": "video/mp4", "url": "https://video.twimg.com/low.mp4"},
								{"bitrate": 900, "content_type": "video/mp4", "url": "https://video.twimg.com/high.mp4"}
							]
						}
					}]
				}`),
			}, nil
		},
	}

	rctx := &registry.ResolveContext{
		Client:   fc,
		Cookies:  auth.NewStore(),
		Settings: media.SettingsFromEnv(),
	}
	res, err := (XResolver{}).Resolve(context.Background(), rctx, "https://x.com/user/status/123456789")
	if err != nil {
		t.Fatalf("XResolver failed: %v", err)
	}
	if res.Caption != "Hello & world" {
		t.Fatalf("unexpected caption: %q", res.Caption)
	}
	if len(res.Items) != 1 || res.Items[0].URL != "https://video.twimg.com/high.mp4" {
		t.Fatalf("unexpected items: %+v", res.Items)
	}
}

func TestTikTokResolverSSR(t *testing.T) {
	fc := &fakeClient{
		streamFn: func(rawURL string) (*transport.Response, error) {
			return &transport.Response{
				StatusCode: http.StatusOK,
				URL:        rawURL,
				Body: []byte(`<script id="__UNIVERSAL_DATA_FOR_REHYDRATION__">{"__DEFAULT_SCOPE__":{"webapp.video-detail":{"itemInfo":{"itemStruct":{"desc":"test tt","video":{"playAddr":"https://v16.tiktokcdn.com/video.mp4"}}}}}}</script>`),
			}, nil
		},
	}

	rctx := &registry.ResolveContext{
		Client:   fc,
		Cookies:  auth.NewStore(),
		Settings: media.SettingsFromEnv(),
	}
	res, err := (TikTokResolver{}).Resolve(context.Background(), rctx, "https://www.tiktok.com/@u/video/123")
	if err != nil {
		t.Fatalf("TikTokResolver failed: %v", err)
	}
	if res.Caption != "test tt" || len(res.Items) != 1 || res.Items[0].URL != "https://v16.tiktokcdn.com/video.mp4" {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestInstagramResolver(t *testing.T) {
	fc := &fakeClient{
		streamFn: func(rawURL string) (*transport.Response, error) {
			return &transport.Response{
				StatusCode: http.StatusOK,
				URL:        rawURL,
				Body: []byte(`<script type="application/json">{"data":{"caption":{"text":"ig cap"},"video_versions":[{"width":720,"height":1280,"url":"https://scontent.cdninstagram.com/reel.mp4"}]}}</script>`),
			}, nil
		},
	}
	rctx := &registry.ResolveContext{Client: fc, Cookies: auth.NewStore(), Settings: media.SettingsFromEnv()}
	res, err := (InstagramResolver{}).Resolve(context.Background(), rctx, "https://www.instagram.com/reel/abc/")
	if err != nil {
		t.Fatalf("InstagramResolver failed: %v", err)
	}
	if res.Caption != "ig cap" || len(res.Items) != 1 || res.Items[0].URL != "https://scontent.cdninstagram.com/reel.mp4" {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestRedditResolver(t *testing.T) {
	fc := &fakeClient{
		getFn: func(rawURL string) (*transport.Response, error) {
			return &transport.Response{
				StatusCode: http.StatusOK,
				URL:        rawURL,
				Body: []byte(`[{"data":{"children":[{"data":{"title":"Cool vid","secure_media":{"reddit_video":{"fallback_url":"https://v.redd.it/xyz/DASH_720.mp4"}}}}]}}]`),
			}, nil
		},
	}
	rctx := &registry.ResolveContext{Client: fc, Cookies: auth.NewStore(), Settings: media.SettingsFromEnv()}
	res, err := (RedditResolver{}).Resolve(context.Background(), rctx, "https://www.reddit.com/r/test/comments/abc123/cool/")
	if err != nil {
		t.Fatalf("RedditResolver failed: %v", err)
	}
	if res.Title != "Cool vid" || len(res.Items) != 1 || res.Items[0].URL != "https://v.redd.it/xyz/DASH_720.mp4" {
		t.Fatalf("unexpected result: %+v", res)
	}
}

type fakeYTFetcher struct{}

func (fakeYTFetcher) GetVideoContext(_ context.Context, _ string) (*youtube.Video, error) {
	return &youtube.Video{
		Title:  "YT Test",
		Author: "Chan",
		Formats: youtube.FormatList{
			{MimeType: `video/mp4; codecs="avc1"`, Width: 1280, Height: 720, AudioChannels: 2, URL: "https://rr1.googlevideo.com/v.mp4"},
		},
	}, nil
}

func (fakeYTFetcher) GetStreamURLContext(_ context.Context, _ *youtube.Video, f *youtube.Format) (string, error) {
	return f.URL, nil
}

func TestYouTubeResolver(t *testing.T) {
	rctx := &registry.ResolveContext{Cookies: auth.NewStore(), Settings: media.SettingsFromEnv()}
	res, err := (YouTubeResolver{fetcher: fakeYTFetcher{}}).Resolve(context.Background(), rctx, "https://youtu.be/dQw4w9WgXcQ")
	if err != nil {
		t.Fatalf("YouTubeResolver failed: %v", err)
	}
	if res.Title != "YT Test" || len(res.Items) != 1 || res.Items[0].URL != "https://rr1.googlevideo.com/v.mp4" {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestFacebookResolver(t *testing.T) {
	fc := &fakeClient{
		streamFn: func(rawURL string) (*transport.Response, error) {
			return &transport.Response{
				StatusCode: http.StatusOK,
				URL:        rawURL,
				Body: []byte(`<meta property="og:title" content="FB Clip"><script>{"browser_native_hd_url":"https:\/\/video.xx.fbcdn.net\/hd.mp4"}</script>`),
			}, nil
		},
	}
	rctx := &registry.ResolveContext{Client: fc, Cookies: auth.NewStore(), Settings: media.SettingsFromEnv()}
	res, err := (FacebookResolver{}).Resolve(context.Background(), rctx, "https://www.facebook.com/watch/?v=12345")
	if err != nil {
		t.Fatalf("FacebookResolver failed: %v", err)
	}
	if res.Caption != "FB Clip" || len(res.Items) != 1 || res.Items[0].URL != "https://video.xx.fbcdn.net/hd.mp4" {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestFacebookMarketplaceResolver(t *testing.T) {
	fc := &fakeClient{
		streamFn: func(rawURL string) (*transport.Response, error) {
			return &transport.Response{
				StatusCode: http.StatusOK,
				URL:        rawURL,
				Body: []byte(`<meta property="og:title" content="Used Bike"><script>{"formatted_amount":"$120","listing_photos":[{"image":{"uri":"https:\/\/scontent.xx.fbcdn.net\/p1.jpg"}}]}</script>`),
			}, nil
		},
	}
	rctx := &registry.ResolveContext{Client: fc, Cookies: auth.NewStore(), Settings: media.SettingsFromEnv()}
	res, err := (FacebookMarketplaceResolver{}).Resolve(context.Background(), rctx, "https://www.facebook.com/marketplace/item/999888/")
	if err != nil {
		t.Fatalf("FacebookMarketplaceResolver failed: %v", err)
	}
	if res.Caption != "Used Bike — $120" || len(res.Items) != 1 || res.Items[0].URL != "https://scontent.xx.fbcdn.net/p1.jpg" {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestThreadsResolver(t *testing.T) {
	fc := &fakeClient{
		streamFn: func(rawURL string) (*transport.Response, error) {
			return &transport.Response{
				StatusCode: http.StatusOK,
				URL:        rawURL,
				Body: []byte(`<script type="application/json">{"data":{"caption":{"text":"threads cap"},"video_versions":[{"width":720,"height":1280,"url":"https://scontent.cdninstagram.com/t.mp4"}]}}</script>`),
			}, nil
		},
	}
	rctx := &registry.ResolveContext{Client: fc, Cookies: auth.NewStore(), Settings: media.SettingsFromEnv()}
	res, err := (ThreadsResolver{}).Resolve(context.Background(), rctx, "https://www.threads.com/@user/post/DgaRq68nSap")
	if err != nil {
		t.Fatalf("ThreadsResolver failed: %v", err)
	}
	if res.Caption != "threads cap" || len(res.Items) != 1 || res.Items[0].URL != "https://scontent.cdninstagram.com/t.mp4" {
		t.Fatalf("unexpected result: %+v", res)
	}
}

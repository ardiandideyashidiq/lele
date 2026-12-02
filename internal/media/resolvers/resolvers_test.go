package resolvers

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/kkdai/youtube/v2"

	"github.com/ardiandideyashidiq/lele/internal/media"
	"github.com/ardiandideyashidiq/lele/internal/media/auth"
	"github.com/ardiandideyashidiq/lele/internal/media/registry"
	"github.com/ardiandideyashidiq/lele/internal/media/transport"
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
					"favorite_count": 42,
					"conversation_count": 7,
					"retweet_count": 12,
					"views": {"count": "999"},
					"user": {"name": "Alice", "screen_name": "alice"},
					"mediaDetails": [{
						"original_info": {"width": 1920, "height": 1080},
						"video_info": {
							"duration_millis": 15500,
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
	if res.Caption != "Hello & world" || res.Author != "@alice" {
		t.Fatalf("unexpected metadata: author=%q caption=%q", res.Author, res.Caption)
	}
	if res.Stats.Likes != 42 || res.Stats.Comments != 7 || res.Stats.Shares != 12 || res.Stats.Views != 999 {
		t.Fatalf("unexpected stats: %+v", res.Stats)
	}
	if len(res.Items) != 1 || res.Items[0].URL != "https://video.twimg.com/high.mp4" || res.Items[0].Width != 1920 || res.Items[0].Height != 1080 || res.Items[0].Duration != 15.5 {
		t.Fatalf("unexpected items: %+v", res.Items)
	}
}

func TestXResolverMultiPhotoGIFAndFallback(t *testing.T) {
	fc := &fakeClient{
		getFn: func(rawURL string) (*transport.Response, error) {
			return &transport.Response{
				StatusCode: http.StatusOK,
				URL:        rawURL,
				Body: []byte(`{
					"text": "Multi & GIF",
					"favorite_count": 10,
					"conversation_count": 2,
					"user": {"screen_name": "nasa"},
					"mediaDetails": [
						{"media_url_https": "https://pbs.twimg.com/media/p1.jpg", "original_info": {"width": 800, "height": 600}},
						{"media_url_https": "https://pbs.twimg.com/media/p2.jpg", "original_info": {"width": 1024, "height": 768}},
						{"video_info": {"variants": [{"bitrate": 0, "content_type": "video/mp4", "url": "https://video.twimg.com/tweet_video/g.mp4"}]}}
					]
				}`),
			}, nil
		},
	}
	rctx := &registry.ResolveContext{Client: fc, Cookies: auth.NewStore(), Settings: media.SettingsFromEnv()}
	res, err := (XResolver{}).Resolve(context.Background(), rctx, "https://fxtwitter.com/nasa/status/987654321")
	if err != nil {
		t.Fatalf("XResolver multi-photo/GIF failed: %v", err)
	}
	if len(res.Items) != 3 || res.Items[0].Kind != media.KindImage || res.Items[1].Kind != media.KindImage || res.Items[2].Kind != media.KindVideo {
		t.Fatalf("unexpected items: %+v", res.Items)
	}

	// Verify fxtwitter API fallback when syndication returns 404 and AllowThirdParty=true.
	calls := 0
	fcFallback := &fakeClient{
		getFn: func(rawURL string) (*transport.Response, error) {
			calls++
			if calls == 1 {
				return &transport.Response{StatusCode: http.StatusNotFound, URL: rawURL}, nil
			}
			return &transport.Response{
				StatusCode: http.StatusOK,
				URL:        rawURL,
				Body: []byte(`{
					"code": 200,
					"tweet": {
						"text": "FX fallback",
						"likes": 100, "replies": 5, "retweets": 20, "views": 5000,
						"author": {"screen_name": "spacex"},
						"media": {"all": [{"type": "video", "url": "https://video.twimg.com/fx.mp4", "width": 1280, "height": 720, "duration": 9.5}]}
					}
				}`),
			}, nil
		},
	}
	settings := media.SettingsFromEnv()
	settings.AllowThirdParty = true
	rctxFB := &registry.ResolveContext{Client: fcFallback, Cookies: auth.NewStore(), Settings: settings}
	resFB, err := (XResolver{}).Resolve(context.Background(), rctxFB, "https://vxtwitter.com/spacex/status/111222333")
	if err != nil {
		t.Fatalf("XResolver fxtwitter fallback failed: %v", err)
	}
	if resFB.Resolver != "x-fxtwitter-fallback" || resFB.Author != "@spacex" || resFB.Stats.Shares != 20 || resFB.Stats.Views != 5000 || len(resFB.Items) != 1 {
		t.Fatalf("unexpected fallback result: %+v", resFB)
	}

	// Verify text-only tweet returns MediaResult with Author/Caption/Stats and empty Items.
	fcText := &fakeClient{
		getFn: func(rawURL string) (*transport.Response, error) {
			return &transport.Response{
				StatusCode: http.StatusOK,
				URL:        rawURL,
				Body: []byte(`{
					"text": "Just a text tweet",
					"favorite_count": 55,
					"conversation_count": 4,
					"user": {"screen_name": "textuser"}
				}`),
			}, nil
		},
	}
	rctxText := &registry.ResolveContext{Client: fcText, Cookies: auth.NewStore(), Settings: media.SettingsFromEnv()}
	resText, err := (XResolver{}).Resolve(context.Background(), rctxText, "https://x.com/textuser/status/555666777")
	if err != nil {
		t.Fatalf("XResolver text-only tweet failed: %v", err)
	}
	if resText.Author != "@textuser" || resText.Caption != "Just a text tweet" || resText.Stats.Likes != 55 || len(resText.Items) != 0 {
		t.Fatalf("unexpected text-only result: %+v", resText)
	}
}

func TestTikTokResolverSSR(t *testing.T) {
	var gotURL string
	fc := &fakeClient{
		streamFn: func(rawURL string) (*transport.Response, error) {
			gotURL = rawURL
			return &transport.Response{
				StatusCode: http.StatusOK,
				URL:        rawURL,
				Body: []byte(`<script id="__UNIVERSAL_DATA_FOR_REHYDRATION__">{"__DEFAULT_SCOPE__":{"webapp.video-detail":{"itemInfo":{"itemStruct":{"desc":"test tt","author":{"uniqueId":"nasa"},"statsV2":{"diggCount":"100","commentCount":"10","shareCount":"5","playCount":"2500"},"video":{"width":1080,"height":1920,"duration":12,"playAddr":"https://v16.tiktokcdn.com/video.mp4"}}}}}}</script>`),
			}, nil
		},
	}

	rctx := &registry.ResolveContext{
		Client:   fc,
		Cookies:  auth.NewStore(),
		Settings: media.SettingsFromEnv(),
	}
	res, err := (TikTokResolver{}).Resolve(context.Background(), rctx, "https://m.tiktok.com/@u/video/123")
	if err != nil {
		t.Fatalf("TikTokResolver failed: %v", err)
	}
	if gotURL != "https://www.tiktok.com/@u/video/123" {
		t.Fatalf("expected m.tiktok.com rewrite to www.tiktok.com, got %q", gotURL)
	}
	if res.Caption != "test tt" || res.Author != "@nasa" || res.Stats.Likes != 100 || res.Stats.Views != 2500 {
		t.Fatalf("unexpected metadata: %+v", res)
	}
	if len(res.Items) != 1 || res.Items[0].URL != "https://v16.tiktokcdn.com/video.mp4" || res.Items[0].Width != 1080 || res.Items[0].Duration != 12 {
		t.Fatalf("unexpected items: %+v", res.Items)
	}
}

func TestTikTokResolverPhotoSlideshowAndFallback(t *testing.T) {
	fc := &fakeClient{
		streamFn: func(rawURL string) (*transport.Response, error) {
			return &transport.Response{
				StatusCode: http.StatusOK,
				URL:        rawURL,
				Body: []byte(`<script id="__UNIVERSAL_DATA_FOR_REHYDRATION__">{"__DEFAULT_SCOPE__":{"webapp.video-detail":{"itemInfo":{"itemStruct":{"desc":"photo post","author":{"uniqueId":"creator"},"stats":{"diggCount":50,"commentCount":3,"shareCount":2,"playCount":900},"imagePost":{"images":[{"imageWidth":1080,"imageHeight":1440,"imageURL":{"urlList":["https://p16.tiktokcdn.com/img1.jpeg"]}},{"imageWidth":1080,"imageHeight":1440,"imageURL":{"urlList":["https://p16.tiktokcdn.com/img2.jpeg"]}}]}}}}}}</script>`),
			}, nil
		},
	}
	rctx := &registry.ResolveContext{Client: fc, Cookies: auth.NewStore(), Settings: media.SettingsFromEnv()}
	res, err := (TikTokResolver{}).Resolve(context.Background(), rctx, "https://vxtiktok.com/@creator/photo/777")
	if err != nil {
		t.Fatalf("TikTokResolver photo slideshow failed: %v", err)
	}
	if res.Author != "@creator" || res.Caption != "photo post" || res.Stats.Likes != 50 || len(res.Items) != 2 {
		t.Fatalf("unexpected slideshow result: %+v", res)
	}
	if res.Items[0].Kind != media.KindImage || res.Items[0].URL != "https://p16.tiktokcdn.com/img1.jpeg" || res.Items[1].URL != "https://p16.tiktokcdn.com/img2.jpeg" {
		t.Fatalf("unexpected slideshow items: %+v", res.Items)
	}

	// Verify tikwm fallback extracts author, stats, and slideshow images on captcha.
	fcFB := &fakeClient{
		streamFn: func(rawURL string) (*transport.Response, error) {
			return &transport.Response{StatusCode: http.StatusOK, URL: rawURL, Body: []byte(`<html>captcha slardar</html>`)}, nil
		},
		getFn: func(rawURL string) (*transport.Response, error) {
			return &transport.Response{
				StatusCode: http.StatusOK,
				URL:        rawURL,
				Body: []byte(`{"code":0,"msg":"success","data":{"title":"fb slide","author":{"unique_id":"fbuser"},"digg_count":77,"comment_count":8,"share_count":9,"play_count":1234,"images":["https://cdn.tikwm.com/1.jpg","https://cdn.tikwm.com/2.jpg"]}}`),
			}, nil
		},
	}
	settings := media.SettingsFromEnv()
	settings.AllowThirdParty = true
	rctxFB := &registry.ResolveContext{Client: fcFB, Cookies: auth.NewStore(), Settings: settings}
	resFB, err := (TikTokResolver{}).Resolve(context.Background(), rctxFB, "https://vm.tiktok.com/ZM12345/")
	if err != nil {
		t.Fatalf("TikTokResolver tikwm fallback failed: %v", err)
	}
	if resFB.Resolver != "tikwm-fallback" || resFB.Author != "@fbuser" || resFB.Stats.Likes != 77 || resFB.Stats.Views != 1234 || len(resFB.Items) != 2 {
		t.Fatalf("unexpected tikwm fallback result: %+v", resFB)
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
				Body: []byte(`[{"data":{"children":[{"data":{
					"title":"Cool vid",
					"author":"alice",
					"subreddit":"test",
					"selftext":"Watch this clip",
					"ups":420,
					"num_comments":37,
					"num_crossposts":5,
					"view_count":1200,
					"secure_media":{"reddit_video":{"fallback_url":"https://v.redd.it/xyz/DASH_720.mp4","width":1280,"height":720}}
				}}]}}]`),
			}, nil
		},
	}
	rctx := &registry.ResolveContext{Client: fc, Cookies: auth.NewStore(), Settings: media.SettingsFromEnv()}
	res, err := (RedditResolver{}).Resolve(context.Background(), rctx, "https://www.reddit.com/r/test/comments/abc123/cool/")
	if err != nil {
		t.Fatalf("RedditResolver failed: %v", err)
	}
	if res.Title != "Cool vid" || res.Caption != "Cool vid" || res.Description != "Watch this clip" {
		t.Fatalf("unexpected text metadata: %+v", res)
	}
	if res.Author != "r/test · u/alice" {
		t.Fatalf("unexpected author: %q", res.Author)
	}
	if res.Stats.Likes != 420 || res.Stats.Comments != 37 || res.Stats.Shares != 5 || res.Stats.Views != 1200 {
		t.Fatalf("unexpected stats: %+v", res.Stats)
	}
	if len(res.Items) != 1 || res.Items[0].URL != "https://v.redd.it/xyz/DASH_720.mp4" || res.Items[0].Width != 1280 || res.Items[0].Height != 720 {
		t.Fatalf("unexpected items: %+v", res.Items)
	}
}

func TestRedditResolverCrosspostAndGallery(t *testing.T) {
	fc := &fakeClient{
		getFn: func(rawURL string) (*transport.Response, error) {
			return &transport.Response{
				StatusCode: http.StatusOK,
				URL:        rawURL,
				Body: []byte(`[{"data":{"children":[{"data":{
					"title":"Crossposted gallery",
					"author":"bob",
					"subreddit":"pics",
					"selftext":"",
					"ups":99,
					"num_comments":12,
					"num_crossposts":3,
					"crosspost_parent_list":[{
						"selftext":"Parent description",
						"gallery_data":{"items":[{"media_id":"m1"},{"media_id":"m2"}]},
						"media_metadata":{
							"m1":{"s":{"u":"https://preview.redd.it/1.jpg?a=1&amp;b=2","x":800,"y":600}},
							"m2":{"s":{"mp4":"https://preview.redd.it/2.mp4","x":640,"y":480}}
						}
					}]
				}}]}}]`),
			}, nil
		},
	}
	rctx := &registry.ResolveContext{Client: fc, Cookies: auth.NewStore(), Settings: media.SettingsFromEnv()}
	res, err := (RedditResolver{}).Resolve(context.Background(), rctx, "https://www.reddit.com/r/pics/comments/xpost1/title/")
	if err != nil {
		t.Fatalf("RedditResolver crosspost failed: %v", err)
	}
	if res.Description != "Parent description" || res.Author != "r/pics · u/bob" {
		t.Fatalf("unexpected crosspost metadata: %+v", res)
	}
	if len(res.Items) != 2 || res.Items[0].URL != "https://preview.redd.it/1.jpg?a=1&b=2" || res.Items[1].Kind != media.KindVideo {
		t.Fatalf("unexpected crosspost gallery items: %+v", res.Items)
	}
}

func TestRedditResolverShareLinkAndVxFallback(t *testing.T) {
	fc := &fakeClient{
		streamFn: func(rawURL string) (*transport.Response, error) {
			return &transport.Response{
				StatusCode: http.StatusOK,
				URL:        "https://www.reddit.com/r/aww/comments/sh123/cute/",
				Headers:    http.Header{},
			}, nil
		},
		getFn: func(rawURL string) (*transport.Response, error) {
			if rawURL == "https://vxreddit.com/comments/sh123" {
				return &transport.Response{
					StatusCode: http.StatusOK,
					URL:        rawURL,
					Body: []byte(`<meta property="og:site_name" content="u/poster on r/aww - ⬆️ 1.5K | 💬 42" />
						<meta property="og:title" content="Cute dog" />
						<meta property="og:description" content="Good boy" />
						<meta property="og:image" content="https://i.redd.it/dog.jpg" />`),
				}, nil
			}
			return &transport.Response{StatusCode: http.StatusForbidden, URL: rawURL}, nil
		},
	}
	rctx := &registry.ResolveContext{Client: fc, Cookies: auth.NewStore(), Settings: media.SettingsFromEnv()}
	res, err := (RedditResolver{}).Resolve(context.Background(), rctx, "https://www.reddit.com/r/aww/s/AbCdEf1234")
	if err != nil {
		t.Fatalf("RedditResolver /s/ + vxreddit fallback failed: %v", err)
	}
	if res.Resolver != "vxreddit-og" || res.Author != "r/aww · u/poster" || res.Description != "Good boy" {
		t.Fatalf("unexpected vxreddit metadata: %+v", res)
	}
	if res.Stats.Likes != 1500 || res.Stats.Comments != 42 {
		t.Fatalf("unexpected vxreddit stats: %+v", res.Stats)
	}
	if len(res.Items) != 1 || res.Items[0].URL != "https://i.redd.it/dog.jpg" {
		t.Fatalf("unexpected vxreddit items: %+v", res.Items)
	}
}

func TestRedditResolverTextOnlyAndRegistry(t *testing.T) {
	fc := &fakeClient{
		getFn: func(rawURL string) (*transport.Response, error) {
			if rawURL == "https://vxreddit.com/comments/txt123" {
				return &transport.Response{StatusCode: http.StatusNotFound, URL: rawURL}, nil
			}
			return &transport.Response{
				StatusCode: http.StatusOK,
				URL:        rawURL,
				Body: []byte(`[{"data":{"children":[{"data":{
					"title":"AskReddit question",
					"author":"curious",
					"subreddit":"AskReddit",
					"selftext":"What is your favorite Go tip?",
					"ups":123,
					"num_comments":45
				}}]}}]`),
			}, nil
		},
	}
	rctx := &registry.ResolveContext{Client: fc, Cookies: auth.NewStore(), Settings: media.SettingsFromEnv()}
	reg := registry.New([]registry.Resolver{RedditResolver{}}, false)
	res, err := reg.Resolve(context.Background(), rctx, "https://www.reddit.com/r/AskReddit/comments/txt123/question/")
	if err != nil {
		t.Fatalf("Registry.Resolve text-only Reddit failed: %v", err)
	}
	if len(res.Items) != 0 {
		t.Fatalf("expected 0 items for text-only post, got %d", len(res.Items))
	}
	if res.Title != "AskReddit question" || res.Caption != "AskReddit question" || res.Description != "What is your favorite Go tip?" {
		t.Fatalf("unexpected text-only metadata: %+v", res)
	}
	if res.Author != "r/AskReddit · u/curious" || res.Stats.Likes != 123 || res.Stats.Comments != 45 {
		t.Fatalf("unexpected author/stats: %+v", res)
	}
}

type fakeYTFetcher struct{}

func (fakeYTFetcher) GetVideoContext(_ context.Context, _ string) (*youtube.Video, error) {
	return &youtube.Video{
		Title:       "YT Test",
		Author:      "Chan",
		Description: "Full YT description",
		Views:       98765,
		Duration:    213 * time.Second,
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
	urls := []string{
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		"https://youtu.be/dQw4w9WgXcQ",
		"https://www.youtube.com/shorts/dQw4w9WgXcQ",
		"https://www.youtube.com/live/dQw4w9WgXcQ",
	}
	r := YouTubeResolver{fetcher: fakeYTFetcher{}}
	for _, u := range urls {
		if !r.CanHandle(u) {
			t.Fatalf("YouTubeResolver.CanHandle(%q) = false, want true", u)
		}
		res, err := r.Resolve(context.Background(), rctx, u)
		if err != nil {
			t.Fatalf("YouTubeResolver(%q) failed: %v", u, err)
		}
		if res.Title != "YT Test" || res.Caption != "YT Test" || res.Author != "Chan" || res.Description != "Full YT description" {
			t.Fatalf("unexpected metadata for %q: %+v", u, res)
		}
		if res.Stats.Views != 98765 {
			t.Fatalf("unexpected views for %q: %+v", u, res.Stats)
		}
		if len(res.Items) != 1 || res.Items[0].URL != "https://rr1.googlevideo.com/v.mp4" {
			t.Fatalf("unexpected items for %q: %+v", u, res.Items)
		}
	}
}

type fakeYTLiveFetcher struct{}

func (fakeYTLiveFetcher) GetVideoContext(_ context.Context, _ string) (*youtube.Video, error) {
	return &youtube.Video{
		Title:          "24/7 Live",
		Author:         "LiveChan",
		Duration:       0,
		HLSManifestURL: "https://manifest.googlevideo.com/live.m3u8",
	}, nil
}

func (fakeYTLiveFetcher) GetStreamURLContext(_ context.Context, _ *youtube.Video, f *youtube.Format) (string, error) {
	return f.URL, nil
}

func TestYouTubeResolverFiltersLiveStream(t *testing.T) {
	rctx := &registry.ResolveContext{Cookies: auth.NewStore(), Settings: media.SettingsFromEnv()}
	r := YouTubeResolver{fetcher: fakeYTLiveFetcher{}}
	_, err := r.Resolve(context.Background(), rctx, "https://www.youtube.com/live/jfKfPfyJRdk")
	if err != media.ErrUnsupportedURL {
		t.Fatalf("expected ErrUnsupportedURL for active live stream, got %v", err)
	}
}

func TestFacebookResolver(t *testing.T) {
	fc := &fakeClient{
		streamFn: func(rawURL string) (*transport.Response, error) {
			return &transport.Response{
				StatusCode: http.StatusOK,
				URL:        rawURL,
				Body: []byte(`<meta property="og:title" content="FB Clip"><script>{
					"browser_native_hd_url":"https:\/\/video.xx.fbcdn.net\/hd.mp4",
					"actors":[{"name":"Elveena Aly"}],
					"message":{"text":"Hello \ud83d\udc3e\ud83d\ude38"},
					"unified_reactors":{"count":1360849},
					"total_comment_count":3245,
					"share_count_reduced":"23\u00a0rb",
					"video_view_count":5000000
				}</script>`),
			}, nil
		},
	}
	rctx := &registry.ResolveContext{Client: fc, Cookies: auth.NewStore(), Settings: media.SettingsFromEnv()}
	res, err := (FacebookResolver{}).Resolve(context.Background(), rctx, "https://www.facebook.com/watch/?v=12345")
	if err != nil {
		t.Fatalf("FacebookResolver failed: %v", err)
	}
	if res.Author != "Elveena Aly" || res.Title != "FB Clip" || res.Description != "Hello 🐾😸" {
		t.Fatalf("unexpected text metadata: author=%q title=%q caption=%q desc=%q", res.Author, res.Title, res.Caption, res.Description)
	}
	if res.Stats.Likes != 1360849 || res.Stats.Comments != 3245 || res.Stats.Shares != 23000 || res.Stats.Views != 5000000 {
		t.Fatalf("unexpected stats: %+v", res.Stats)
	}
	if len(res.Items) != 1 || res.Items[0].URL != "https://video.xx.fbcdn.net/hd.mp4" {
		t.Fatalf("unexpected items: %+v", res.Items)
	}
}

func TestFacebookMarketplaceResolver(t *testing.T) {
	fc := &fakeClient{
		streamFn: func(rawURL string) (*transport.Response, error) {
			return &transport.Response{
				StatusCode: http.StatusOK,
				URL:        rawURL,
				Body: []byte(`<meta property="og:title" content="Used Bike"><script>{
					"marketplace_listing_title":"Used Bike 2024",
					"formatted_amount_zeros_stripped":"$120",
					"redacted_description":{"text":"Great condition\nPick up only"},
					"marketplace_listing_seller":{"name":"Jane Doe"},
					"listing_photos":[{"image":{"uri":"https:\/\/scontent.xx.fbcdn.net\/p1.jpg"}}]
				}</script>`),
			}, nil
		},
	}
	rctx := &registry.ResolveContext{Client: fc, Cookies: auth.NewStore(), Settings: media.SettingsFromEnv()}
	res, err := (FacebookMarketplaceResolver{}).Resolve(context.Background(), rctx, "https://www.facebook.com/marketplace/item/999888/")
	if err != nil {
		t.Fatalf("FacebookMarketplaceResolver failed: %v", err)
	}
	if res.Title != "Used Bike 2024" || res.Author != "Jane Doe" || res.Caption != "Used Bike 2024 — $120" || res.Description != "Great condition\nPick up only" {
		t.Fatalf("unexpected metadata: %+v", res)
	}
	if len(res.Items) != 1 || res.Items[0].URL != "https://scontent.xx.fbcdn.net/p1.jpg" {
		t.Fatalf("unexpected items: %+v", res.Items)
	}
}

func TestInstagramOGFallbackFiltersLogoAndParsesMeta(t *testing.T) {
	// Static login-wall logo should be rejected by parseInstagramOG.
	logoHTML := []byte(`<meta property="og:title" content="Instagram" /><meta property="og:image" content="https://static.cdninstagram.com/rsrc.php/v4/yD/r/logo.png" />`)
	if got := parseInstagramOG(logoHTML, "https://www.instagram.com/p/abc/", "instagram-og"); got != nil {
		t.Fatalf("expected nil for static logo placeholder, got %+v", got)
	}

	// Real OG metadata should extract author, likes, comments, and caption.
	realHTML := []byte(`<meta property="og:title" content="Egg (@world_record_egg) • Instagram" />
		<meta property="og:description" content="60M likes, 3.7M comments - world_record_egg on January 4, 2019: &quot;Set a world record&quot;" />
		<meta property="og:image" content="https://instagram.xx.fbcdn.net/egg.jpg" />`)
	got := parseInstagramOG(realHTML, "https://www.instagram.com/p/BsOGulcndj-/", "instagram-og")
	if got == nil {
		t.Fatal("expected non-nil OG result")
	}
	if got.Author != "@world_record_egg" || got.Caption != "Set a world record" {
		t.Fatalf("unexpected OG text: author=%q caption=%q", got.Author, got.Caption)
	}
	if got.Stats.Likes != 60000000 || got.Stats.Comments != 3700000 {
		t.Fatalf("unexpected OG stats: %+v", got.Stats)
	}
}

func TestThreadsResolver(t *testing.T) {
	fc := &fakeClient{
		streamFn: func(rawURL string) (*transport.Response, error) {
			return &transport.Response{
				StatusCode: http.StatusOK,
				URL:        rawURL,
				Body: []byte(`<script type="application/json">{"data":{
					"user":{"username":"zuck"},
					"caption":{"text":"threads cap"},
					"like_count":1500,
					"text_post_app_info":{"direct_reply_count":42,"repost_count":19},
					"video_versions":[{"width":720,"height":1280,"url":"https://scontent.cdninstagram.com/t.mp4"}]
				}}</script>`),
			}, nil
		},
	}
	rctx := &registry.ResolveContext{Client: fc, Cookies: auth.NewStore(), Settings: media.SettingsFromEnv()}
	res, err := (ThreadsResolver{}).Resolve(context.Background(), rctx, "https://www.threads.com/@user/post/DgaRq68nSap")
	if err != nil {
		t.Fatalf("ThreadsResolver failed: %v", err)
	}
	if res.Author != "@zuck" || res.Caption != "threads cap" || res.Stats.Likes != 1500 || res.Stats.Comments != 42 || res.Stats.Shares != 19 {
		t.Fatalf("unexpected metadata: %+v", res)
	}
	if len(res.Items) != 1 || res.Items[0].URL != "https://scontent.cdninstagram.com/t.mp4" {
		t.Fatalf("unexpected items: %+v", res.Items)
	}
}

func TestThreadsResolverTextOnly(t *testing.T) {
	fc := &fakeClient{
		streamFn: func(rawURL string) (*transport.Response, error) {
			return &transport.Response{
				StatusCode: http.StatusOK,
				URL:        rawURL,
				Body: []byte(`<script type="application/json">{"data":{
					"user":{"username":"zuck"},
					"caption":{"text":"Let's do this. Welcome to Threads."},
					"like_count":500000,
					"text_post_app_info":{"direct_reply_count":12000,"repost_count":8500}
				}}</script>`),
			}, nil
		},
	}
	rctx := &registry.ResolveContext{Client: fc, Cookies: auth.NewStore(), Settings: media.SettingsFromEnv()}
	res, err := (ThreadsResolver{}).Resolve(context.Background(), rctx, "https://www.threads.net/@zuck/post/CuU-b8NS42W")
	if err != nil {
		t.Fatalf("ThreadsResolver text-only failed: %v", err)
	}
	if res.Author != "@zuck" || res.Caption != "Let's do this. Welcome to Threads." || len(res.Items) != 0 {
		t.Fatalf("unexpected text-only result: %+v", res)
	}
	if res.Stats.Likes != 500000 || res.Stats.Comments != 12000 || res.Stats.Shares != 8500 {
		t.Fatalf("unexpected text-only stats: %+v", res.Stats)
	}
}

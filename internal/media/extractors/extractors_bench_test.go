package extractors

import (
	"strings"
	"testing"
)

func BenchmarkBalancedObject(b *testing.B) {
	pad := strings.Repeat("<div>padding html content</div>", 500)
	page := pad + `<script id="__UNIVERSAL_DATA_FOR_REHYDRATION__">{"__DEFAULT_SCOPE__":{"webapp.video-detail":{"itemInfo":{"itemStruct":{"desc":"hello world","video":{"playAddr":"https://v16.tiktokcdn.com/video.mp4","bitrateInfo":[{"PlayAddr":{"UrlList":["https://a.example/1.mp4","https://b.example/2.mp4"]}}]}}}}}}</script>` + pad

	b.ReportAllocs()
	for b.Loop() {
		obj := BalancedObject(page, "__UNIVERSAL_DATA_FOR_REHYDRATION__")
		if obj == nil {
			b.Fatal("expected object")
		}
	}
}

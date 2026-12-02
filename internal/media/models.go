package media

// Platform identifies a supported social media platform.
type Platform string

const (
	PlatformFacebook  Platform = "facebook"
	PlatformYouTube   Platform = "youtube"
	PlatformTikTok    Platform = "tiktok"
	PlatformInstagram Platform = "instagram"
	PlatformReddit    Platform = "reddit"
	PlatformX         Platform = "x"
	PlatformThreads   Platform = "threads"
	PlatformGitHub    Platform = "github"
	PlatformUnknown   Platform = "unknown"
)

// MediaKind identifies the type of a media item.
type MediaKind string

const (
	KindVideo MediaKind = "video"
	KindImage MediaKind = "image"
	KindAudio MediaKind = "audio"
)

// MediaItem represents a single downloadable media asset.
type MediaItem struct {
	Kind      MediaKind         `json:"kind"`
	URL       string            `json:"url"`
	AudioURL  string            `json:"audio_url,omitempty"`
	Filename  string            `json:"filename,omitempty"`
	Width     int               `json:"width,omitempty"`
	Height    int               `json:"height,omitempty"`
	Duration  float64           `json:"duration,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	LocalPath string            `json:"local_path,omitempty"`
	SizeBytes int64             `json:"size_bytes,omitempty"`
}

// MediaStats holds engagement metrics extracted from a post.
type MediaStats struct {
	Likes    int64 `json:"likes,omitempty"`
	Comments int64 `json:"comments,omitempty"`
	Shares   int64 `json:"shares,omitempty"`
	Views    int64 `json:"views,omitempty"`
}

// HasAny reports whether at least one metric is non-zero.
func (s MediaStats) HasAny() bool {
	return s.Likes > 0 || s.Comments > 0 || s.Shares > 0 || s.Views > 0
}

// MediaResult is the resolved output for a social media URL.
type MediaResult struct {
	Platform    Platform    `json:"platform"`
	SourceURL   string      `json:"source_url"`
	Resolver    string      `json:"resolver"`
	Title       string      `json:"title,omitempty"`
	Author      string      `json:"author,omitempty"`
	Caption     string      `json:"caption,omitempty"`
	Description string      `json:"description,omitempty"`
	Stats       MediaStats  `json:"stats,omitempty"`
	Items       []MediaItem `json:"items"`
	FromCache   bool        `json:"from_cache,omitempty"`
}

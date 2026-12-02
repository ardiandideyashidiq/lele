package resolvers

import "github.com/ardiandideyashidiq/ikan-kod/internal/media/registry"

// All returns the ordered list of platform resolvers.
func All() []registry.Resolver {
	return []registry.Resolver{
		XResolver{},
		TikTokResolver{},
		InstagramResolver{},
		RedditResolver{},
		YouTubeResolver{},
		FacebookMarketplaceResolver{},
		FacebookResolver{},
		ThreadsResolver{},
	}
}

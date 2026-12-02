package registry

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/ardiandideyashidiq/lele/internal/media"
	"github.com/ardiandideyashidiq/lele/internal/media/auth"
	"github.com/ardiandideyashidiq/lele/internal/media/transport"
)

// ResolveContext bundles dependencies passed to every platform resolver.
type ResolveContext struct {
	Client   transport.Client
	Cookies  *auth.Store
	Settings media.Settings
}

// Resolver extracts downloadable media items from a social media URL.
type Resolver interface {
	Name() string
	Platform() media.Platform
	CanHandle(rawURL string) bool
	Resolve(ctx context.Context, rctx *ResolveContext, rawURL string) (*media.MediaResult, error)
}

type breakerState struct {
	failures  int
	openUntil time.Time
}

// Registry manages ordered resolvers with circuit breaking (3 failures -> 300s cooldown).
type Registry struct {
	resolvers       []Resolver
	allowThirdParty bool
	maxFailures     int
	cooldown        time.Duration

	mu      sync.Mutex
	breaker map[string]*breakerState
}

// New creates a Registry with the given ordered resolvers.
func New(resolvers []Resolver, allowThirdParty bool) *Registry {
	return &Registry{
		resolvers:       resolvers,
		allowThirdParty: allowThirdParty,
		maxFailures:     3,
		cooldown:        300 * time.Second,
		breaker:         make(map[string]*breakerState),
	}
}

// Resolve tries all eligible resolvers for rawURL in order.
func (r *Registry) Resolve(ctx context.Context, rctx *ResolveContext, rawURL string) (*media.MediaResult, error) {
	var matched bool
	var lastErr error

	for _, res := range r.resolvers {
		name := res.Name()
		if !r.allowThirdParty && strings.Contains(strings.ToLower(name), "fallback") {
			continue
		}
		if !res.CanHandle(rawURL) {
			continue
		}
		matched = true
		if r.isOpen(name) {
			continue
		}

		out, err := res.Resolve(ctx, rctx, rawURL)
		if err == nil && out != nil && (len(out.Items) > 0 || out.Caption != "" || out.Description != "") {
			r.recordSuccess(name)
			if out.Resolver == "" {
				out.Resolver = name
			}
			if out.Platform == "" {
				out.Platform = res.Platform()
			}
			return out, nil
		}
		if err != nil {
			r.recordFailure(name)
			lastErr = &media.ResolveError{Resolver: name, Err: err}
		}
	}

	if !matched {
		return nil, media.ErrUnsupportedURL
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, media.ErrNoMedia
}

func (r *Registry) isOpen(name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, ok := r.breaker[name]
	if !ok {
		return false
	}
	if time.Now().Before(st.openUntil) {
		return true
	}
	if !st.openUntil.IsZero() {
		st.failures = 0
		st.openUntil = time.Time{}
	}
	return false
}

func (r *Registry) recordSuccess(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.breaker, name)
}

func (r *Registry) recordFailure(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, ok := r.breaker[name]
	if !ok {
		st = &breakerState{}
		r.breaker[name] = st
	}
	st.failures++
	if st.failures >= r.maxFailures {
		st.openUntil = time.Now().Add(r.cooldown)
	}
}

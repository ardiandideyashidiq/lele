package media

import (
	"errors"
	"fmt"
)

var (
	ErrUnsupportedURL = errors.New("unsupported URL")
	ErrNoMedia        = errors.New("no downloadable media found")
	ErrAuthRequired   = errors.New("authentication or cookies required")
	ErrRateLimited    = errors.New("rate limited by platform")
	ErrFileTooLarge   = errors.New("media exceeds maximum allowed size")
	ErrAllFailed      = errors.New("all resolvers failed")
)

// ResolveError wraps a resolver-specific failure.
type ResolveError struct {
	Resolver string
	Err      error
}

func (e *ResolveError) Error() string {
	return fmt.Sprintf("resolver %s: %v", e.Resolver, e.Err)
}

func (e *ResolveError) Unwrap() error {
	return e.Err
}

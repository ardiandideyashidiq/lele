# Resolvers & Architecture

## Request Pipeline

1. **Link Cache (`internal/media/cache`)**: Thread-safe in-memory TTL cache (default 15 min) with bounded expired-entry pruning at 256+ entries.
2. **Resolver Registry (`internal/media/registry`)**:
   - Iterates resolvers in `resolvers.All()` order.
   - Skips any resolver whose name contains `fallback` unless `SOSMED_ALLOW_THIRD_PARTY=1`.
   - Applies a per-resolver **circuit breaker** (3 consecutive failures → 300s cooldown).
3. **Dual HTTP Transport (`internal/media/transport`)**:
   - **API client**: Pooled HTTP/2 (`MaxIdleConnsPerHost=16`), used for JSON APIs and `DownloadToFile`.
   - **SSR client**: `imroc/req/v3` with `ImpersonateFirefox()` (uTLS + HTTP/2 settings + header order) and `DisableAutoReadResponse()` for `StreamUntil` early-abort.
   - **Zero-buffer streaming**: `DownloadToFile` reuses 32 KiB buffers from `sync.Pool`, enforces `SOSMED_MAX_BYTES`, and retries up to 3x with HTTP `Range: bytes=<offset>-` on mid-stream errors.

## Adding a New Resolver

1. Add a `Platform` constant in `internal/media/models.go` (if new).
2. Implement `registry.Resolver` in `internal/media/resolvers/<platform>.go`:
   - `Name() string`
   - `Platform() media.Platform`
   - `CanHandle(rawURL string) bool`
   - `Resolve(ctx context.Context, rctx *registry.ResolveContext, rawURL string) (*media.MediaResult, error)`
3. Register it in `internal/media/resolvers/all.go`.
4. Add an offline unit test in `internal/media/resolvers/resolvers_test.go` using `fakeClient` (never hit live sites in `go test`).

## Running Tests & Benchmarks

```bash
# Offline unit tests with race detector
go test -race -v ./...

# Static analysis
go vet ./...

# Allocation & throughput benchmarks
go test -run=^$ -bench=. -benchmem -count=6 ./internal/media/transport ./internal/media/extractors
```

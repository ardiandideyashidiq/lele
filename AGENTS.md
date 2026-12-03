# AGENTS.md

`lele` is a single-binary Go social-media downloader CLI and Telegram bot, built for
low-resource Linux VPSes (1 vCPU / 2 GB). Module: `github.com/ardiandideyashidiq/lele`.
Pure Go, no Python/yt-dlp/Deno runtime deps. Requires Go 1.27.4 (see `go.mod`).

## Commands

```bash
make test        # go test -race -v ./...  (offline; never hits live sites)
make vet         # go vet ./...
make build       # dist/lele
make build-vps   # dist/lele-linux-amd64, CGO_ENABLED=0 static
```

Single test/package:

```bash
go test -race -v ./internal/media/resolvers -run TestXResolver
go test -race -v ./internal/media/transport
```

Benchmarks (from `docs/resolvers.md`):

```bash
go test -run=^$ -bench=. -benchmem -count=6 ./internal/media/transport ./internal/media/extractors
```

Manual runs:

```bash
go run ./cmd/lele --resolve-only "<url>"
go run ./cmd/lele --json --out ./out "<url>"
BOT_TOKEN=123:abc go run ./cmd/lele bot
BOT_TOKEN=123:abc go run ./cmd/lele test-send --chat <id> "<url>"
```

`test-send` without `--chat` picks an arbitrary configured admin (map iteration order),
so pass `--chat` when the target matters.

The release workflow (`.github/workflows/release.yml`) runs on `v*` tags or manual
dispatch (test, vet, static build, GitHub release). There is no PR/push CI, so run
`make test && make vet` locally before committing.

## Git workflow

- Automatically commit each completed change after verifying with `make test && make vet` (no need to ask before committing).

## Layout / flow

- `cmd/lele/main.go` — Cobra CLI: root URL command (`--resolve-only`, `--json`, `-o`),
  `bot`, `test-send`, `--lock-cookies` / `--unlock-cookies`.
- `internal/media` — core pipeline: `config.go` (env → `Settings`) →
  `engine` (cache + registry + transport) → `registry` (ordered resolvers, circuit
  breaker) → `resolvers` → `transport` (dual HTTP clients).
- `internal/bot` — Telegram handlers, allowlist storage, progress UI, uploads.
- `internal/env` — loads `.env` from the current working directory only, without
  overriding already-set env vars.
- `deploy/lele.service` — systemd unit (`GOMEMLIMIT=512MiB`, `MemoryMax=768M`).
- `docs/` — architecture and deployment notes. `docs/README.md`'s platform table
  omits the GitHub resolver; `internal/media/resolvers/all.go` is the source of truth.

## Adding or changing a resolver

1. Implement `registry.Resolver` (`Name`, `Platform`, `CanHandle`, `Resolve`) in
   `internal/media/resolvers/<platform>.go`.
2. Register it in `internal/media/resolvers/all.go` — order matters (first matching
   resolver wins).
3. Resolver names containing `"fallback"` are skipped unless `LELE_ALLOW_THIRD_PARTY=1`.
4. Add offline tests in `resolvers_test.go` using the `fakeClient`. Tests must not hit
   live sites. SSR resolvers need `streamFn`; API resolvers use `getFn`.
5. If adding a platform, add the constant in `internal/media/models.go`.

Registry behavior: 3 consecutive resolver failures open a 300s circuit breaker.
`Resolve` succeeds only if the result has items, a caption, or a description.

## Transport quirks

- Two clients: pooled API client (`Get`/`Post`) and a Firefox-impersonating SSR client
  (`GetSSR`/`StreamUntil`).
- `StreamUntil` aborts early when the stop predicate matches; use
  `extractors.MakeScriptStop` / `BalancedObject` for embedded JSON.
- `DownloadToFile` writes `<dst>.part`, enforces `LELE_MAX_BYTES`, resumes with HTTP
  `Range` up to 3 attempts, and uses 4 parallel range requests for files ≥ 4 MiB when
  the server supports ranges.
- `trojan://` / `vless://` proxy URLs auto-start a local HTTP CONNECT bridge
  (`internal/media/wsproxy`); close it through `Engine.Close()` / `DualClient.Close()`.

## Configuration gotchas

- All media settings use `LELE_*` env vars with defaults: `cookies/`, `out/`, `logs/`,
  cache under `XDG_CACHE_HOME` (or `~/.cache/lele`), `LELE_MAX_CONCURRENCY=3`.
- `.env` is read only from the process working directory; missing file is ignored.
- `LELE_VAULT_PASSWORD` + `cookies.enc` decrypts cookies into memory at startup; the
  vault format is wire-compatible with the Python `lele` implementation.
- Proxy comes from `LELE_PROXY`, else `HTTPS_PROXY`/`ALL_PROXY` only when it is a
  `trojan://` or `vless://` URL (normal HTTP(S) proxy vars are not auto-picked).
- GitHub resolver uses `GITHUB_TOKEN` (no `LELE_` prefix) for API rate limits.

## Bot constraints

- Token: `BOT_TOKEN` or `LELE_BOT_TOKEN`.
- Private chats are admin-only when `LELE_ADMIN_IDS` is set; with no admins configured,
  any private chat is allowed. Groups must be in `LELE_ALLOWED_CHAT_IDS` or in
  `$XDG_CONFIG_HOME/lele/allowed_chats.json` (managed by `!allowgroup`, `!denygroup`,
  `!groups`; admin only).
- All bot messages require a `!` prefix (`!` or `!help` shows help).
- Per-message URL limit is 10; media groups send at most 10 files, first item carries
  the caption. Downloads go to an OS temp dir and are deleted after upload.
- App logging uses `log/slog`; CLI user-facing output uses `fmt` in `cmd/lele`.

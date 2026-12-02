# ikan-kod Documentation

**ikan-kod** (`sosmed` Go rewrite) is a single-binary, 100% pure-Go social media downloader CLI and Telegram bot built for low-resource Linux servers (e.g., 1 vCPU / 2 GB RAM VPS).

## Documentation Index

- [VPS Deployment Guide](deployment-vps.md) — Cross-compiling, `.env` configuration, `systemd` unit, `GOMEMLIMIT` tuning, and local Bot API server.
- [Cookies, Vault & Proxy](cookies-and-proxy.md) — Netscape cookies (`cookies/<platform>.txt`), encrypted `cookies.enc` vault, and `trojan://`/`vless://` WS-TLS proxy bridge.
- [Resolvers & Architecture](resolvers.md) — How the 8 platform resolvers, dual HTTP transport, circuit breaker, and offline tests work.

## Supported Platforms

| Platform | Resolver | Transport / Engine | Cookies File |
| :--- | :--- | :--- | :--- |
| **X / Twitter** | `x-syndication` | HTTP/2 JSON (`cdn.syndication.twimg.com`) | `cookies/x.txt` (optional) |
| **YouTube** | `youtube-kkdai` | Pure Go (`kkdai/youtube/v2` + `goja`) | — |
| **TikTok** | `tiktok-ssr` | Firefox TLS `StreamUntil` (+ optional `tikwm`) | `cookies/tiktok.txt` (optional) |
| **Instagram** | `instagram-embedded-graphql` | Firefox TLS `StreamUntil` JSON scanner | `cookies/instagram.txt` (optional) |
| **Threads** | `threads-embedded-graphql` | Firefox TLS `StreamUntil` JSON scanner | `cookies/threads.txt` |
| **Reddit** | `reddit-json` / `vxreddit-og` | SSR `/s/` expansion + JSON + OpenGraph fallback | `cookies/reddit.txt` (optional) |
| **Facebook** | `facebook-ssr` | Firefox TLS `StreamUntil` (video HD/SD + photos) | `cookies/facebook.txt` (optional) |
| **Facebook Marketplace** | `facebook-marketplace` | Firefox TLS `StreamUntil` (listing photos + price) | `cookies/facebook.txt` (optional) |

## Quickstart

```bash
# Run all tests with race detector
make test

# Build static Linux amd64 binary
make build-vps

# Resolve a URL without downloading
./dist/sosmed-linux-amd64 --resolve-only "https://x.com/SpaceX/status/1845442658397049011"

# Download a URL to ./out
./dist/sosmed-linux-amd64 "https://www.youtube.com/watch?v=jNQXAC9IVRw"

# Run the Telegram bot
BOT_TOKEN=123:abc ./dist/sosmed-linux-amd64 bot
```

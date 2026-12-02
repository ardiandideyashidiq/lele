# VPS Deployment Guide (Ubuntu 24.04 — 1 vCPU / 2 GB RAM)

`lele` compiles to a single static binary (`CGO_ENABLED=0`) with zero runtime dependencies (no Python, no virtualenv, no `yt-dlp`, no Deno).

## 1. Cross-Compile Locally

Build on your development machine so the 1 vCPU VPS never spends CPU/RAM compiling:

```bash
make build-vps
# Output: dist/lele-linux-amd64
```

## 2. Copy Binary & Unit File to VPS

```bash
ssh user@vps "sudo mkdir -p /opt/lele && sudo chown $USER:$USER /opt/lele"
scp dist/lele-linux-amd64 user@vps:/opt/lele/lele
scp deploy/lele.service user@vps:/tmp/lele.service
ssh user@vps "sudo mv /tmp/lele.service /etc/systemd/system/lele.service"
```

## 3. Configure `/opt/lele/.env`

```dotenv
# Required
BOT_TOKEN=123456789:ABCDEF...

# Admin Telegram user IDs (comma-separated) for /allowgroup, /denygroup, /groups
LELE_ADMIN_IDS=12345678

# Optional: pre-allowed group chat IDs (negative IDs)
LELE_ALLOWED_CHAT_IDS=-1001234567890

# Optional: auto-unlock cookies.enc into memory at startup
LELE_VAULT_PASSWORD=your-vault-password

# Optional: limit concurrent downloads (default: 3, ideal for 1 vCPU)
LELE_MAX_CONCURRENCY=3

# Optional: local Telegram Bot API server (supports uploads up to 2 GiB)
# LELE_BOT_API_URL=http://127.0.0.1:8081

# Optional: HTTP/SOCKS5 or Trojan/VLESS WS-TLS proxy
# LELE_PROXY=trojan://password@proxy.example.com:443?type=ws&path=/ws
```

## 4. Enable & Start `systemd` Service

The included unit (`deploy/lele.service`) sets:
- `Environment=GOMEMLIMIT=512MiB` — keeps Go's GC well below the 2 GB VPS RAM ceiling.
- `MemoryMax=768M` — hard cgroup safety cap.
- `Restart=always` with `RestartSec=5`.

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now lele
sudo systemctl status lele
```

## 5. Monitoring

```bash
# Live logs
journalctl -u lele -f

# Check RSS memory usage (typically ~15-25 MB idle)
ps -o pid,rss,vsz,cmd -p $(pgrep -f "/opt/lele/lele")
```

## Bot Admin Commands

- `/allowgroup [chat_id]` — Allow current group (or given ID) in `$XDG_CONFIG_HOME/lele/allowed_chats.json`.
- `/denygroup [chat_id]` — Remove group from allowlist.
- `/groups` — List all allowed group IDs.

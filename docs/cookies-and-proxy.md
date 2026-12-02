# Cookies, Vault & Proxy

## 1. Netscape Cookie Files

Place exported Netscape-format cookies in `cookies/<platform>.txt` (or set `SOSMED_COOKIE_DIR`):

- `cookies/threads.txt`
- `cookies/instagram.txt`
- `cookies/facebook.txt`
- `cookies/tiktok.txt`
- `cookies/reddit.txt`
- `cookies/x.txt`

The engine automatically loads all `*.txt` files from `SOSMED_COOKIE_DIR` on startup.

## 2. Encrypted Cookie Vault (`cookies.enc`)

The vault format is **100% wire-compatible** with Python `sosmed`:
- Header: `SOSMED1\x00` (8 bytes) + random salt (16 bytes)
- KDF: `scrypt(N=32768, r=8, p=1, keyLen=32)`
- Cipher: Fernet (`AES-128-CBC` + `HMAC-SHA256`) over a `.tar.gz` archive of `cookies/*.txt`

### Locking & Unlocking

```bash
# Encrypt cookies/ into cookies.enc
SOSMED_VAULT_PASSWORD="my-password" ./dist/sosmed-linux-amd64 --lock-cookies

# Decrypt cookies.enc back to cookies/
SOSMED_VAULT_PASSWORD="my-password" ./dist/sosmed-linux-amd64 --unlock-cookies
```

When `SOSMED_VAULT_PASSWORD` is set and `cookies.enc` exists, both the CLI and `sosmed bot` automatically decrypt cookies **purely into memory** without writing plaintext files to disk.

## 3. Proxy & Trojan / VLESS WS-TLS Bridge

Set `SOSMED_PROXY` (or `HTTPS_PROXY` / `ALL_PROXY`):

- Standard proxies: `http://host:port`, `https://host:port`, `socks5://host:port`
- WebSocket-TLS tunnels:
  - `trojan://<password>@<server>:<port>?type=ws&path=/ws&host=<host>&sni=<sni>`
  - `vless://<uuid>@<server>:<port>?type=ws&path=/ws&host=<host>&sni=<sni>`

When a `trojan://` or `vless://` URL is detected, `internal/media/transport` automatically starts a local `127.0.0.1:0` HTTP `CONNECT` bridge (`internal/media/wsproxy`) and closes it cleanly on shutdown.

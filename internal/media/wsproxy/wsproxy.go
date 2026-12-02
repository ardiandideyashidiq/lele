package wsproxy

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
)

// Config holds parsed Trojan or VLESS WebSocket-TLS parameters.
type Config struct {
	Scheme     string // "trojan" or "vless"
	Server     string
	Port       int
	Secret     []byte // 56-byte hex SHA-224 for trojan, 16-byte UUID for vless
	Path       string
	HostHeader string
	SNI        string
	UseTLS     bool
}

// IsWSProxyURL reports whether rawURL uses a supported trojan:// or vless:// scheme.
func IsWSProxyURL(rawURL string) bool {
	lower := strings.ToLower(strings.TrimSpace(rawURL))
	return strings.HasPrefix(lower, "trojan://") || strings.HasPrefix(lower, "vless://")
}

// ParseURL parses a trojan:// or vless:// URI into Config.
func ParseURL(rawURL string) (Config, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return Config{}, err
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "trojan" && scheme != "vless" {
		return Config{}, fmt.Errorf("expected trojan:// or vless:// URL, got %q", u.Scheme)
	}
	user := ""
	if u.User != nil {
		user = u.User.Username()
	}
	host := u.Hostname()
	if user == "" || host == "" {
		return Config{}, fmt.Errorf("%s:// URL must include credentials and host", scheme)
	}

	var secret []byte
	if scheme == "trojan" {
		sum := sha256.Sum224([]byte(user))
		secret = []byte(hex.EncodeToString(sum[:]))
	} else {
		parsed, err := parseUUID(user)
		if err != nil {
			return Config{}, fmt.Errorf("invalid vless UUID: %w", err)
		}
		secret = parsed
	}

	port := 443
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err == nil && n > 0 {
			port = n
		}
	}

	q := u.Query()
	path := q.Get("path")
	if path == "" {
		path = "/"
	}
	hostHdr := q.Get("host")
	if hostHdr == "" {
		hostHdr = host
	}
	sni := q.Get("sni")
	if sni == "" {
		sni = hostHdr
	}
	sec := strings.ToLower(q.Get("security"))
	useTLS := sec != "none"

	return Config{
		Scheme:     scheme,
		Server:     host,
		Port:       port,
		Secret:     secret,
		Path:       path,
		HostHeader: hostHdr,
		SNI:        sni,
		UseTLS:     useTLS,
	}, nil
}

func parseUUID(s string) ([]byte, error) {
	clean := strings.ReplaceAll(strings.TrimSpace(s), "-", "")
	if len(clean) != 32 {
		return nil, errors.New("UUID must be 32 hex characters")
	}
	return hex.DecodeString(clean)
}

// Bridge runs a local HTTP CONNECT proxy that tunnels connections over Trojan/VLESS WS-TLS.
type Bridge struct {
	cfg      Config
	listener net.Listener
	wg       sync.WaitGroup
}

// Start starts the local HTTP CONNECT bridge on 127.0.0.1:0.
func Start(rawURL string) (*Bridge, error) {
	cfg, err := ParseURL(rawURL)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	b := &Bridge{cfg: cfg, listener: ln}
	b.wg.Add(1)
	go b.serve()
	return b, nil
}

// ProxyURL returns the local HTTP proxy URL (e.g. "http://127.0.0.1:54321").
func (b *Bridge) ProxyURL() string {
	return "http://" + b.listener.Addr().String()
}

// Close stops the local bridge listener.
func (b *Bridge) Close() error {
	err := b.listener.Close()
	b.wg.Wait()
	return err
}

func (b *Bridge) serve() {
	defer b.wg.Done()
	for {
		conn, err := b.listener.Accept()
		if err != nil {
			return
		}
		go b.handleClient(conn)
	}
}

func (b *Bridge) handleClient(clientConn net.Conn) {
	defer clientConn.Close()

	br := bufio.NewReader(clientConn)
	req, err := http.ReadRequest(br)
	if err != nil || req.Method != http.MethodConnect {
		_, _ = clientConn.Write([]byte("HTTP/1.1 405 Method Not Allowed\r\n\r\n"))
		return
	}

	targetHost, targetPortStr, err := net.SplitHostPort(req.Host)
	if err != nil {
		targetHost = req.Host
		targetPortStr = "443"
	}
	targetPort, _ := strconv.Atoi(targetPortStr)

	wsConn, err := b.dialWS()
	if err != nil {
		_, _ = clientConn.Write([]byte("HTTP/1.1 502 Bad Gateway\r\n\r\n"))
		return
	}
	defer wsConn.Close()

	// Write Trojan/VLESS tunnel header inside the first WS binary frame.
	hdr := b.buildTunnelHeader(targetHost, uint16(targetPort))
	if err := writeWSFrame(wsConn, hdr); err != nil {
		_, _ = clientConn.Write([]byte("HTTP/1.1 502 Bad Gateway\r\n\r\n"))
		return
	}

	_, _ = clientConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))

	done := make(chan struct{}, 2)
	// client -> ws
	go func() {
		buf := make([]byte, 32*1024)
		for {
			n, err := br.Read(buf)
			if n > 0 {
				if wErr := writeWSFrame(wsConn, buf[:n]); wErr != nil {
					break
				}
			}
			if err != nil {
				break
			}
		}
		done <- struct{}{}
	}()

	// ws -> client
	go func() {
		wsReader := bufio.NewReader(wsConn)
		first := true
		for {
			payload, err := readWSFrame(wsReader)
			if err != nil {
				break
			}
			if first && b.cfg.Scheme == "vless" && len(payload) >= 2 {
				addonLen := int(payload[1])
				if len(payload) >= 2+addonLen {
					payload = payload[2+addonLen:]
				}
				first = false
			}
			if len(payload) > 0 {
				if _, wErr := clientConn.Write(payload); wErr != nil {
					break
				}
			}
		}
		done <- struct{}{}
	}()

	<-done
}

func (b *Bridge) dialWS() (net.Conn, error) {
	addr := net.JoinHostPort(b.cfg.Server, strconv.Itoa(b.cfg.Port))
	var conn net.Conn
	var err error
	if b.cfg.UseTLS {
		conn, err = tls.Dial("tcp", addr, &tls.Config{ServerName: b.cfg.SNI})
	} else {
		conn, err = net.Dial("tcp", addr)
	}
	if err != nil {
		return nil, err
	}

	keyBytes := make([]byte, 16)
	_, _ = rand.Read(keyBytes)
	wsKey := base64.StdEncoding.EncodeToString(keyBytes)

	handshake := fmt.Sprintf(
		"GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n",
		b.cfg.Path, b.cfg.HostHeader, wsKey,
	)
	if _, err := conn.Write([]byte(handshake)); err != nil {
		conn.Close()
		return nil, err
	}

	br := bufio.NewReader(conn)
	statusLine, err := br.ReadString('\n')
	if err != nil || !strings.Contains(statusLine, "101") {
		conn.Close()
		return nil, fmt.Errorf("ws upgrade failed: %q", strings.TrimSpace(statusLine))
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			conn.Close()
			return nil, err
		}
		if line == "\r\n" || line == "\n" {
			break
		}
	}
	return conn, nil
}

func (b *Bridge) buildTunnelHeader(host string, port uint16) []byte {
	var out []byte
	if b.cfg.Scheme == "trojan" {
		out = append(out, b.cfg.Secret...)
		out = append(out, '\r', '\n', 0x01) // CMD CONNECT
		out = append(out, 0x03, byte(len(host)))
		out = append(out, host...)
		out = binary.BigEndian.AppendUint16(out, port)
		out = append(out, '\r', '\n')
		return out
	}
	// VLESS v0: version(1) + uuid(16) + addonLen(1) + cmd(1) + port(2) + addrType(1=domain:2) + len + host
	out = append(out, 0x00)
	out = append(out, b.cfg.Secret...)
	out = append(out, 0x00, 0x01)
	out = binary.BigEndian.AppendUint16(out, port)
	out = append(out, 0x02, byte(len(host)))
	out = append(out, host...)
	return out
}

func writeWSFrame(w io.Writer, payload []byte) error {
	var hdr []byte
	hdr = append(hdr, 0x82) // FIN + binary frame
	n := len(payload)
	switch {
	case n < 126:
		hdr = append(hdr, byte(0x80|n))
	case n < 65536:
		hdr = append(hdr, 0x80|126)
		hdr = binary.BigEndian.AppendUint16(hdr, uint16(n))
	default:
		hdr = append(hdr, 0x80|127)
		hdr = binary.BigEndian.AppendUint64(hdr, uint64(n))
	}
	mask := make([]byte, 4)
	_, _ = rand.Read(mask)
	hdr = append(hdr, mask...)

	masked := make([]byte, n)
	for i := 0; i < n; i++ {
		masked[i] = payload[i] ^ mask[i&3]
	}
	if _, err := w.Write(hdr); err != nil {
		return err
	}
	_, err := w.Write(masked)
	return err
}

func readWSFrame(r *bufio.Reader) ([]byte, error) {
	b0, err := r.ReadByte()
	if err != nil {
		return nil, err
	}
	b1, err := r.ReadByte()
	if err != nil {
		return nil, err
	}
	opcode := b0 & 0x0f
	if opcode == 0x08 {
		return nil, io.EOF
	}
	masked := (b1 & 0x80) != 0
	length := uint64(b1 & 0x7f)
	if length == 126 {
		var ext [2]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return nil, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	} else if length == 127 {
		var ext [8]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return nil, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(r, mask[:]); err != nil {
			return nil, err
		}
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i&3]
		}
	}
	return payload, nil
}

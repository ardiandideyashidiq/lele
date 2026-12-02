package transport

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/imroc/req/v3"

	"github.com/ardiandideyashidiq/ikan-kod/internal/media"
	"github.com/ardiandideyashidiq/ikan-kod/internal/media/wsproxy"
)

// Response is a minimal HTTP response returned by Client methods.
type Response struct {
	StatusCode int
	URL        string
	Headers    http.Header
	Body       []byte
}

// ProgressFunc is called periodically during DownloadToFile.
type ProgressFunc func(downloaded, total int64)

// Client defines the HTTP transport interface used by resolvers and downloaders.
// Tests can implement this interface with offline fakes.
type Client interface {
	Get(ctx context.Context, rawURL string, headers map[string]string) (*Response, error)
	Post(ctx context.Context, rawURL string, headers map[string]string, body []byte) (*Response, error)
	GetSSR(ctx context.Context, rawURL string, headers map[string]string) (*Response, error)
	StreamUntil(ctx context.Context, rawURL string, headers map[string]string, maxBytes int64, stopFn func(chunk []byte) bool) (*Response, error)
	DownloadToFile(ctx context.Context, rawURL string, headers map[string]string, dstPath string, maxBytes int64, onProgress ProgressFunc) (int64, error)
	Close() error
}

// copyBufPool reuses 128 KiB I/O buffers across StreamUntil and DownloadToFile.
// Pooling eliminates heap allocations per download and cuts read/write syscalls by 4x vs 32 KiB.
var copyBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 128*1024)
		return &b
	},
}

const (
	parallelMinBytes = 4 * 1024 * 1024 // use 4-way HTTP Range chunks for files >= 4 MiB
	parallelChunks   = 4
)

// DualClient wraps two imroc/req/v3 clients:
// - api: standard HTTP/2 pooled client for JSON APIs and CDN downloads
// - ssr: Firefox TLS-impersonated client with manual response streaming
type DualClient struct {
	api      *req.Client
	ssr      *req.Client
	bridge   *wsproxy.Bridge
	proxyURL string
}

// EffectiveProxyURL returns the active HTTP/SOCKS5 proxy URL (including the
// local wsproxy HTTP CONNECT bridge URL when trojan:// or vless:// is configured).
func (d *DualClient) EffectiveProxyURL() string {
	return d.proxyURL
}

// NewDualClient creates a DualClient configured from media.Settings.
func NewDualClient(cfg media.Settings) *DualClient {
	connectTimeout := cfg.ConnectTimeout
	if connectTimeout <= 0 {
		connectTimeout = 2 * time.Second
	}
	dialer := &net.Dialer{Timeout: connectTimeout, KeepAlive: 30 * time.Second}

	api := req.C().
		SetTimeout(cfg.Timeout).
		DisableAutoReadResponse()
	api.Transport.DialContext = dialer.DialContext
	api.Transport.TLSHandshakeTimeout = connectTimeout
	api.Transport.MaxIdleConns = 64
	api.Transport.MaxIdleConnsPerHost = 16
	api.Transport.ReadBufferSize = 128 * 1024
	api.Transport.WriteBufferSize = 128 * 1024

	ssr := req.C().
		SetTimeout(cfg.Timeout).
		ImpersonateFirefox().
		DisableAutoReadResponse()
	ssr.Transport.DialContext = dialer.DialContext
	ssr.Transport.TLSHandshakeTimeout = connectTimeout
	ssr.Transport.MaxIdleConns = 32
	ssr.Transport.MaxIdleConnsPerHost = 8
	ssr.Transport.ReadBufferSize = 128 * 1024

	var bridge *wsproxy.Bridge
	proxyURL := cfg.Proxy
	if wsproxy.IsWSProxyURL(proxyURL) {
		if b, err := wsproxy.Start(proxyURL); err == nil {
			bridge = b
			proxyURL = b.ProxyURL()
		}
	}
	if proxyURL != "" {
		api.SetProxyURL(proxyURL)
		ssr.SetProxyURL(proxyURL)
	}

	return &DualClient{api: api, ssr: ssr, bridge: bridge, proxyURL: proxyURL}
}

func (d *DualClient) Get(ctx context.Context, rawURL string, headers map[string]string) (*Response, error) {
	return d.do(ctx, d.api, http.MethodGet, rawURL, headers, nil)
}

func (d *DualClient) Post(ctx context.Context, rawURL string, headers map[string]string, body []byte) (*Response, error) {
	return d.do(ctx, d.api, http.MethodPost, rawURL, headers, body)
}

func (d *DualClient) GetSSR(ctx context.Context, rawURL string, headers map[string]string) (*Response, error) {
	return d.do(ctx, d.ssr, http.MethodGet, rawURL, headers, nil)
}

func (d *DualClient) do(ctx context.Context, c *req.Client, method, rawURL string, headers map[string]string, body []byte) (*Response, error) {
	r := c.R().SetContext(ctx)
	for k, v := range headers {
		r.SetHeader(k, v)
	}
	if len(body) > 0 {
		r.SetBodyBytes(body)
	}
	resp, err := r.Send(method, rawURL)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
	if err != nil {
		return nil, err
	}
	finalURL := rawURL
	if resp.Request != nil && resp.Request.RawRequest != nil && resp.Request.RawRequest.URL != nil {
		finalURL = resp.Request.RawRequest.URL.String()
	}
	return &Response{
		StatusCode: resp.StatusCode,
		URL:        finalURL,
		Headers:    resp.Header.Clone(),
		Body:       data,
	}, nil
}

// StreamUntil streams an SSR response in chunks and aborts early as soon as
// stopFn returns true or maxBytes is reached.
func (d *DualClient) StreamUntil(ctx context.Context, rawURL string, headers map[string]string, maxBytes int64, stopFn func(accumulated []byte) bool) (*Response, error) {
	r := d.ssr.R().SetContext(ctx)
	for k, v := range headers {
		r.SetHeader(k, v)
	}
	resp, err := r.Get(rawURL)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if maxBytes <= 0 {
		maxBytes = 4 * 1024 * 1024
	}
	var buf bytes.Buffer
	buf.Grow(128 * 1024)
	bp := copyBufPool.Get().(*[]byte)
	defer copyBufPool.Put(bp)
	chunk := *bp
	for int64(buf.Len()) < maxBytes {
		n, readErr := resp.Body.Read(chunk)
		if n > 0 {
			buf.Write(chunk[:n])
			if stopFn != nil && stopFn(buf.Bytes()) {
				break
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return nil, readErr
		}
	}

	finalURL := rawURL
	if resp.Request != nil && resp.Request.RawRequest != nil && resp.Request.RawRequest.URL != nil {
		finalURL = resp.Request.RawRequest.URL.String()
	}
	return &Response{
		StatusCode: resp.StatusCode,
		URL:        finalURL,
		Headers:    resp.Header.Clone(),
		Body:       buf.Bytes(),
	}, nil
}

// DownloadToFile streams a remote media URL directly to dstPath using a 32 KB
// buffer, enforcing maxBytes with HTTP Range resume & retry on mid-stream errors.
func (d *DualClient) DownloadToFile(ctx context.Context, rawURL string, headers map[string]string, dstPath string, maxBytes int64, onProgress ProgressFunc) (int64, error) {
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return 0, err
	}
	tmpPath := dstPath + ".part"
	f, err := os.Create(tmpPath)
	if err != nil {
		return 0, err
	}
	cleanup := true
	defer func() {
		f.Close()
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	const maxAttempts = 3
	bp := copyBufPool.Get().(*[]byte)
	defer copyBufPool.Put(bp)
	buf := *bp
	bw := bufio.NewWriterSize(f, 256*1024)
	var written int64
	var totalSize int64 = -1
	lastTick := time.Now()

	for attempt := 0; attempt < maxAttempts; attempt++ {
		r := d.api.R().SetContext(ctx)
		for k, v := range headers {
			r.SetHeader(k, v)
		}
		if written > 0 {
			r.SetHeader("Range", fmt.Sprintf("bytes=%d-", written))
		}
		resp, reqErr := r.Get(rawURL)
		if reqErr != nil {
			if attempt == maxAttempts-1 || ctx.Err() != nil {
				return written, reqErr
			}
			continue
		}

		// Fast path: if file >= 4 MiB and server supports HTTP Range, download 4 chunks in parallel.
		if attempt == 0 && written == 0 && resp.StatusCode == http.StatusOK &&
			resp.ContentLength >= parallelMinBytes &&
			strings.Contains(strings.ToLower(resp.Header.Get("Accept-Ranges")), "bytes") &&
			(maxBytes <= 0 || resp.ContentLength <= maxBytes) {
			total := resp.ContentLength
			resp.Body.Close()
			if err := d.downloadParallel(ctx, rawURL, headers, f, total, onProgress); err == nil {
				if err := f.Close(); err != nil {
					return total, err
				}
				if err := os.Rename(tmpPath, dstPath); err != nil {
					return total, err
				}
				cleanup = false
				return total, nil
			}
			// Fallback to sequential download if parallel chunks fail.
			_ = f.Truncate(0)
			_, _ = f.Seek(0, io.SeekStart)
			bw.Reset(f)
			continue
		}

		if resp.StatusCode == http.StatusOK && written > 0 {
			// Server ignored Range header; restart from beginning.
			if _, sErr := f.Seek(0, io.SeekStart); sErr != nil {
				resp.Body.Close()
				return written, sErr
			}
			if tErr := f.Truncate(0); tErr != nil {
				resp.Body.Close()
				return written, tErr
			}
			bw.Reset(f)
			written = 0
		} else if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
			resp.Body.Close()
			return written, fmt.Errorf("download failed with HTTP %d", resp.StatusCode)
		}

		if totalSize < 0 && resp.ContentLength > 0 {
			totalSize = written + resp.ContentLength
		}
		if maxBytes > 0 && totalSize > maxBytes {
			resp.Body.Close()
			return written, media.ErrFileTooLarge
		}

		var readErr error
		for {
			n, rErr := resp.Body.Read(buf)
			if n > 0 {
				written += int64(n)
				if maxBytes > 0 && written > maxBytes {
					resp.Body.Close()
					return written, media.ErrFileTooLarge
				}
				if _, wErr := bw.Write(buf[:n]); wErr != nil {
					resp.Body.Close()
					return written, wErr
				}
				if onProgress != nil && time.Since(lastTick) >= 250*time.Millisecond {
					onProgress(written, totalSize)
					lastTick = time.Now()
				}
			}
			if rErr != nil {
				readErr = rErr
				break
			}
		}
		resp.Body.Close()

		if readErr == io.EOF {
			break
		}
		if attempt == maxAttempts-1 || ctx.Err() != nil {
			return written, readErr
		}
	}

	if err := bw.Flush(); err != nil {
		return written, err
	}
	if onProgress != nil {
		onProgress(written, totalSize)
	}
	if err := f.Close(); err != nil {
		return written, err
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		return written, err
	}
	cleanup = false
	return written, nil
}

func (d *DualClient) downloadParallel(ctx context.Context, rawURL string, headers map[string]string, f *os.File, total int64, onProgress ProgressFunc) error {
	if err := f.Truncate(total); err != nil {
		return err
	}
	chunkSize := (total + parallelChunks - 1) / parallelChunks
	var downloaded atomic.Int64
	var firstErr error
	var errOnce sync.Once
	pctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var wg sync.WaitGroup
	for i := 0; i < parallelChunks; i++ {
		start := int64(i) * chunkSize
		if start >= total {
			break
		}
		end := start + chunkSize - 1
		if end >= total {
			end = total - 1
		}
		wg.Add(1)
		go func(start, end int64) {
			defer wg.Done()
			bp := copyBufPool.Get().(*[]byte)
			defer copyBufPool.Put(bp)
			buf := *bp

			r := d.api.R().SetContext(pctx)
			for k, v := range headers {
				r.SetHeader(k, v)
			}
			r.SetHeader("Range", fmt.Sprintf("bytes=%d-%d", start, end))
			resp, err := r.Get(rawURL)
			if err != nil {
				errOnce.Do(func() { firstErr = err; cancel() })
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusPartialContent {
				errOnce.Do(func() { firstErr = fmt.Errorf("expected 206, got %d", resp.StatusCode); cancel() })
				return
			}

			offset := start
			for {
				n, rErr := resp.Body.Read(buf)
				if n > 0 {
					if _, wErr := f.WriteAt(buf[:n], offset); wErr != nil {
						errOnce.Do(func() { firstErr = wErr; cancel() })
						return
					}
					offset += int64(n)
					cur := downloaded.Add(int64(n))
					if onProgress != nil {
						onProgress(cur, total)
					}
				}
				if rErr != nil {
					if rErr != io.EOF {
						errOnce.Do(func() { firstErr = rErr; cancel() })
					}
					return
				}
			}
		}(start, end)
	}
	wg.Wait()
	return firstErr
}

// Close closes idle connections on both pooled clients and stops any WS proxy bridge.
func (d *DualClient) Close() error {
	d.api.CloseIdleConnections()
	d.ssr.CloseIdleConnections()
	if d.bridge != nil {
		return d.bridge.Close()
	}
	return nil
}

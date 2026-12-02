package auth

import (
	"bufio"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Store holds parsed Netscape cookies keyed by platform name (e.g. "instagram").
type Store struct {
	mu      sync.RWMutex
	cookies map[string][]*http.Cookie
}

// NewStore creates an empty cookie store.
func NewStore() *Store {
	return &Store{
		cookies: make(map[string][]*http.Cookie),
	}
}

// LoadDir reads all *.txt Netscape cookie files from dir.
func (s *Store) LoadDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".txt") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		platform := strings.TrimSuffix(e.Name(), ".txt")
		s.SetRaw(platform, string(data))
	}
	return nil
}

// LoadMemory populates cookies from an in-memory map {filename: content} (e.g. from vault).
func (s *Store) LoadMemory(files map[string]string) {
	for name, content := range files {
		if !strings.HasSuffix(name, ".txt") {
			continue
		}
		platform := strings.TrimSuffix(name, ".txt")
		s.SetRaw(platform, content)
	}
}

// SetRaw parses Netscape cookie text and stores it under platform.
func (s *Store) SetRaw(platform, text string) {
	parsed := ParseNetscape(text)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cookies[strings.ToLower(platform)] = parsed
}

// Get returns a copy of cookies for the given platform.
func (s *Store) Get(platform string) []*http.Cookie {
	s.mu.RLock()
	defer s.mu.RUnlock()
	list := s.cookies[strings.ToLower(platform)]
	if len(list) == 0 {
		return nil
	}
	out := make([]*http.Cookie, len(list))
	copy(out, list)
	return out
}

// CookieHeader formats all cookies for a platform into a single HTTP Cookie header value.
func (s *Store) CookieHeader(platform string) string {
	list := s.Get(platform)
	if len(list) == 0 {
		return ""
	}
	parts := make([]string, 0, len(list))
	for _, c := range list {
		parts = append(parts, c.Name+"="+c.Value)
	}
	return strings.Join(parts, "; ")
}

// ParseNetscape parses Netscape/Mozilla cookies.txt format.
func ParseNetscape(text string) []*http.Cookie {
	var out []*http.Cookie
	scanner := bufio.NewScanner(strings.NewReader(text))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		httpOnly := false
		if strings.HasPrefix(line, "#HttpOnly_") {
			httpOnly = true
			line = strings.TrimPrefix(line, "#HttpOnly_")
		} else if strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) < 7 {
			continue
		}
		domain := fields[0]
		path := fields[2]
		secure := strings.EqualFold(fields[3], "TRUE")
		expSec, _ := strconv.ParseInt(fields[4], 10, 64)
		name := fields[5]
		value := fields[6]
		if name == "" {
			continue
		}
		c := &http.Cookie{
			Name:     name,
			Value:    value,
			Domain:   domain,
			Path:     path,
			Secure:   secure,
			HttpOnly: httpOnly,
		}
		if expSec > 0 {
			c.Expires = time.Unix(expSec, 0)
		}
		out = append(out, c)
	}
	return out
}

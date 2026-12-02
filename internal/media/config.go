package media

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const defaultMaxBytes int64 = 2 * 1024 * 1024 * 1024 // 2 GiB

// Settings holds runtime configuration for the media engine.
type Settings struct {
	CookieDir       string
	CookieVault     string
	OutDir          string
	LogDir          string
	CacheDir        string
	CacheEnabled    bool
	CacheTTL        time.Duration
	LinkCacheTTL    time.Duration
	Impersonate     string
	Timeout         time.Duration
	ConnectTimeout  time.Duration
	ResolveTimeout  time.Duration
	MaxBytes        int64
	AllowThirdParty bool
	Verbose         bool
	Proxy           string
	MaxConcurrency  int
}

// SettingsFromEnv builds Settings from environment variables with defaults
// matching the original Python implementation.
func SettingsFromEnv() Settings {
	return Settings{
		CookieDir:       envPath("LELE_COOKIE_DIR", "cookies"),
		CookieVault:     envPath("LELE_COOKIE_VAULT", "cookies.enc"),
		OutDir:          envPath("LELE_OUT_DIR", "out"),
		LogDir:          envPath("LELE_LOG_DIR", "logs"),
		CacheDir:        envPath("LELE_CACHE_DIR", defaultCacheDir()),
		CacheEnabled:    envBool("LELE_CACHE", true),
		CacheTTL:        time.Duration(envInt("LELE_CACHE_TTL", 3600)) * time.Second,
		LinkCacheTTL:    time.Duration(envInt("LELE_LINK_CACHE_TTL", 900)) * time.Second,
		Impersonate:     envString("LELE_IMPERSONATE", "firefox"),
		Timeout:         time.Duration(envInt("LELE_TIMEOUT", 40)) * time.Second,
		ConnectTimeout:  time.Duration(envFloat("LELE_CONNECT_TIMEOUT", 2.0) * float64(time.Second)),
		ResolveTimeout:  time.Duration(envFloat("LELE_RESOLVE_TIMEOUT", 5.0) * float64(time.Second)),
		MaxBytes:        envInt64("LELE_MAX_BYTES", defaultMaxBytes),
		AllowThirdParty: envBool("LELE_ALLOW_THIRD_PARTY", false),
		Verbose:         envBool("LELE_VERBOSE", true),
		Proxy:           defaultProxy(),
		MaxConcurrency:  envInt("LELE_MAX_CONCURRENCY", 3),
	}
}

func envString(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envPath(key, fallback string) string {
	v := envString(key, fallback)
	if strings.HasPrefix(v, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, v[2:])
		}
	}
	return v
}

func defaultCacheDir() string {
	if base := strings.TrimSpace(os.Getenv("XDG_CACHE_HOME")); base != "" {
		return filepath.Join(base, "lele")
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".cache", "lele")
	}
	return filepath.Join(os.TempDir(), "lele-cache")
}

func envBool(key string, fallback bool) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	if v == "" {
		return fallback
	}
	switch v {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}

func envInt(key string, fallback int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	if n, err := strconv.Atoi(v); err == nil && n > 0 {
		return n
	}
	return fallback
}

func envInt64(key string, fallback int64) int64 {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
		return n
	}
	return fallback
}

func envFloat(key string, fallback float64) float64 {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 {
		return f
	}
	return fallback
}

func defaultProxy() string {
	if explicit := strings.TrimSpace(os.Getenv("LELE_PROXY")); explicit != "" {
		return explicit
	}
	for _, key := range []string{"HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy"} {
		val := strings.TrimSpace(os.Getenv(key))
		lower := strings.ToLower(val)
		if strings.HasPrefix(lower, "trojan://") || strings.HasPrefix(lower, "vless://") {
			return val
		}
	}
	return ""
}

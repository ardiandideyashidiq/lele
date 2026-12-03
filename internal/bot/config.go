package bot

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const twoGiB int64 = 2 * 1024 * 1024 * 1024

// Config holds Telegram bot settings loaded from environment variables.
type Config struct {
	Token              string
	AdminIDs           map[int64]struct{}
	EnvAllowedChatIDs  map[int64]struct{}
	ConfigHome         string
	MaxUploadBytes     int64
	MaxLinksPerMessage int
	MaxConcurrency     int
	APIURL             string
	LKPatcherCmd       string
}

// AllowedChatsPath returns the persistent JSON path for allowed group IDs.
func (c Config) AllowedChatsPath() string {
	return filepath.Join(c.ConfigHome, "lele", "allowed_chats.json")
}

// ConfigFromEnv reads bot configuration from environment variables.
func ConfigFromEnv() (Config, error) {
	token := strings.TrimSpace(os.Getenv("BOT_TOKEN"))
	if token == "" {
		token = strings.TrimSpace(os.Getenv("LELE_BOT_TOKEN"))
	}
	if token == "" {
		return Config{}, fmt.Errorf("set BOT_TOKEN (or LELE_BOT_TOKEN) before starting the bot")
	}

	cfgHome := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
	if cfgHome == "" {
		if home, err := os.UserHomeDir(); err == nil {
			cfgHome = filepath.Join(home, ".config")
		} else {
			cfgHome = "."
		}
	}

	maxUpload := twoGiB
	if raw := strings.TrimSpace(os.Getenv("LELE_MAX_UPLOAD_BYTES")); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v > 0 {
			maxUpload = v
		}
	}

	maxConc := 3
	if raw := strings.TrimSpace(os.Getenv("LELE_MAX_CONCURRENCY")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			maxConc = v
		}
	}

	apiURL := strings.TrimSpace(os.Getenv("LELE_BOT_API_URL"))
	if apiURL == "" {
		apiURL = strings.TrimSpace(os.Getenv("TELEGRAM_API_URL"))
	}

	lkCmd := strings.TrimSpace(os.Getenv("LELE_LKPATCHER_CMD"))
	if lkCmd == "" {
		lkCmd = "lkpatcher"
	}

	return Config{
		Token:              token,
		AdminIDs:           parseIDSet(os.Getenv("LELE_ADMIN_IDS")),
		EnvAllowedChatIDs:  parseIDSet(os.Getenv("LELE_ALLOWED_CHAT_IDS")),
		ConfigHome:         cfgHome,
		MaxUploadBytes:     maxUpload,
		MaxLinksPerMessage: 10,
		MaxConcurrency:     maxConc,
		APIURL:             apiURL,
		LKPatcherCmd:       lkCmd,
	}, nil
}

func parseIDSet(raw string) map[int64]struct{} {
	out := make(map[int64]struct{})
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if id, err := strconv.ParseInt(part, 10, 64); err == nil {
			out[id] = struct{}{}
		}
	}
	return out
}

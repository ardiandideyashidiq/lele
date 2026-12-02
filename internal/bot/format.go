package bot

import (
	"fmt"
	"html"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ardiandideyashidiq/lele/internal/media"
)

const maxTelegramCaption = 1024

// FormatCaptionHTML builds a rich Telegram HTML caption with bold header,
// clickable source link, expandable blockquote ("Read more" accordion) for
// long captions/descriptions, and an inline engagement stats bar.
func FormatCaptionHTML(res *media.MediaResult) string {
	if res == nil {
		return ""
	}

	var headerParts []string
	if res.Author != "" {
		headerParts = append(headerParts, "<b>"+html.EscapeString(res.Author)+"</b>")
	}
	platLabel := strings.ToUpper(string(res.Platform[:1])) + string(res.Platform[1:])
	if res.SourceURL != "" {
		headerParts = append(headerParts, fmt.Sprintf(`<a href="%s">%s</a>`, html.EscapeString(res.SourceURL), html.EscapeString(platLabel)))
	} else {
		headerParts = append(headerParts, "<b>"+html.EscapeString(platLabel)+"</b>")
	}
	header := strings.Join(headerParts, " · ")

	statsLine := formatStats(res.Platform, res.Stats)

	// Combine Caption and Description cleanly without duplication.
	body := strings.TrimSpace(res.Caption)
	desc := strings.TrimSpace(res.Description)
	if desc != "" && desc != body {
		if body != "" {
			body = body + "\n\n" + desc
		} else {
			body = desc
		}
	}

	// Reserve budget for header, stats, and blockquote tags.
	overhead := len(header) + len(statsLine) + 48
	maxBody := maxTelegramCaption - overhead
	if maxBody < 80 {
		maxBody = 80
	}

	var sections []string
	sections = append(sections, header)

	if body != "" {
		escaped := escapeAndTrim(body, maxBody)
		useExpandable := utf8.RuneCountInString(body) > 140 || strings.Count(body, "\n") >= 2
		if useExpandable {
			sections = append(sections, "<blockquote expandable>"+escaped+"</blockquote>")
		} else {
			sections = append(sections, escaped)
		}
	}

	if statsLine != "" {
		sections = append(sections, statsLine)
	}

	return strings.Join(sections, "\n\n")
}

// FormatProgressBar renders a multi-line real-time Unicode progress bar with speed in HTML.
// phase should be "Downloading" or "Uploading".
func FormatProgressBar(phase string, done, total int64, elapsed time.Duration) string {
	const width = 12
	icon := "⬇️"
	if strings.EqualFold(phase, "uploading") {
		icon = "⬆️"
	}

	speedStr := "—"
	if sec := elapsed.Seconds(); sec > 0.05 && done > 0 {
		speedStr = formatBytes(int64(float64(done)/sec)) + "/s"
	}

	if total <= 0 {
		return fmt.Sprintf("%s <b>%s</b>\n📦 %s · ⚡ %s",
			icon, html.EscapeString(phase), formatBytes(done), speedStr)
	}
	pct := int(done * 100 / total)
	if pct > 100 {
		pct = 100
	}
	filled := pct * width / 100
	if filled > width {
		filled = width
	}
	bar := strings.Repeat("█", filled) + strings.Repeat("░", width-filled)
	return fmt.Sprintf("%s <b>%s</b>\n<code>[%s] %d%%</code>\n📦 %s / %s · ⚡ %s",
		icon, html.EscapeString(phase), bar, pct, formatBytes(done), formatBytes(total), speedStr)
}

func formatStats(platform media.Platform, s media.MediaStats) string {
	if !s.HasAny() {
		return ""
	}
	if platform == media.PlatformGitHub {
		var parts []string
		if s.Likes > 0 {
			parts = append(parts, "⭐ "+formatCount(s.Likes))
		}
		if s.Shares > 0 {
			parts = append(parts, "🍴 "+formatCount(s.Shares))
		}
		if s.Comments > 0 {
			parts = append(parts, "🐛 "+formatCount(s.Comments))
		}
		return strings.Join(parts, "   ")
	}
	var parts []string
	if s.Likes > 0 {
		parts = append(parts, "❤️ "+formatCount(s.Likes))
	}
	if s.Comments > 0 {
		parts = append(parts, "💬 "+formatCount(s.Comments))
	}
	if s.Shares > 0 {
		parts = append(parts, "🔁 "+formatCount(s.Shares))
	}
	if s.Views > 0 {
		parts = append(parts, "👁️ "+formatCount(s.Views))
	}
	return strings.Join(parts, "   ")
}

func formatCount(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fK", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

func formatBytes(b int64) string {
	const mb = 1024 * 1024
	const kb = 1024
	switch {
	case b >= mb:
		return fmt.Sprintf("%.1f MB", float64(b)/float64(mb))
	case b >= kb:
		return fmt.Sprintf("%.0f KB", float64(b)/float64(kb))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func escapeAndTrim(s string, maxBytes int) string {
	escaped := html.EscapeString(s)
	if len(escaped) <= maxBytes {
		return escaped
	}
	// Trim rune-safely on the raw string before escaping so we never slice an HTML entity.
	runes := []rune(s)
	limit := len(runes)
	for limit > 0 {
		candidate := html.EscapeString(string(runes[:limit])) + "…"
		if len(candidate) <= maxBytes {
			return candidate
		}
		step := (len(candidate) - maxBytes) / 2
		if step < 1 {
			step = 1
		}
		limit -= step
	}
	return "…"
}

package bot

import (
	"regexp"
	"strings"
)

var urlRe = regexp.MustCompile(`https?://[^\s<>()"]+`)

// ExtractURLs returns up to maxLinks unique HTTP(S) URLs found in text.
func ExtractURLs(text string, maxLinks int) []string {
	matches := urlRe.FindAllString(text, -1)
	seen := make(map[string]struct{}, len(matches))
	var out []string
	for _, m := range matches {
		u := strings.TrimRight(m, ".,!?;:)'\"")
		if _, ok := seen[u]; ok {
			continue
		}
		seen[u] = struct{}{}
		out = append(out, u)
		if maxLinks > 0 && len(out) >= maxLinks {
			break
		}
	}
	return out
}

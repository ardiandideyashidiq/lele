package extractors

import (
	"bytes"
	"encoding/json"
	"html"
	"strings"
	"unsafe"
)

// CleanCaption trims and unescapes HTML entities from a caption string.
func CleanCaption(s string) string {
	s = strings.TrimSpace(html.UnescapeString(s))
	return s
}

// MakeScriptStop returns a StreamUntil stop predicate that triggers once any
// marker appears followed by a closing </script> tag.
func MakeScriptStop(markers ...[]byte) func([]byte) bool {
	endTag := []byte("</script>")
	return func(acc []byte) bool {
		for _, m := range markers {
			idx := bytes.Index(acc, m)
			if idx >= 0 {
				if bytes.Index(acc[idx+len(m):], endTag) >= 0 {
					return true
				}
			}
		}
		return false
	}
}

// BalancedObject locates marker in page, finds the first '{' after it, and
// extracts the balanced JSON object as a map[string]any.
func BalancedObject(page, marker string) map[string]any {
	idx := strings.Index(page, marker)
	if idx < 0 {
		return nil
	}
	rest := page[idx+len(marker):]
	start := strings.IndexByte(rest, '{')
	if start < 0 {
		return nil
	}
	rest = rest[start:]

	depth := 0
	inStr := false
	escaped := false
	end := -1
	for i := 0; i < len(rest); i++ {
		ch := rest[i]
		if inStr {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inStr = false
			}
			continue
		}
		switch ch {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				end = i + 1
			}
		}
		if end > 0 {
			break
		}
	}
	if end <= 0 {
		return nil
	}
	var out map[string]any
	// Zero-copy string->[]byte conversion: json.Unmarshal only reads its input slice.
	raw := rest[:end]
	buf := unsafe.Slice(unsafe.StringData(raw), len(raw))
	if err := json.Unmarshal(buf, &out); err != nil {
		return nil
	}
	return out
}

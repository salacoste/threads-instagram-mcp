package pdf

import (
	"net/url"
	"strings"
	"unicode"

	"github.com/salacoste/threads-instagram-mcp/internal/analytics"
)

// SanitizePDFText cleans untrusted Meta strings for safe PDF rendering:
// strips <untrusted-content> wrapper tags, ASCII control chars, Unicode format/bidi
// override characters (e.g. U+202E), and non-BMP supplementary-plane runes (e.g. emoji)
// that are absent from embedded Latin+Cyrillic TTF subsets.
func SanitizePDFText(s string, maxRunes int) string {
	s = stripUntrustedTags(s)
	s = analytics.SanitizeMarkdownText(s, maxRunes*2)

	var b strings.Builder
	b.Grow(len(s))
	count := 0
	for _, r := range s {
		if r < 0x20 || r == 0x7F {
			continue
		}
		if unicode.Is(unicode.Cf, r) {
			continue
		}
		// Skip supplementary-plane glyphs (> U+FFFF) to avoid tofu boxes in BMP TTF fonts.
		if r > 0xFFFF {
			continue
		}
		if maxRunes > 0 && count >= maxRunes {
			b.WriteRune('…')
			break
		}
		b.WriteRune(r)
		count++
	}
	return strings.TrimSpace(b.String())
}

func stripUntrustedTags(s string) string {
	for {
		start := strings.Index(s, "<untrusted-content")
		if start < 0 {
			break
		}
		end := strings.Index(s[start:], ">")
		if end < 0 {
			s = s[:start]
			break
		}
		s = s[:start] + s[start+end+1:]
	}
	s = strings.ReplaceAll(s, "</untrusted-content>", "")
	return s
}

// ValidateHTTPSURL returns a cleaned https:// URL if valid and safe for PDF /URI links.
// Rejects javascript:, file:, launch:, data:, http:, and malformed URLs.
func ValidateHTTPSURL(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", false
	}
	if !strings.EqualFold(u.Scheme, "https") || u.Host == "" {
		return "", false
	}
	if u.User != nil {
		return "", false
	}
	return u.String(), true
}

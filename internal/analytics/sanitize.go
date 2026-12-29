package analytics

import (
	"strings"
	"unicode"
)

const (
	// DefaultCaptionMaxRunes is the default rune limit for sanitized captions in reports and tables.
	DefaultCaptionMaxRunes = 120

	untrustedOpenTag  = "<untrusted-content>"
	untrustedCloseTag = "</untrusted-content>"
)

// SanitizeMarkdownText neutralizes untrusted external text (bios, captions, post copy) so it
// cannot break Markdown tables, inject HTML/script tags, or smuggle <untrusted-content> tags.
// It normalizes invalid UTF-8, strips control/format characters, collapses whitespace/newlines,
// escapes angle brackets and pipes, and truncates safely to maxRunes runes.
func SanitizeMarkdownText(raw string, maxRunes int) string {
	valid := strings.ToValidUTF8(raw, "\uFFFD")

	var b strings.Builder
	b.Grow(len(valid))

	prevSpace := false
	for _, r := range valid {
		switch {
		case r == '\r' || r == '\n' || r == '\t':
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			// Strip ASCII control characters (0x00-0x1F, 0x7F) and invisible format chars
			// (such as bidi overrides and zero-width joiners used in prompt injection).
			continue
		case unicode.IsSpace(r):
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
		case r == '<':
			b.WriteString("&lt;")
			prevSpace = false
		case r == '>':
			b.WriteString("&gt;")
			prevSpace = false
		case r == '|':
			b.WriteString(`\|`)
			prevSpace = false
		case r == '`':
			b.WriteByte('\'')
			prevSpace = false
		default:
			b.WriteRune(r)
			prevSpace = false
		}
	}

	cleaned := strings.TrimSpace(b.String())
	if maxRunes <= 0 {
		return cleaned
	}
	return truncateRunes(cleaned, maxRunes)
}

// SanitizeTableCell prepares untrusted text for safe inclusion inside a Markdown table cell.
func SanitizeTableCell(raw string, maxRunes int) string {
	if maxRunes <= 0 {
		maxRunes = DefaultCaptionMaxRunes
	}
	return SanitizeMarkdownText(raw, maxRunes)
}

// WrapUntrustedCaption sanitizes raw caption text and wraps it in <untrusted-content>...</untrusted-content>.
// Because angle brackets inside raw are escaped first, embedded closing tags cannot break out.
func WrapUntrustedCaption(raw string, maxRunes int) string {
	cleaned := SanitizeMarkdownText(raw, maxRunes)
	return untrustedOpenTag + cleaned + untrustedCloseTag
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes == 1 {
		return "…"
	}
	out := strings.TrimRight(string(runes[:maxRunes-1]), ` \`)
	return out + "…"
}

package mcpserver

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

// FormatMode controls the output serialization format for high-volume list tools
// (STORY-29-01 / FR-237).
type FormatMode string

const (
	// FormatJSON is the default verbose JSON output format.
	FormatJSON FormatMode = "json"
	// FormatCompact emits a dense, single-line TSV-like representation that preserves
	// untrusted-content escaping while minimizing token usage.
	FormatCompact FormatMode = "compact"
)

// ParseFormatArg validates and normalizes a list-tool format argument.
// Empty input defaults to "json". Unknown values return errs.InvalidArgument("format", ...).
func ParseFormatArg(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(FormatJSON):
		return string(FormatJSON), nil
	case string(FormatCompact):
		return string(FormatCompact), nil
	default:
		return "", errs.InvalidArgument("format", fmt.Sprintf("unsupported format %q: use json or compact", raw))
	}
}

// CompactPostItem holds the essential fields for a compact Threads post row.
type CompactPostItem struct {
	ID        string
	Timestamp string
	MediaType string
	Username  string
	Text      string
	Permalink string
}

// CompactReplyItem holds the essential fields for a compact Threads reply row.
type CompactReplyItem struct {
	ID          string
	Timestamp   string
	RepliedToID string
	HideStatus  string
	Username    string
	Text        string
}

// CompactIGMediaItem holds the essential fields for a compact Instagram media row.
type CompactIGMediaItem struct {
	ID        string
	Timestamp string
	MediaType string
	Caption   string
	Permalink string
}

// CompactIGCommentItem holds the essential fields for a compact Instagram comment row.
type CompactIGCommentItem struct {
	ID        string
	Timestamp string
	LikeCount int
	Hidden    bool
	Username  string
	Text      string
}

// CompactDraftItem holds the essential fields for a compact draft row.
type CompactDraftItem struct {
	ID               string
	Platform         string
	Status           string
	Account          string
	Title            string
	TargetScheduleAt string
	UpdatedAt        string
}

// collapseSingleLine normalizes UTF-8 and collapses newlines, tabs, and repeated
// whitespace into single spaces so values cannot break out of single-line TSV rows.
func collapseSingleLine(s string) string {
	if s == "" {
		return ""
	}
	valid := strings.ToValidUTF8(s, "\uFFFD")
	var b strings.Builder
	b.Grow(len(valid))
	inSpace := false
	for _, r := range valid {
		if unicode.IsSpace(r) || r == '\r' || r == '\n' || r == '\t' || r == '\u2028' || r == '\u2029' {
			if !inSpace && b.Len() > 0 {
				b.WriteByte(' ')
				inSpace = true
			}
			continue
		}
		b.WriteRune(r)
		inSpace = false
	}
	return strings.TrimRight(b.String(), " ")
}

// compactUntrusted collapses s to a single line and wraps it via wrapUntrustedText so
// embedded <untrusted-content> / </untrusted-content> tags are always escaped (NFR-29-3).
func compactUntrusted(s string) string {
	collapsed := collapseSingleLine(s)
	if collapsed == "" {
		return ""
	}
	return wrapUntrustedText(collapsed)
}

// compactAuthorText combines an optional untrusted username and untrusted text into a
// single untrusted-wrapped cell.
func compactAuthorText(username, text string) string {
	u := collapseSingleLine(username)
	t := collapseSingleLine(text)
	switch {
	case u != "" && t != "":
		return wrapUntrustedText("@" + u + ": " + t)
	case u != "":
		return wrapUntrustedText("@" + u)
	case t != "":
		return wrapUntrustedText(t)
	default:
		return ""
	}
}

// compactTimestamp shortens standard RFC3339 timestamps (YYYY-MM-DDTHH:MM:SSZ -> YYYY-MM-DDTHH:MMZ).
func compactTimestamp(ts string) string {
	s := collapseSingleLine(ts)
	if len(s) == 20 && s[4] == '-' && s[7] == '-' && s[10] == 'T' && s[13] == ':' && s[16] == ':' && s[19] == 'Z' {
		return s[:16] + "Z"
	}
	return s
}

func compactMediaType(mt string) string {
	switch strings.ToUpper(collapseSingleLine(mt)) {
	case "TEXT_POST":
		return "TEXT"
	case "CAROUSEL_ALBUM":
		return "CAROUSEL"
	default:
		return collapseSingleLine(mt)
	}
}

func appendNextCursor(b *strings.Builder, nextCursor string) {
	if c := collapseSingleLine(nextCursor); c != "" {
		b.WriteString("\nnext_cursor=")
		b.WriteString(c)
	}
}

// FormatCompactThreadsPosts formats Threads posts as a dense single-line TSV list.
func FormatCompactThreadsPosts(items []CompactPostItem, nextCursor string) string {
	var b strings.Builder
	b.WriteString("id\tat\ttype\ttext")
	for _, it := range items {
		b.WriteByte('\n')
		b.WriteString(collapseSingleLine(it.ID))
		b.WriteByte('\t')
		b.WriteString(compactTimestamp(it.Timestamp))
		b.WriteByte('\t')
		b.WriteString(compactMediaType(it.MediaType))
		b.WriteByte('\t')
		b.WriteString(compactAuthorText(it.Username, it.Text))
	}
	appendNextCursor(&b, nextCursor)
	return b.String()
}

// FormatCompactThreadsReplies formats Threads replies as a dense single-line TSV list.
func FormatCompactThreadsReplies(items []CompactReplyItem, nextCursor string) string {
	var b strings.Builder
	b.WriteString("id\tat\treplied_to\ttext")
	for _, it := range items {
		b.WriteByte('\n')
		b.WriteString(collapseSingleLine(it.ID))
		b.WriteByte('\t')
		b.WriteString(compactTimestamp(it.Timestamp))
		b.WriteByte('\t')
		b.WriteString(collapseSingleLine(it.RepliedToID))
		b.WriteByte('\t')
		b.WriteString(compactAuthorText(it.Username, it.Text))
	}
	appendNextCursor(&b, nextCursor)
	return b.String()
}

// FormatCompactInbox formats unified inbox items as a dense single-line TSV list.
func FormatCompactInbox(items []inboxItemView, nextCursor string) string {
	var b strings.Builder
	b.WriteString("id\tat\tplatform\tkind\tstate\ttext")
	for _, it := range items {
		state := "open"
		if it.Handled != nil && *it.Handled {
			state = "handled"
		} else if it.Unanswered != nil && *it.Unanswered {
			state = "unanswered"
		}
		b.WriteByte('\n')
		b.WriteString(collapseSingleLine(it.ID))
		b.WriteByte('\t')
		b.WriteString(compactTimestamp(it.At))
		b.WriteByte('\t')
		b.WriteString(collapseSingleLine(it.Platform))
		b.WriteByte('\t')
		b.WriteString(collapseSingleLine(it.Kind))
		b.WriteByte('\t')
		b.WriteString(state)
		b.WriteByte('\t')
		b.WriteString(compactAuthorText(it.Untrusted.Username, it.Untrusted.Text))
	}
	appendNextCursor(&b, nextCursor)
	return b.String()
}

// FormatCompactIGMedia formats Instagram media items as a dense single-line TSV list.
func FormatCompactIGMedia(items []CompactIGMediaItem, nextCursor string) string {
	var b strings.Builder
	b.WriteString("id\tat\ttype\tcaption")
	for _, it := range items {
		b.WriteByte('\n')
		b.WriteString(collapseSingleLine(it.ID))
		b.WriteByte('\t')
		b.WriteString(compactTimestamp(it.Timestamp))
		b.WriteByte('\t')
		b.WriteString(compactMediaType(it.MediaType))
		b.WriteByte('\t')
		b.WriteString(compactUntrusted(it.Caption))
	}
	appendNextCursor(&b, nextCursor)
	return b.String()
}

// FormatCompactIGComments formats Instagram comments as a dense single-line TSV list.
func FormatCompactIGComments(items []CompactIGCommentItem, nextCursor string) string {
	var b strings.Builder
	b.WriteString("id\tat\tlikes\thidden\ttext")
	for _, it := range items {
		b.WriteByte('\n')
		b.WriteString(collapseSingleLine(it.ID))
		b.WriteByte('\t')
		b.WriteString(compactTimestamp(it.Timestamp))
		b.WriteByte('\t')
		b.WriteString(strconv.Itoa(it.LikeCount))
		b.WriteByte('\t')
		if it.Hidden {
			b.WriteString("1")
		} else {
			b.WriteString("0")
		}
		b.WriteByte('\t')
		b.WriteString(compactAuthorText(it.Username, it.Text))
	}
	appendNextCursor(&b, nextCursor)
	return b.String()
}

// FormatCompactDrafts formats local drafts as a dense single-line TSV list.
func FormatCompactDrafts(items []CompactDraftItem, nextCursor string) string {
	var b strings.Builder
	b.WriteString("id\tplatform\tstatus\taccount\tupdated\ttitle")
	for _, it := range items {
		b.WriteByte('\n')
		b.WriteString(collapseSingleLine(it.ID))
		b.WriteByte('\t')
		b.WriteString(collapseSingleLine(it.Platform))
		b.WriteByte('\t')
		b.WriteString(collapseSingleLine(it.Status))
		b.WriteByte('\t')
		b.WriteString(collapseSingleLine(it.Account))
		b.WriteByte('\t')
		b.WriteString(compactTimestamp(it.UpdatedAt))
		b.WriteByte('\t')
		b.WriteString(compactUntrusted(it.Title))
	}
	appendNextCursor(&b, nextCursor)
	return b.String()
}

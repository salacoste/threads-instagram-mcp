package tools

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

const (
	// DefaultIGBusinessDiscoveryMediaLimit is the default media count returned by ig_business_discovery.
	DefaultIGBusinessDiscoveryMediaLimit = 10
	// MaxIGBusinessDiscoveryMediaLimit is the maximum media count for ig_business_discovery.
	MaxIGBusinessDiscoveryMediaLimit = 50
	// DefaultIGDiscoveryLimit is the default page size for ig_get_hashtag_media and ig_list_mentions.
	DefaultIGDiscoveryLimit = 25
	// MaxIGDiscoveryLimit is the maximum page size for ig_get_hashtag_media and ig_list_mentions.
	MaxIGDiscoveryLimit = 50
	// MaxIGHashtagRunes caps hashtag length to prevent oversized queries.
	MaxIGHashtagRunes = 100
)

var igDiscoveryUsernameRe = regexp.MustCompile(`^[A-Za-z0-9._]{1,30}$`)

func decodeIGCursor(raw string, acct domain.AccountID) (string, error) {
	cur := strings.TrimSpace(raw)
	if cur == "" {
		return "", nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(cur)
	if err != nil {
		return "", errs.InvalidArgument("cursor", "malformed cursor")
	}
	var payload igCursorPayload
	if err := json.Unmarshal(decoded, &payload); err != nil {
		return "", errs.InvalidArgument("cursor", "malformed cursor")
	}
	if strings.TrimSpace(payload.AccountID) == "" || strings.TrimSpace(payload.After) == "" {
		return "", errs.InvalidArgument("cursor", "malformed cursor")
	}
	if acct != "" && payload.AccountID != string(acct) {
		return "", errs.InvalidArgument("cursor", "cursor belongs to a different account")
	}
	return payload.After, nil
}

func validateIGDiscoveryID(field, raw string) (string, error) {
	id := strings.TrimSpace(raw)
	if id == "" {
		return "", errs.InvalidArgument(field, fmt.Sprintf("%s is required", field))
	}
	if strings.ContainsAny(id, " \t\r\n{}(),/?#&") {
		return "", errs.InvalidArgument(field, fmt.Sprintf("%s contains invalid characters", field))
	}
	return id, nil
}

// isZeroWidthOrSpoofRune reports whether r is a zero-width, soft-hyphen, BOM, or Unicode
// format/invisible spoof character (STORY-22-02 / FR-207).
func isZeroWidthOrSpoofRune(r rune) bool {
	switch {
	case r >= 0x200B && r <= 0x200F: // ZWSP, ZWNJ, ZWJ, LRM, RLM
		return true
	case r == 0xFEFF || r == 0x2060 || r == 0x00AD: // BOM, WJ, soft hyphen
		return true
	case unicode.Is(unicode.Cf, r): // other Unicode format/bidi control chars
		return true
	default:
		return false
	}
}

// NormalizeIGHashtag strips a leading '#', rejects whitespace, control chars, zero-width
// spoof chars, invalid UTF-8, embedded '#', and empty strings, then applies Unicode NFC
// normalization and lowercasing (supporting non-ASCII tags like #Москва, #東京, #kıbrıs).
func NormalizeIGHashtag(raw string) (string, error) {
	if !utf8.ValidString(raw) {
		return "", errs.InvalidArgument("q", "hashtag must be valid UTF-8")
	}
	s := strings.TrimPrefix(raw, "#")
	if s == "" {
		return "", errs.InvalidArgument("q", "hashtag query is required")
	}
	for _, r := range s {
		if unicode.IsSpace(r) {
			return "", errs.InvalidArgument("q", "hashtag must not contain whitespace")
		}
		if unicode.IsControl(r) {
			return "", errs.InvalidArgument("q", "hashtag must not contain control characters")
		}
		if isZeroWidthOrSpoofRune(r) {
			return "", errs.InvalidArgument("q", "hashtag must not contain zero-width or invisible characters")
		}
		if r == '#' {
			return "", errs.InvalidArgument("q", "hashtag must not contain embedded '#' characters")
		}
	}
	normalized := norm.NFC.String(strings.ToLower(norm.NFC.String(s)))
	if normalized == "" {
		return "", errs.InvalidArgument("q", "hashtag query is required")
	}
	if utf8.RuneCountInString(normalized) > MaxIGHashtagRunes {
		return "", errs.InvalidArgument("q", fmt.Sprintf("hashtag exceeds maximum length of %d characters", MaxIGHashtagRunes))
	}
	return normalized, nil
}

// IGBusinessDiscoveryArgs holds validated arguments for ig_business_discovery (FR-206).
type IGBusinessDiscoveryArgs struct {
	Account    string
	Username   string
	MediaLimit int
	Cursor     string
}

// ParseIGBusinessDiscoveryArgs validates raw JSON arguments for ig_business_discovery.
func ParseIGBusinessDiscoveryArgs(raw json.RawMessage, acct domain.AccountID) (IGBusinessDiscoveryArgs, error) {
	var in struct {
		Account    string `json:"account"`
		Username   string `json:"username"`
		MediaLimit *int   `json:"media_limit"`
		Cursor     string `json:"cursor"`
	}
	if len(bytes.TrimSpace(raw)) > 0 && string(bytes.TrimSpace(raw)) != "null" {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			return IGBusinessDiscoveryArgs{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_business_discovery arguments: %v", err))
		}
	}

	u := strings.TrimPrefix(strings.TrimSpace(in.Username), "@")
	if u == "" {
		return IGBusinessDiscoveryArgs{}, errs.InvalidArgument("username", "username is required")
	}
	if !igDiscoveryUsernameRe.MatchString(u) {
		return IGBusinessDiscoveryArgs{}, errs.InvalidArgument("username", "username must be 1-30 characters matching [A-Za-z0-9._]")
	}

	mediaLimit := DefaultIGBusinessDiscoveryMediaLimit
	if in.MediaLimit != nil {
		if *in.MediaLimit < 0 || *in.MediaLimit > MaxIGBusinessDiscoveryMediaLimit {
			return IGBusinessDiscoveryArgs{}, errs.InvalidArgument("media_limit", fmt.Sprintf("media_limit must be between 0 and %d", MaxIGBusinessDiscoveryMediaLimit))
		}
		mediaLimit = *in.MediaLimit
	}

	after, err := decodeIGCursor(in.Cursor, acct)
	if err != nil {
		return IGBusinessDiscoveryArgs{}, err
	}

	return IGBusinessDiscoveryArgs{
		Account:    strings.TrimSpace(in.Account),
		Username:   u,
		MediaLimit: mediaLimit,
		Cursor:     after,
	}, nil
}

// IGGetMediaArgs holds validated arguments for ig_get_media (FR-209).
type IGGetMediaArgs struct {
	Account string
	MediaID string
}

// ParseIGGetMediaArgs validates raw JSON arguments for ig_get_media.
func ParseIGGetMediaArgs(raw json.RawMessage) (IGGetMediaArgs, error) {
	var in struct {
		Account string `json:"account"`
		MediaID string `json:"media_id"`
	}
	if len(bytes.TrimSpace(raw)) > 0 && string(bytes.TrimSpace(raw)) != "null" {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			return IGGetMediaArgs{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_get_media arguments: %v", err))
		}
	}
	mid, err := validateIGDiscoveryID("media_id", in.MediaID)
	if err != nil {
		return IGGetMediaArgs{}, err
	}
	return IGGetMediaArgs{
		Account: strings.TrimSpace(in.Account),
		MediaID: mid,
	}, nil
}

// IGSearchHashtagArgs holds validated arguments for ig_search_hashtag (FR-207).
type IGSearchHashtagArgs struct {
	Account       string
	RawQuery      string
	NormalizedTag string
}

// ParseIGSearchHashtagArgs validates raw JSON arguments for ig_search_hashtag.
func ParseIGSearchHashtagArgs(raw json.RawMessage) (IGSearchHashtagArgs, error) {
	var in struct {
		Account string `json:"account"`
		Q       string `json:"q"`
	}
	if len(bytes.TrimSpace(raw)) > 0 && string(bytes.TrimSpace(raw)) != "null" {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			return IGSearchHashtagArgs{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_search_hashtag arguments: %v", err))
		}
	}
	normalized, err := NormalizeIGHashtag(in.Q)
	if err != nil {
		return IGSearchHashtagArgs{}, err
	}
	return IGSearchHashtagArgs{
		Account:       strings.TrimSpace(in.Account),
		RawQuery:      in.Q,
		NormalizedTag: normalized,
	}, nil
}

// IGGetHashtagMediaArgs holds validated arguments for ig_get_hashtag_media (FR-207).
type IGGetHashtagMediaArgs struct {
	Account   string
	HashtagID string
	Kind      string // "top" or "recent"
	Limit     int
	Cursor    string
}

// ParseIGGetHashtagMediaArgs validates raw JSON arguments for ig_get_hashtag_media.
// Accepts "kind" ("top" | "recent", default "top") and also supports "edge" as an alias.
func ParseIGGetHashtagMediaArgs(raw json.RawMessage, acct domain.AccountID) (IGGetHashtagMediaArgs, error) {
	var in struct {
		Account   string `json:"account"`
		HashtagID string `json:"hashtag_id"`
		Kind      string `json:"kind"`
		Edge      string `json:"edge"`
		Limit     *int   `json:"limit"`
		Cursor    string `json:"cursor"`
	}
	if len(bytes.TrimSpace(raw)) > 0 && string(bytes.TrimSpace(raw)) != "null" {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			return IGGetHashtagMediaArgs{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_get_hashtag_media arguments: %v", err))
		}
	}

	hid, err := validateIGDiscoveryID("hashtag_id", in.HashtagID)
	if err != nil {
		return IGGetHashtagMediaArgs{}, err
	}

	kind := strings.ToLower(strings.TrimSpace(in.Kind))
	edge := strings.ToLower(strings.TrimSpace(in.Edge))
	if kind != "" && edge != "" && kind != edge {
		return IGGetHashtagMediaArgs{}, errs.InvalidArgument("kind", "kind and edge must not conflict")
	}
	if kind == "" {
		kind = edge
	}
	if kind == "" {
		kind = "top"
	}
	if kind != "top" && kind != "recent" {
		return IGGetHashtagMediaArgs{}, errs.InvalidArgument("kind", "kind must be \"top\" or \"recent\"")
	}

	limit := DefaultIGDiscoveryLimit
	if in.Limit != nil {
		if *in.Limit < 1 || *in.Limit > MaxIGDiscoveryLimit {
			return IGGetHashtagMediaArgs{}, errs.InvalidArgument("limit", fmt.Sprintf("limit must be between 1 and %d", MaxIGDiscoveryLimit))
		}
		limit = *in.Limit
	}

	after, err := decodeIGCursor(in.Cursor, acct)
	if err != nil {
		return IGGetHashtagMediaArgs{}, err
	}

	return IGGetHashtagMediaArgs{
		Account:   strings.TrimSpace(in.Account),
		HashtagID: hid,
		Kind:      kind,
		Limit:     limit,
		Cursor:    after,
	}, nil
}

// IGListMentionsArgs holds validated arguments for ig_list_mentions (FR-208).
type IGListMentionsArgs struct {
	Account   string
	Mode      string // "tags" | "mentioned_media" | "mentioned_comment"
	MediaID   string
	CommentID string
	MediaType string
	Since     *time.Time
	Until     *time.Time
	Limit     int
	Cursor    string
}

// ParseIGListMentionsArgs validates raw JSON arguments for ig_list_mentions.
func ParseIGListMentionsArgs(raw json.RawMessage, acct domain.AccountID) (IGListMentionsArgs, error) {
	var in struct {
		Account   string `json:"account"`
		Mode      string `json:"mode"`
		MediaID   string `json:"media_id"`
		CommentID string `json:"comment_id"`
		MediaType string `json:"media_type"`
		Since     string `json:"since"`
		Until     string `json:"until"`
		Limit     *int   `json:"limit"`
		Cursor    string `json:"cursor"`
	}
	if len(bytes.TrimSpace(raw)) > 0 && string(bytes.TrimSpace(raw)) != "null" {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			return IGListMentionsArgs{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_list_mentions arguments: %v", err))
		}
	}

	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	if mode == "" {
		mode = "tags"
	}

	out := IGListMentionsArgs{
		Account: strings.TrimSpace(in.Account),
		Mode:    mode,
		Limit:   DefaultIGDiscoveryLimit,
	}

	switch mode {
	case "tags":
		if strings.TrimSpace(in.MediaID) != "" {
			return IGListMentionsArgs{}, errs.InvalidArgument("media_id", "media_id is only valid when mode is \"mentioned_media\"")
		}
		if strings.TrimSpace(in.CommentID) != "" {
			return IGListMentionsArgs{}, errs.InvalidArgument("comment_id", "comment_id is only valid when mode is \"mentioned_comment\"")
		}
		if mt := strings.ToUpper(strings.TrimSpace(in.MediaType)); mt != "" {
			switch mt {
			case "IMAGE", "VIDEO", "CAROUSEL_ALBUM":
				out.MediaType = mt
			default:
				return IGListMentionsArgs{}, errs.InvalidArgument("media_type", "media_type must be IMAGE, VIDEO, or CAROUSEL_ALBUM")
			}
		}
		if s := strings.TrimSpace(in.Since); s != "" {
			t, err := time.Parse(time.RFC3339, s)
			if err != nil {
				return IGListMentionsArgs{}, errs.InvalidArgument("since", "since must be a valid RFC 3339 timestamp")
			}
			tu := t.UTC()
			out.Since = &tu
		}
		if u := strings.TrimSpace(in.Until); u != "" {
			t, err := time.Parse(time.RFC3339, u)
			if err != nil {
				return IGListMentionsArgs{}, errs.InvalidArgument("until", "until must be a valid RFC 3339 timestamp")
			}
			tu := t.UTC()
			out.Until = &tu
		}
		if out.Since != nil && out.Until != nil && out.Since.After(*out.Until) {
			return IGListMentionsArgs{}, errs.InvalidArgument("since", "since must not be after until")
		}
		if in.Limit != nil {
			if *in.Limit < 1 || *in.Limit > MaxIGDiscoveryLimit {
				return IGListMentionsArgs{}, errs.InvalidArgument("limit", fmt.Sprintf("limit must be between 1 and %d", MaxIGDiscoveryLimit))
			}
			out.Limit = *in.Limit
		}
		after, err := decodeIGCursor(in.Cursor, acct)
		if err != nil {
			return IGListMentionsArgs{}, err
		}
		out.Cursor = after

	case "mentioned_media":
		mid, err := validateIGDiscoveryID("media_id", in.MediaID)
		if err != nil {
			return IGListMentionsArgs{}, err
		}
		if strings.TrimSpace(in.CommentID) != "" {
			return IGListMentionsArgs{}, errs.InvalidArgument("comment_id", "comment_id is not valid when mode is \"mentioned_media\"")
		}
		out.MediaID = mid

	case "mentioned_comment":
		cid, err := validateIGDiscoveryID("comment_id", in.CommentID)
		if err != nil {
			return IGListMentionsArgs{}, err
		}
		if strings.TrimSpace(in.MediaID) != "" {
			return IGListMentionsArgs{}, errs.InvalidArgument("media_id", "media_id is not valid when mode is \"mentioned_comment\"")
		}
		out.CommentID = cid

	default:
		return IGListMentionsArgs{}, errs.InvalidArgument("mode", "mode must be \"tags\", \"mentioned_media\", or \"mentioned_comment\"")
	}

	return out, nil
}

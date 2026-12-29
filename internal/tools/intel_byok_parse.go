package tools

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

const (
	intelBYOKDefaultLimit = 10
	intelBYOKMaxLimit     = 25
	intelBYOKMaxQueryRune = 200
	intelBYOKMaxCursorLen = 512
)

// IntelBYOKEnrichArgs holds validated arguments for intel_byok_enrich.
type IntelBYOKEnrichArgs struct {
	Operation               string
	Platform                string
	Handle                  string
	Query                   string
	Limit                   int
	Cursor                  string
	SaveSnapshotWatchlistID string
}

type rawIntelBYOKEnrichArgs struct {
	Operation               string `json:"operation"`
	Platform                string `json:"platform"`
	Handle                  string `json:"handle"`
	Query                   string `json:"query"`
	Limit                   *int   `json:"limit"`
	Cursor                  string `json:"cursor"`
	SaveSnapshotWatchlistID string `json:"save_snapshot_watchlist_id"`
}

// ParseIntelBYOKEnrichArgs parses and validates arguments for intel_byok_enrich.
func ParseIntelBYOKEnrichArgs(raw json.RawMessage) (IntelBYOKEnrichArgs, error) {
	var in rawIntelBYOKEnrichArgs
	if err := decodeIntelStrict(raw, &in); err != nil {
		return IntelBYOKEnrichArgs{}, err
	}

	op := strings.ToLower(strings.TrimSpace(in.Operation))
	switch op {
	case "profile_lookup", "recent_posts", "topic_search":
	default:
		return IntelBYOKEnrichArgs{}, errs.InvalidArgument("operation", "operation must be one of: profile_lookup, recent_posts, topic_search")
	}

	plat, err := validateIntelPlatform(in.Platform, true)
	if err != nil {
		return IntelBYOKEnrichArgs{}, err
	}

	limit := intelBYOKDefaultLimit
	if in.Limit != nil {
		if *in.Limit < 1 || *in.Limit > intelBYOKMaxLimit {
			return IntelBYOKEnrichArgs{}, errs.InvalidArgument("limit", fmt.Sprintf("limit must be between 1 and %d", intelBYOKMaxLimit))
		}
		limit = *in.Limit
	}

	cursor := strings.TrimSpace(in.Cursor)
	if len(cursor) > intelBYOKMaxCursorLen {
		return IntelBYOKEnrichArgs{}, errs.InvalidArgument("cursor", fmt.Sprintf("cursor exceeds maximum length of %d bytes", intelBYOKMaxCursorLen))
	}

	out := IntelBYOKEnrichArgs{
		Operation:               op,
		Platform:                plat,
		Limit:                   limit,
		Cursor:                  cursor,
		SaveSnapshotWatchlistID: strings.TrimSpace(in.SaveSnapshotWatchlistID),
	}

	switch op {
	case "profile_lookup", "recent_posts":
		h := strings.TrimSpace(in.Handle)
		if h == "" {
			return IntelBYOKEnrichArgs{}, errs.InvalidArgument("handle", "handle is required for "+op)
		}
		normHandle, herr := normalizeIntelBYOKHandle(h)
		if herr != nil {
			return IntelBYOKEnrichArgs{}, herr
		}
		out.Handle = normHandle
	case "topic_search":
		if !utf8.ValidString(in.Query) {
			return IntelBYOKEnrichArgs{}, errs.InvalidArgument("query", "query must be valid UTF-8")
		}
		q := strings.Join(strings.Fields(strings.TrimSpace(in.Query)), " ")
		if q == "" {
			return IntelBYOKEnrichArgs{}, errs.InvalidArgument("query", "query is required for topic_search")
		}
		if utf8.RuneCountInString(q) > intelBYOKMaxQueryRune {
			return IntelBYOKEnrichArgs{}, errs.InvalidArgument("query", fmt.Sprintf("query exceeds maximum length of %d characters", intelBYOKMaxQueryRune))
		}
		out.Query = q
	}

	return out, nil
}

func normalizeIntelBYOKHandle(raw string) (string, error) {
	u := strings.TrimSpace(raw)
	u = strings.TrimPrefix(u, "@")
	u = strings.ToLower(strings.TrimSpace(u))
	if !intelUsernamePattern.MatchString(u) {
		return "", errs.InvalidArgument("handle", "handle must match ^[a-z0-9._]{1,30}$ (optional leading '@')")
	}
	return u, nil
}

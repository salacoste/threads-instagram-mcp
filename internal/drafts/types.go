// Package drafts provides local-first draft storage and pre-publish content linting
// for Threads and Instagram posts (EPIC-26: STORY-26-01, STORY-26-02, STORY-26-03).
package drafts

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

// ResourceURI is the static MCP resource URI for principal-owned drafts.
const ResourceURI = "threads-instagram-mcp://drafts"

// Platform identifies the target social platform of a draft.
type Platform string

const (
	PlatformThreads   Platform = "threads"
	PlatformInstagram Platform = "instagram"
)

// ValidPlatform reports whether p is a supported draft platform.
func ValidPlatform(p Platform) bool {
	return p == PlatformThreads || p == PlatformInstagram
}

// Status identifies the lifecycle state of a draft.
type Status string

const (
	StatusIdea     Status = "idea"
	StatusReady    Status = "ready"
	StatusPromoted Status = "promoted"
)

// ValidStatus reports whether s is any known draft status.
func ValidStatus(s Status) bool {
	return s == StatusIdea || s == StatusReady || s == StatusPromoted
}

// ValidSaveStatus reports whether s is allowed to be set directly via draft_save.
func ValidSaveStatus(s Status) bool {
	return s == StatusIdea || s == StatusReady
}

const (
	// DefaultLimit is the default page size for List.
	DefaultLimit = 20
	// MaxLimit is the maximum page size for List.
	MaxLimit = 100
	// MaxTitleLen is the maximum rune length for a draft title.
	MaxTitleLen = 120
	// MaxTags is the maximum number of tags allowed on a draft.
	MaxTags = 10
	// MaxNotesLen is the maximum rune length for draft notes.
	MaxNotesLen = 2000
	// DefaultRecentTextsLimit is the default number of recent texts used for similarity checks.
	DefaultRecentTextsLimit = 50
	// SimilarityWarningThreshold is the bigram Jaccard similarity threshold that triggers a warning.
	SimilarityWarningThreshold = 0.45

	sortableTimeLayout = "2006-01-02T15:04:05.000000000Z"
)

// Draft represents one principal-owned local draft or idea.
type Draft struct {
	ID               string          `json:"id"`
	PrincipalID      string          `json:"principal_id,omitempty"`
	Platform         Platform        `json:"platform"`
	Account          string          `json:"account,omitempty"`
	Status           Status          `json:"status"`
	Title            string          `json:"title,omitempty"`
	Payload          json.RawMessage `json:"payload"`
	Tags             []string        `json:"tags"`
	Notes            string          `json:"notes,omitempty"`
	TargetScheduleAt string          `json:"target_schedule_at,omitempty"`
	PromotedOpID     string          `json:"promoted_op_id,omitempty"`
	CreatedAt        time.Time       `json:"created_at"`
	UpdatedAt        time.Time       `json:"updated_at"`
}

// ListQuery filters and paginates drafts for a single principal.
type ListQuery struct {
	PrincipalID string
	Platform    Platform
	Status      Status
	Account     string
	Tag         string
	Limit       int
	Cursor      string
}

// ListPage is one newest-first page of drafts.
type ListPage struct {
	Drafts     []Draft `json:"drafts"`
	NextCursor string  `json:"next_cursor,omitempty"`
}

// DeleteResult reports the outcome of an idempotent draft deletion.
type DeleteResult struct {
	DraftID string `json:"id"`
	Deleted bool   `json:"deleted"`
}

// RecentText is a text snippet from a local draft or operation used for similarity checks.
type RecentText struct {
	ID     string `json:"id"`
	Source string `json:"source"`
	Text   string `json:"text"`
}

var (
	forbiddenSecretKeys = map[string]bool{
		"access_token":  true,
		"client_secret": true,
		"authorization": true,
		"refresh_token": true,
	}
	metaTokenPrefixPattern = regexp.MustCompile(`\b(?:EAAG|THAA|IGAA)[A-Za-z0-9_-]{4,}`)
)

// ValidatePayloadNoSecrets verifies that raw is a JSON object and contains no
// secret/token-shaped keys (access_token, client_secret, authorization, refresh_token)
// or credential-shaped string values (bearer ..., EAAG..., THAA..., IGAA...).
func ValidatePayloadNoSecrets(raw json.RawMessage) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return errs.InvalidArgument("payload", "payload must be a JSON object")
	}
	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return errs.InvalidArgument("payload", "payload must be a valid JSON object")
	}
	return scanForSecrets(obj, "payload")
}

func scanForSecrets(v any, path string) error {
	switch val := v.(type) {
	case map[string]any:
		for k, child := range val {
			normKey := strings.ToLower(strings.TrimSpace(k))
			if forbiddenSecretKeys[normKey] {
				return errs.InvalidArgument("payload", fmt.Sprintf("payload must not contain secret field %q", k))
			}
			if err := scanForSecrets(child, path+"."+k); err != nil {
				return err
			}
		}
	case []any:
		for i, child := range val {
			if err := scanForSecrets(child, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
	case string:
		lower := strings.ToLower(val)
		if strings.Contains(lower, "bearer ") {
			return errs.InvalidArgument("payload", "payload must not contain bearer credentials")
		}
		if metaTokenPrefixPattern.MatchString(val) {
			return errs.InvalidArgument("payload", "payload must not contain Meta OAuth tokens")
		}
	}
	return nil
}

// ValidateMetadata validates draft title, tags, notes, and optional target_schedule_at.
func ValidateMetadata(title string, tags []string, notes string, targetScheduleAt string) error {
	if utf8.RuneCountInString(title) > MaxTitleLen {
		return errs.InvalidArgument("title", fmt.Sprintf("title must be at most %d characters", MaxTitleLen))
	}
	if len(tags) > MaxTags {
		return errs.InvalidArgument("tags", fmt.Sprintf("at most %d tags are allowed", MaxTags))
	}
	if utf8.RuneCountInString(notes) > MaxNotesLen {
		return errs.InvalidArgument("notes", fmt.Sprintf("notes must be at most %d characters", MaxNotesLen))
	}
	if s := strings.TrimSpace(targetScheduleAt); s != "" {
		if _, err := parseRFC3339(s); err != nil {
			return errs.InvalidArgument("target_schedule_at", "target_schedule_at must be a valid RFC 3339 timestamp")
		}
	}
	return nil
}

func normalizeTags(tags []string) []string {
	if len(tags) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(tags))
	seen := make(map[string]bool, len(tags))
	for _, t := range tags {
		trimmed := strings.TrimSpace(t)
		if trimmed == "" || seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		out = append(out, trimmed)
	}
	return out
}

func parseRFC3339(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), nil
	}
	return time.Time{}, fmt.Errorf("drafts: invalid RFC 3339 timestamp %q", s)
}

func parseStoredTime(s string) (time.Time, error) {
	if t, err := time.Parse(sortableTimeLayout, s); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), nil
	}
	return time.Time{}, fmt.Errorf("drafts: parse stored timestamp %q", s)
}

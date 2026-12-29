package drafts

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/salacoste/threads-instagram-mcp/internal/media"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

// MediaGetter resolves principal-owned staged media for pre-publish expiry checks.
// *media.Stager satisfies this interface.
type MediaGetter interface {
	Get(ctx context.Context, principalID, id string) (media.StagedMedia, error)
}

// LintInput configures a pre-publish content lint run.
type LintInput struct {
	Platform    Platform
	PrincipalID string
	DraftID     string
	Payload     json.RawMessage
	RecentTexts []RecentText
	Store       *Store
	Media       MediaGetter
	Now         time.Time
}

// LintIssue describes one warning or error produced by Lint.
type LintIssue struct {
	Code     string         `json:"code"`
	Severity string         `json:"severity"`
	Field    string         `json:"field,omitempty"`
	Message  string         `json:"message"`
	Details  map[string]any `json:"details,omitempty"`
}

// LintStats summarizes measured metrics for the linted draft payload.
type LintStats struct {
	CharCount     int     `json:"char_count"`
	ByteCount     int     `json:"byte_count"`
	CharLimit     int     `json:"char_limit"`
	HashtagCount  int     `json:"hashtag_count,omitempty"`
	MaxSimilarity float64 `json:"max_similarity,omitempty"`
	SimilarID     string  `json:"similar_id,omitempty"`
}

// LintReport is the structured result returned by Lint.
type LintReport struct {
	OK       bool        `json:"ok"`
	Warnings []LintIssue `json:"warnings"`
	Errors   []LintIssue `json:"errors"`
	Stats    LintStats   `json:"stats"`
}

var (
	placeholderPattern = regexp.MustCompile(`(?i)(\[INSERT\b[^\]]*\]|\bTODO\b|\bTBD\b)`)
	hashtagPattern     = regexp.MustCompile(`#[\p{L}\p{N}_]+`)
)

// Lint runs deterministic local pre-publish checks on a Threads or Instagram draft payload
// with zero external network calls.
func Lint(ctx context.Context, in LintInput) LintReport {
	report := LintReport{
		OK:       true,
		Warnings: []LintIssue{},
		Errors:   []LintIssue{},
	}

	now := in.Now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}

	primaryText, secondaryText, mediaIDs := extractLintFields(in.Platform, in.Payload)
	charCount := tools.TextLen(primaryText)
	byteCount := len(primaryText)

	report.Stats.CharCount = charCount
	report.Stats.ByteCount = byteCount

	switch in.Platform {
	case PlatformThreads:
		report.Stats.CharLimit = tools.MaxPostTextLen
		if charCount > tools.MaxPostTextLen {
			report.addError(LintIssue{
				Code:     "text_too_long",
				Severity: "error",
				Field:    "text",
				Message:  fmt.Sprintf("Threads text has %d characters, exceeding the %d-character limit", charCount, tools.MaxPostTextLen),
				Details: map[string]any{
					"char_count": charCount,
					"byte_count": byteCount,
					"limit":      tools.MaxPostTextLen,
				},
			})
		} else if byteCount > tools.MaxPostTextLen {
			report.addWarning(LintIssue{
				Code:     "utf8_bytes_exceed_limit",
				Severity: "warning",
				Field:    "text",
				Message:  fmt.Sprintf("Threads text is %d UTF-8 bytes (%d graphemes), which may exceed Meta's %d-byte limit", byteCount, charCount, tools.MaxPostTextLen),
				Details: map[string]any{
					"char_count": charCount,
					"byte_count": byteCount,
					"limit":      tools.MaxPostTextLen,
				},
			})
		}
	case PlatformInstagram:
		report.Stats.CharLimit = tools.MaxIGCaptionLen
		if charCount > tools.MaxIGCaptionLen {
			report.addWarning(LintIssue{
				Code:     "caption_too_long",
				Severity: "warning",
				Field:    "caption",
				Message:  fmt.Sprintf("Instagram caption has %d characters, exceeding the %d-character limit", charCount, tools.MaxIGCaptionLen),
				Details: map[string]any{
					"char_count": charCount,
					"byte_count": byteCount,
					"limit":      tools.MaxIGCaptionLen,
				},
			})
		}
		hashtags := len(hashtagPattern.FindAllString(primaryText, -1))
		report.Stats.HashtagCount = hashtags
		if hashtags > tools.MaxIGHashtags {
			report.addWarning(LintIssue{
				Code:     "too_many_hashtags",
				Severity: "warning",
				Field:    "caption",
				Message:  fmt.Sprintf("Instagram caption has %d hashtags, exceeding the maximum of %d", hashtags, tools.MaxIGHashtags),
				Details: map[string]any{
					"hashtag_count": hashtags,
					"limit":         tools.MaxIGHashtags,
				},
			})
		}
	}

	// Placeholder detection across primary text and optional text attachment.
	combinedText := primaryText
	if secondaryText != "" {
		if combinedText != "" {
			combinedText += "\n" + secondaryText
		} else {
			combinedText = secondaryText
		}
	}
	if matches := placeholderPattern.FindAllString(combinedText, -1); len(matches) > 0 {
		report.addWarning(LintIssue{
			Code:     "placeholder_detected",
			Severity: "warning",
			Field:    textFieldForPlatform(in.Platform),
			Message:  fmt.Sprintf("Placeholder text detected (%s); replace before publishing", strings.Join(dedupeStrings(matches), ", ")),
			Details: map[string]any{
				"matches": dedupeStrings(matches),
			},
		})
	}

	// Staged media existence & expiry check.
	if len(mediaIDs) > 0 && in.Media != nil && strings.TrimSpace(in.PrincipalID) != "" {
		for _, mid := range mediaIDs {
			sm, err := in.Media.Get(ctx, in.PrincipalID, mid)
			if err != nil {
				report.addWarning(LintIssue{
					Code:     "staged_media_missing",
					Severity: "warning",
					Field:    "media",
					Message:  fmt.Sprintf("Staged media %q was not found; re-stage before publishing", mid),
					Details: map[string]any{
						"media_id": mid,
					},
				})
				continue
			}
			if sm.State == media.StateReleased {
				report.addWarning(LintIssue{
					Code:     "staged_media_released",
					Severity: "warning",
					Field:    "media",
					Message:  fmt.Sprintf("Staged media %q has already been released; re-stage before publishing", mid),
					Details: map[string]any{
						"media_id": mid,
					},
				})
				continue
			}
			if !sm.ExpiresAt.IsZero() && !sm.ExpiresAt.After(now) {
				report.addWarning(LintIssue{
					Code:     "staged_media_expired",
					Severity: "warning",
					Field:    "media",
					Message:  fmt.Sprintf("Staged media %q expired at %s; re-stage before publishing", mid, sm.ExpiresAt.UTC().Format(time.RFC3339)),
					Details: map[string]any{
						"media_id":   mid,
						"expires_at": sm.ExpiresAt.UTC().Format(time.RFC3339),
					},
				})
			}
		}
	}

	// Bigram Jaccard similarity against recent local drafts and operations.
	if strings.TrimSpace(combinedText) != "" {
		recent := in.RecentTexts
		if recent == nil && in.Store != nil && strings.TrimSpace(in.PrincipalID) != "" {
			if fetched, err := in.Store.RecentTexts(ctx, in.PrincipalID, in.DraftID, DefaultRecentTextsLimit); err == nil {
				recent = fetched
			}
		}
		if len(recent) > 0 {
			candidateBigrams := buildBigrams(combinedText)
			var (
				maxSim    float64
				similarID string
			)
			for _, rt := range recent {
				if in.DraftID != "" && rt.ID == in.DraftID {
					continue
				}
				sim := jaccardSimilarity(candidateBigrams, buildBigrams(rt.Text))
				if sim > maxSim {
					maxSim = sim
					similarID = rt.ID
				}
			}
			rounded := math.Round(maxSim*10000) / 10000
			if rounded > 0 {
				report.Stats.MaxSimilarity = rounded
			}
			if maxSim >= SimilarityWarningThreshold {
				report.Stats.SimilarID = similarID
				report.addWarning(LintIssue{
					Code:     "high_similarity",
					Severity: "warning",
					Field:    textFieldForPlatform(in.Platform),
					Message:  fmt.Sprintf("Text is %.0f%% similar to recent content %q (threshold %.0f%%)", maxSim*100, similarID, SimilarityWarningThreshold*100),
					Details: map[string]any{
						"max_similarity": rounded,
						"similar_id":     similarID,
						"threshold":      SimilarityWarningThreshold,
					},
				})
			}
		}
	}

	return report
}

func (r *LintReport) addWarning(issue LintIssue) {
	r.Warnings = append(r.Warnings, issue)
}

func (r *LintReport) addError(issue LintIssue) {
	r.OK = false
	r.Errors = append(r.Errors, issue)
}

func textFieldForPlatform(p Platform) string {
	if p == PlatformInstagram {
		return "caption"
	}
	return "text"
}

type lintPayloadView struct {
	Text           string   `json:"text"`
	Caption        string   `json:"caption"`
	MediaIDs       []string `json:"media_ids"`
	StagedMediaID  string   `json:"staged_media_id"`
	StagedID       string   `json:"staged_id"`
	CoverMediaID   string   `json:"cover_media_id"`
	TextAttachment *struct {
		Plaintext string `json:"plaintext"`
	} `json:"text_attachment"`
	Media []struct {
		MediaID       string `json:"media_id"`
		StagedMediaID string `json:"staged_media_id"`
		StagedID      string `json:"staged_id"`
	} `json:"media"`
	Carousel []struct {
		MediaID       string `json:"media_id"`
		StagedMediaID string `json:"staged_media_id"`
		StagedID      string `json:"staged_id"`
	} `json:"carousel"`
}

func extractLintFields(platform Platform, raw json.RawMessage) (primaryText, secondaryText string, mediaIDs []string) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", "", nil
	}
	var p lintPayloadView
	if err := json.Unmarshal(trimmed, &p); err != nil {
		return "", "", nil
	}

	if platform == PlatformInstagram {
		primaryText = p.Caption
		if primaryText == "" {
			primaryText = p.Text
		}
	} else {
		primaryText = p.Text
		if primaryText == "" {
			primaryText = p.Caption
		}
	}
	if p.TextAttachment != nil {
		secondaryText = p.TextAttachment.Plaintext
	}

	seen := make(map[string]bool)
	addID := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		mediaIDs = append(mediaIDs, id)
	}

	for _, id := range p.MediaIDs {
		addID(id)
	}
	addID(p.StagedMediaID)
	addID(p.StagedID)
	addID(p.CoverMediaID)
	for _, m := range p.Media {
		addID(m.MediaID)
		addID(m.StagedMediaID)
		addID(m.StagedID)
	}
	for _, m := range p.Carousel {
		addID(m.MediaID)
		addID(m.StagedMediaID)
		addID(m.StagedID)
	}

	return primaryText, secondaryText, mediaIDs
}

// buildBigrams tokenizes normalized lowercase words into adjacent 2-word bigrams.
// If fewer than 2 words exist (single-word or CJK text without spaces), it falls back
// to adjacent 2-rune character bigrams over normalized letters/digits.
func buildBigrams(s string) map[string]struct{} {
	words := tokenizeWords(s)
	out := make(map[string]struct{})
	if len(words) >= 2 {
		for i := 0; i < len(words)-1; i++ {
			out[words[i]+" "+words[i+1]] = struct{}{}
		}
		return out
	}

	// Fallback to 2-rune character bigrams for single-word or spaceless CJK text.
	var runes []rune
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			runes = append(runes, r)
		}
	}
	if len(runes) >= 2 {
		for i := 0; i < len(runes)-1; i++ {
			out[string(runes[i:i+2])] = struct{}{}
		}
	} else if len(runes) == 1 {
		out[string(runes)] = struct{}{}
	}
	return out
}

func tokenizeWords(s string) []string {
	var (
		words []string
		buf   strings.Builder
	)
	flush := func() {
		if buf.Len() > 0 {
			words = append(words, buf.String())
			buf.Reset()
		}
	}
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '\'' {
			buf.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return words
}

// BigramJaccard computes the Jaccard similarity |A ∩ B| / |A ∪ B| between two texts'
// bigram sets.
func BigramJaccard(a, b string) float64 {
	return jaccardSimilarity(buildBigrams(a), buildBigrams(b))
}

func jaccardSimilarity(a, b map[string]struct{}) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	intersection := 0
	for k := range a {
		if _, ok := b[k]; ok {
			intersection++
		}
	}
	union := len(a) + len(b) - intersection
	if union == 0 {
		return 0
	}
	return float64(intersection) / float64(union)
}

func dedupeStrings(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

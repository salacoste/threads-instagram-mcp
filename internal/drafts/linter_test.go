package drafts_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/drafts"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
)

type fakeMediaGetter struct {
	items map[string]media.StagedMedia
}

func (f *fakeMediaGetter) Get(_ context.Context, principalID, id string) (media.StagedMedia, error) {
	sm, ok := f.items[principalID+":"+id]
	if !ok {
		return media.StagedMedia{}, errs.New(errs.CodeNotFound, "not found")
	}
	return sm, nil
}

func hasIssueCode(issues []drafts.LintIssue, code string) bool {
	for _, it := range issues {
		if it.Code == code {
			return true
		}
	}
	return false
}

func TestLint_ThreadsGraphemeAndUTF8ByteCount(t *testing.T) {
	ctx := context.Background()

	// 501 ASCII chars -> error text_too_long.
	longText := strings.Repeat("a", 501)
	rep := drafts.Lint(ctx, drafts.LintInput{
		Platform: drafts.PlatformThreads,
		Payload:  json.RawMessage(fmt.Sprintf(`{"text":%q}`, longText)),
	})
	if rep.OK {
		t.Errorf("expected OK=false for 501-char Threads post")
	}
	if !hasIssueCode(rep.Errors, "text_too_long") {
		t.Errorf("expected text_too_long error, got %+v", rep.Errors)
	}
	if rep.Stats.CharCount != 501 || rep.Stats.CharLimit != 500 {
		t.Errorf("stats = %+v", rep.Stats)
	}

	// 200 multi-byte emojis = 200 graphemes (<= 500), 800 UTF-8 bytes (> 500) -> utf8_bytes_exceed_limit warning.
	emojiText := strings.Repeat("🚀", 200)
	repEmoji := drafts.Lint(ctx, drafts.LintInput{
		Platform: drafts.PlatformThreads,
		Payload:  json.RawMessage(fmt.Sprintf(`{"text":%q}`, emojiText)),
	})
	if !repEmoji.OK {
		t.Errorf("expected OK=true when graphemes <= 500, got errors: %+v", repEmoji.Errors)
	}
	if !hasIssueCode(repEmoji.Warnings, "utf8_bytes_exceed_limit") {
		t.Errorf("expected utf8_bytes_exceed_limit warning, got %+v", repEmoji.Warnings)
	}
	if repEmoji.Stats.CharCount != 200 || repEmoji.Stats.ByteCount != 800 {
		t.Errorf("emoji stats = %+v, want chars=200 bytes=800", repEmoji.Stats)
	}
}

func TestLint_InstagramCaptionAndHashtags(t *testing.T) {
	ctx := context.Background()

	// 31 hashtags -> too_many_hashtags warning.
	var tags []string
	for i := 1; i <= 31; i++ {
		tags = append(tags, fmt.Sprintf("#tag%d", i))
	}
	caption := "Launch day! " + strings.Join(tags, " ")
	rep := drafts.Lint(ctx, drafts.LintInput{
		Platform: drafts.PlatformInstagram,
		Payload:  json.RawMessage(fmt.Sprintf(`{"caption":%q}`, caption)),
	})
	if !hasIssueCode(rep.Warnings, "too_many_hashtags") {
		t.Errorf("expected too_many_hashtags warning, got %+v", rep.Warnings)
	}
	if rep.Stats.HashtagCount != 31 {
		t.Errorf("HashtagCount = %d, want 31", rep.Stats.HashtagCount)
	}

	// Caption > 2200 chars -> caption_too_long warning.
	longCaption := strings.Repeat("x", 2201)
	repLong := drafts.Lint(ctx, drafts.LintInput{
		Platform: drafts.PlatformInstagram,
		Payload:  json.RawMessage(fmt.Sprintf(`{"caption":%q}`, longCaption)),
	})
	if !hasIssueCode(repLong.Warnings, "caption_too_long") {
		t.Errorf("expected caption_too_long warning, got %+v", repLong.Warnings)
	}
}

func TestLint_PlaceholderDetection(t *testing.T) {
	ctx := context.Background()

	cases := []struct {
		name string
		text string
		want bool
	}{
		{"insert_bracket", "Check out [INSERT link here] today!", true},
		{"todo_word", "We should TODO add stats", true},
		{"tbd_lowercase", "Date is tbd for now", true},
		{"clean_text", "Shipped v1.2 with zero issues.", false},
		{"no_substring_false_positive", "Metodology and mastodon are fine.", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rep := drafts.Lint(ctx, drafts.LintInput{
				Platform: drafts.PlatformThreads,
				Payload:  json.RawMessage(fmt.Sprintf(`{"text":%q}`, tc.text)),
			})
			got := hasIssueCode(rep.Warnings, "placeholder_detected")
			if got != tc.want {
				t.Errorf("placeholder_detected = %v, want %v (warnings=%+v)", got, tc.want, rep.Warnings)
			}
		})
	}
}

func TestLint_StagedMediaExpiry(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)

	mg := &fakeMediaGetter{
		items: map[string]media.StagedMedia{
			"p1:med_ok": {
				ID:        "med_ok",
				State:     media.StateStaged,
				ExpiresAt: now.Add(time.Hour),
			},
			"p1:med_expired": {
				ID:        "med_expired",
				State:     media.StateStaged,
				ExpiresAt: now.Add(-time.Minute),
			},
			"p1:med_released": {
				ID:        "med_released",
				State:     media.StateReleased,
				ExpiresAt: now.Add(time.Hour),
			},
		},
	}

	rep := drafts.Lint(ctx, drafts.LintInput{
		Platform:    drafts.PlatformInstagram,
		PrincipalID: "p1",
		Media:       mg,
		Now:         now,
		Payload: json.RawMessage(`{
			"caption": "Carousel post",
			"media": [
				{"staged_media_id": "med_ok"},
				{"staged_media_id": "med_expired"},
				{"staged_media_id": "med_released"},
				{"staged_media_id": "med_missing"}
			]
		}`),
	})

	if !hasIssueCode(rep.Warnings, "staged_media_expired") {
		t.Errorf("missing staged_media_expired warning: %+v", rep.Warnings)
	}
	if !hasIssueCode(rep.Warnings, "staged_media_released") {
		t.Errorf("missing staged_media_released warning: %+v", rep.Warnings)
	}
	if !hasIssueCode(rep.Warnings, "staged_media_missing") {
		t.Errorf("missing staged_media_missing warning: %+v", rep.Warnings)
	}
	if len(rep.Warnings) != 3 {
		t.Errorf("expected exactly 3 media warnings (not med_ok), got %d: %+v", len(rep.Warnings), rep.Warnings)
	}
}

func TestLint_BigramJaccardSimilarityThreshold(t *testing.T) {
	ctx := context.Background()

	// High overlap (>= 0.45): 6 bigrams, 5 shared -> 5/7 ≈ 0.7143.
	recent := []drafts.RecentText{
		{
			ID:     "dft_prev",
			Source: "draft",
			Text:   "shipping local first drafts and idea bank today",
		},
	}
	repHigh := drafts.Lint(ctx, drafts.LintInput{
		Platform:    drafts.PlatformThreads,
		DraftID:     "dft_curr",
		Payload:     json.RawMessage(`{"text":"shipping local first drafts and idea bank tomorrow"}`),
		RecentTexts: recent,
	})
	if !hasIssueCode(repHigh.Warnings, "high_similarity") {
		t.Fatalf("expected high_similarity warning, got %+v (stats=%+v)", repHigh.Warnings, repHigh.Stats)
	}
	if repHigh.Stats.SimilarID != "dft_prev" || repHigh.Stats.MaxSimilarity < 0.45 {
		t.Errorf("unexpected similarity stats: %+v", repHigh.Stats)
	}

	// Low overlap (< 0.45): 1 shared bigram out of many -> no warning.
	repLow := drafts.Lint(ctx, drafts.LintInput{
		Platform:    drafts.PlatformThreads,
		DraftID:     "dft_curr2",
		Payload:     json.RawMessage(`{"text":"local first architecture makes coffee taste better every single morning"}`),
		RecentTexts: recent,
	})
	if hasIssueCode(repLow.Warnings, "high_similarity") {
		t.Errorf("unexpected high_similarity warning below threshold: %+v (stats=%+v)", repLow.Warnings, repLow.Stats)
	}

	// CJK / spaceless fallback character bigrams.
	simCJK := drafts.BigramJaccard("ローカル下書き機能を公開しました", "ローカル下書き機能を公開予定です")
	if simCJK < 0.45 {
		t.Errorf("expected CJK bigram similarity >= 0.45, got %v", simCJK)
	}
}

package tools_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

func TestIGStoriesTools_CatalogMetadata(t *testing.T) {
	t.Parallel()

	entries := tools.IGStoriesTools()
	if len(entries) != 2 {
		t.Fatalf("len(IGStoriesTools()) = %d, want 2", len(entries))
	}

	list := entries[0]
	if list.Name != "ig_list_stories" {
		t.Errorf("entries[0].Name = %q, want ig_list_stories", list.Name)
	}
	if list.Toolset != tools.ToolsetIGRead || tools.ToolsetIGRead != "ig.read" {
		t.Errorf("ig_list_stories toolset = %q, want ig.read", list.Toolset)
	}
	if list.Class != tools.ClassRead {
		t.Errorf("ig_list_stories class = %q, want read", list.Class)
	}
	if !list.Annotations.ReadOnlyHint || list.Annotations.DestructiveHint || !list.Annotations.IdempotentHint || !list.Annotations.OpenWorldHint {
		t.Errorf("ig_list_stories annotations = %+v", list.Annotations)
	}

	ins := entries[1]
	if ins.Name != "ig_get_story_insights" {
		t.Errorf("entries[1].Name = %q, want ig_get_story_insights", ins.Name)
	}
	if ins.Toolset != tools.ToolsetInsights || tools.ToolsetInsights != "insights" {
		t.Errorf("ig_get_story_insights toolset = %q, want insights", ins.Toolset)
	}
	if ins.Class != tools.ClassRead {
		t.Errorf("ig_get_story_insights class = %q, want read", ins.Class)
	}
	if !ins.Annotations.ReadOnlyHint || ins.Annotations.DestructiveHint || !ins.Annotations.IdempotentHint || !ins.Annotations.OpenWorldHint {
		t.Errorf("ig_get_story_insights annotations = %+v", ins.Annotations)
	}
}

func TestParseIGListStoriesArgs(t *testing.T) {
	t.Parallel()

	validCursor := tools.EncodeIGCursor(domain.AccountID("acct_1"), "META_AFTER_1")

	t.Run("defaults_on_empty_input", func(t *testing.T) {
		got, err := tools.ParseIGListStoriesArgs(nil, "")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Limit != tools.DefaultIGListStoriesLimit || got.Format != "json" || got.Cursor != "" {
			t.Fatalf("got = %+v", got)
		}
	})

	t.Run("valid_args_with_cursor_and_compact_format", func(t *testing.T) {
		raw := json.RawMessage(`{"account":"@creator","limit":50,"cursor":"` + validCursor + `","format":"compact"}`)
		got, err := tools.ParseIGListStoriesArgs(raw, domain.AccountID("acct_1"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Account != "@creator" || got.Limit != 50 || got.Cursor != "META_AFTER_1" || got.Format != "compact" {
			t.Fatalf("got = %+v", got)
		}
	})

	t.Run("rejections", func(t *testing.T) {
		cases := []struct {
			name      string
			raw       string
			acct      domain.AccountID
			wantField string
		}{
			{name: "limit_zero", raw: `{"limit":0}`, wantField: "limit"},
			{name: "limit_over_50", raw: `{"limit":51}`, wantField: "limit"},
			{name: "malformed_cursor", raw: `{"cursor":"not-base64!!!"}`, wantField: "cursor"},
			{name: "foreign_account_cursor", raw: `{"cursor":"` + validCursor + `"}`, acct: domain.AccountID("acct_2"), wantField: "cursor"},
			{name: "invalid_format", raw: `{"format":"yaml"}`, wantField: "format"},
			{name: "unknown_field", raw: `{"extra":true}`, wantField: "arguments"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := tools.ParseIGListStoriesArgs(json.RawMessage(tc.raw), tc.acct)
				e, ok := errs.As(err)
				if !ok || e.Code != errs.CodeInvalidArgument {
					t.Fatalf("err = %v, want invalid_argument", err)
				}
				if e.Details["field"] != tc.wantField {
					t.Errorf("details.field = %v, want %q", e.Details["field"], tc.wantField)
				}
			})
		}
	})
}

func TestParseIGGetStoryInsightsArgs(t *testing.T) {
	t.Parallel()

	t.Run("defaults_metrics_and_format", func(t *testing.T) {
		got, err := tools.ParseIGGetStoryInsightsArgs(json.RawMessage(`{"story_id":"EXAMPLE_STORY_1"}`))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.StoryID != "EXAMPLE_STORY_1" || got.Format != "json" {
			t.Fatalf("got = %+v", got)
		}
		if !slices.Equal(got.Metrics, instagram.DefaultStoryMetrics) {
			t.Errorf("metrics = %v, want %v", got.Metrics, instagram.DefaultStoryMetrics)
		}
	})

	t.Run("custom_metrics_dedup_and_compact", func(t *testing.T) {
		got, err := tools.ParseIGGetStoryInsightsArgs(json.RawMessage(`{
			"account": "@brand",
			"story_id": "EXAMPLE_STORY_2",
			"metrics": ["VIEWS", "taps_forward", "taps_back", "exits", "views"],
			"format": "compact"
		}`))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := []string{"views", "taps_forward", "taps_back", "exits"}
		if !slices.Equal(got.Metrics, want) {
			t.Errorf("metrics = %v, want %v", got.Metrics, want)
		}
		if got.Format != "compact" || got.Account != "@brand" {
			t.Errorf("got = %+v", got)
		}
	})

	t.Run("retired_impressions_rejected_with_hint", func(t *testing.T) {
		_, err := tools.ParseIGGetStoryInsightsArgs(json.RawMessage(`{"story_id":"EXAMPLE_STORY_1","metrics":["impressions"]}`))
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument {
			t.Fatalf("err = %v, want invalid_argument", err)
		}
		if !strings.Contains(e.Hint, "use 'views'") {
			t.Errorf("hint = %q, want use 'views'", e.Hint)
		}
	})

	t.Run("rejections", func(t *testing.T) {
		cases := []struct {
			name      string
			raw       string
			wantField string
		}{
			{name: "missing_story_id", raw: `{}`, wantField: "story_id"},
			{name: "blank_story_id", raw: `{"story_id":"   "}`, wantField: "story_id"},
			{name: "retired_plays", raw: `{"story_id":"EXAMPLE_STORY_1","metrics":["plays"]}`, wantField: "metrics"},
			{name: "unknown_metric", raw: `{"story_id":"EXAMPLE_STORY_1","metrics":["bookmarks"]}`, wantField: "metrics"},
			{name: "invalid_format", raw: `{"story_id":"EXAMPLE_STORY_1","format":"xml"}`, wantField: "format"},
			{name: "unknown_field", raw: `{"story_id":"EXAMPLE_STORY_1","bogus":1}`, wantField: "arguments"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := tools.ParseIGGetStoryInsightsArgs(json.RawMessage(tc.raw))
				e, ok := errs.As(err)
				if !ok || e.Code != errs.CodeInvalidArgument {
					t.Fatalf("err = %v, want invalid_argument", err)
				}
				if e.Details["field"] != tc.wantField {
					t.Errorf("details.field = %v, want %q", e.Details["field"], tc.wantField)
				}
			})
		}
	})
}

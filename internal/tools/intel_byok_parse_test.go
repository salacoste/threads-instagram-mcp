package tools_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

func TestIntelBYOKTools_CatalogMetadata(t *testing.T) {
	cat := tools.IntelBYOKTools()
	if len(cat) != 1 {
		t.Fatalf("IntelBYOKTools len = %d, want 1", len(cat))
	}
	e := cat[0]
	if e.Name != "intel_byok_enrich" {
		t.Fatalf("tool name = %q, want intel_byok_enrich", e.Name)
	}
	if e.Toolset != tools.ToolsetIntelBYOK {
		t.Fatalf("toolset = %q, want %q", e.Toolset, tools.ToolsetIntelBYOK)
	}
	if tools.ToolsetIntelBYOK != "intel.byok" {
		t.Fatalf("ToolsetIntelBYOK = %q, want intel.byok", tools.ToolsetIntelBYOK)
	}
	if e.Class != tools.ClassRead {
		t.Fatalf("class = %q, want %q", e.Class, tools.ClassRead)
	}
	if !e.Annotations.ReadOnlyHint || e.Annotations.DestructiveHint || !e.Annotations.IdempotentHint || !e.Annotations.OpenWorldHint {
		t.Fatalf("unexpected annotations: %+v", e.Annotations)
	}
}

func TestParseIntelBYOKEnrichArgs_ValidAndInvalid(t *testing.T) {
	t.Run("profile_lookup_valid", func(t *testing.T) {
		got, err := tools.ParseIntelBYOKEnrichArgs(json.RawMessage(`{
			"operation": "profile_lookup",
			"platform": "instagram",
			"handle": "@Creator_One",
			"save_snapshot_watchlist_id": "wl_01"
		}`))
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if got.Operation != "profile_lookup" || got.Platform != "instagram" || got.Handle != "creator_one" || got.SaveSnapshotWatchlistID != "wl_01" || got.Limit != 10 {
			t.Fatalf("unexpected args: %+v", got)
		}
	})

	t.Run("recent_posts_valid", func(t *testing.T) {
		got, err := tools.ParseIntelBYOKEnrichArgs(json.RawMessage(`{
			"operation": "recent_posts",
			"platform": "threads",
			"handle": "creator_two",
			"limit": 25,
			"cursor": "abc123"
		}`))
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if got.Limit != 25 || got.Cursor != "abc123" || got.Handle != "creator_two" {
			t.Fatalf("unexpected args: %+v", got)
		}
	})

	t.Run("topic_search_valid", func(t *testing.T) {
		got, err := tools.ParseIntelBYOKEnrichArgs(json.RawMessage(`{
			"operation": "topic_search",
			"platform": "threads",
			"query": "  creator   economy ",
			"limit": 5
		}`))
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if got.Query != "creator economy" || got.Limit != 5 {
			t.Fatalf("unexpected args: %+v", got)
		}
	})

	invalidCases := []struct {
		name string
		raw  string
	}{
		{"unknown_field", `{"operation":"profile_lookup","platform":"instagram","handle":"a","extra":1}`},
		{"bad_operation", `{"operation":"scrape","platform":"instagram","handle":"a"}`},
		{"bad_platform", `{"operation":"profile_lookup","platform":"tiktok","handle":"a"}`},
		{"missing_handle_profile", `{"operation":"profile_lookup","platform":"instagram"}`},
		{"bad_handle", `{"operation":"profile_lookup","platform":"instagram","handle":"bad handle!"}`},
		{"missing_query_topic", `{"operation":"topic_search","platform":"threads"}`},
		{"limit_zero", `{"operation":"recent_posts","platform":"instagram","handle":"a","limit":0}`},
		{"limit_over_25", `{"operation":"recent_posts","platform":"instagram","handle":"a","limit":26}`},
		{"cursor_too_long", `{"operation":"recent_posts","platform":"instagram","handle":"a","cursor":"` + strings.Repeat("x", 600) + `"}`},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tools.ParseIntelBYOKEnrichArgs(json.RawMessage(tc.raw)); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

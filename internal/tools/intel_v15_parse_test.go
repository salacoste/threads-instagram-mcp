package tools_test

import (
	"encoding/json"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

func TestIntelV15Tools_CatalogMetadata(t *testing.T) {
	entries := tools.IntelV15Tools()
	if len(entries) != 4 {
		t.Fatalf("len(IntelV15Tools) = %d, want 4", len(entries))
	}
	want := map[string]struct {
		class    tools.Class
		readOnly bool
	}{
		"intel_trend_radar_manage": {class: tools.ClassLocal, readOnly: false},
		"intel_trend_radar":        {class: tools.ClassRead, readOnly: true},
		"meta_ad_library_search":   {class: tools.ClassRead, readOnly: true},
		"intel_quota_status":       {class: tools.ClassRead, readOnly: true},
	}
	for _, e := range entries {
		if e.Toolset != tools.ToolsetIntel {
			t.Errorf("tool %s toolset = %q, want %q", e.Name, e.Toolset, tools.ToolsetIntel)
		}
		w, ok := want[e.Name]
		if !ok {
			t.Errorf("unexpected tool %q", e.Name)
			continue
		}
		if e.Class != w.class {
			t.Errorf("tool %s class = %q, want %q", e.Name, e.Class, w.class)
		}
		if e.Annotations.ReadOnlyHint != w.readOnly {
			t.Errorf("tool %s ReadOnlyHint = %t, want %t", e.Name, e.Annotations.ReadOnlyHint, w.readOnly)
		}
	}
}

func TestParseIntelTrendRadarManageArgs(t *testing.T) {
	// NFC hashtag normalization + leading '#' strip + lowercase.
	args, err := tools.ParseIntelTrendRadarManageArgs(json.RawMessage(`{
		"action": "add",
		"platform": "instagram",
		"query": "#Cafe\u0301",
		"search_mode": "recent",
		"poll_interval_hours": 12
	}`))
	if err != nil {
		t.Fatalf("ParseIntelTrendRadarManageArgs: %v", err)
	}
	if args.Kind != "ig_hashtag" || args.Query != "caf\u00e9" || args.SearchMode != "recent" || args.PollIntervalHours != 12 {
		t.Fatalf("unexpected parsed args: %+v", args)
	}

	// Threads keyword radar auto-infers kind.
	thArgs, err := tools.ParseIntelTrendRadarManageArgs(json.RawMessage(`{
		"action": "add",
		"platform": "threads",
		"query": "  creator   economy  "
	}`))
	if err != nil {
		t.Fatalf("ParseIntelTrendRadarManageArgs threads: %v", err)
	}
	if thArgs.Kind != "threads_keyword" || thArgs.Query != "creator economy" || thArgs.SearchMode != "top" || thArgs.PollIntervalHours != 24 {
		t.Fatalf("unexpected threads args: %+v", thArgs)
	}

	// Reject mismatched platform/kind and invalid poll interval.
	for _, raw := range []string{
		`{"action":"add","platform":"instagram","kind":"threads_keyword","query":"test"}`,
		`{"action":"add","platform":"instagram","query":"has space"}`,
		`{"action":"add","platform":"instagram","query":"#ok","poll_interval_hours":2}`,
		`{"action":"pause"}`,
	} {
		if _, err := tools.ParseIntelTrendRadarManageArgs(json.RawMessage(raw)); err == nil {
			t.Errorf("expected error for %s", raw)
		}
	}
}

func TestParseIntelTrendRadarArgs(t *testing.T) {
	args, err := tools.ParseIntelTrendRadarArgs(json.RawMessage(`{"radar_id":"rad_1","refresh":true,"limit":15,"format":"compact"}`))
	if err != nil {
		t.Fatalf("ParseIntelTrendRadarArgs: %v", err)
	}
	if args.RadarID != "rad_1" || !args.Refresh || args.Limit != 15 || args.Format != "compact" {
		t.Fatalf("unexpected args: %+v", args)
	}
	if _, err := tools.ParseIntelTrendRadarArgs(json.RawMessage(`{"limit":51}`)); err == nil {
		t.Fatal("expected error for limit > 50")
	}
	if _, err := tools.ParseIntelTrendRadarArgs(json.RawMessage(`{"format":"xml"}`)); err == nil {
		t.Fatal("expected error for invalid format")
	}
}

func TestParseMetaAdLibrarySearchArgs(t *testing.T) {
	args, err := tools.ParseMetaAdLibrarySearchArgs(json.RawMessage(`{
		"ad_reached_countries": ["de", "FR", "de"],
		"search_terms": "coffee",
		"search_page_ids": ["123456"],
		"publisher_platforms": ["instagram", "THREADS"],
		"media_type": "video",
		"ad_delivery_date_min": "2026-01-01",
		"ad_delivery_date_max": "2026-06-01",
		"limit": 30,
		"cursor": "CUR_1",
		"format": "compact"
	}`))
	if err != nil {
		t.Fatalf("ParseMetaAdLibrarySearchArgs: %v", err)
	}
	if len(args.AdReachedCountries) != 2 || args.AdReachedCountries[0] != "DE" || args.AdReachedCountries[1] != "FR" {
		t.Fatalf("countries = %v", args.AdReachedCountries)
	}
	if args.AdType != "ALL" || args.AdActiveStatus != "ACTIVE" || args.Limit != 30 || args.Format != "compact" {
		t.Fatalf("unexpected args: %+v", args)
	}

	for _, bad := range []string{
		`{}`,
		`{"ad_reached_countries":["USA"]}`,
		`{"ad_reached_countries":["12"]}`,
		`{"ad_reached_countries":["US"],"search_page_ids":["not_numeric"]}`,
		`{"ad_reached_countries":["US"],"ad_delivery_date_min":"2026/01/01"}`,
		`{"ad_reached_countries":["US"],"limit":51}`,
		`{"ad_reached_countries":["US"],"ad_type":"BOGUS"}`,
	} {
		if _, err := tools.ParseMetaAdLibrarySearchArgs(json.RawMessage(bad)); err == nil {
			t.Errorf("expected error for %s", bad)
		}
	}
}

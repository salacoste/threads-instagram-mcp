package tools

import (
	"encoding/json"
	"testing"
)

func TestIntelCatalog_CountAndSafetyClasses(t *testing.T) {
	entries := IntelCatalog()
	if len(entries) != 6 {
		t.Fatalf("len(IntelCatalog()) = %d, want 6", len(entries))
	}
	for _, e := range entries {
		if e.Toolset != ToolsetIntel {
			t.Errorf("tool %s has toolset %q, want %q", e.Name, e.Toolset, ToolsetIntel)
		}
		if e.Class != ClassRead && e.Class != ClassLocal {
			t.Errorf("tool %s has class %q, want ClassRead or ClassLocal (must work under --readonly/--dry-run)", e.Name, e.Class)
		}
		if e.Annotations.DestructiveHint {
			t.Errorf("tool %s must not set DestructiveHint", e.Name)
		}
	}
}

func TestParseIntelWatchlistManageArgs(t *testing.T) {
	got, err := ParseIntelWatchlistManageArgs(json.RawMessage(`{
		"action": "add",
		"platform": "instagram",
		"target_username": "@Rival.Creator_1",
		"cadence_hours": 12
	}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.TargetUsername != "rival.creator_1" || got.CadenceHours != 12 {
		t.Fatalf("unexpected parsed args: %+v", got)
	}

	// Reject out-of-range cadence, bad username, missing watchlist_id on remove.
	badCases := []string{
		`{"action":"add","platform":"instagram","target_username":"bad-dash"}`,
		`{"action":"add","platform":"instagram","target_username":"ok_user","cadence_hours":3}`,
		`{"action":"remove"}`,
		`{"action":"unknown"}`,
	}
	for _, raw := range badCases {
		if _, err := ParseIntelWatchlistManageArgs(json.RawMessage(raw)); err == nil {
			t.Errorf("expected error for %s", raw)
		}
	}
}

func TestParseIntelWatchlistBenchmarkArgs(t *testing.T) {
	got, err := ParseIntelWatchlistBenchmarkArgs(json.RawMessage(`{"window_days":90,"platform":"threads","benchmark_account":"acc_1"}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.WindowDays != 90 || got.Platform != "threads" || got.BenchmarkAccount != "acc_1" {
		t.Fatalf("unexpected parsed args: %+v", got)
	}
	if _, err := ParseIntelWatchlistBenchmarkArgs(json.RawMessage(`{"window_days":14}`)); err == nil {
		t.Fatal("expected error for unsupported window_days=14")
	}
}

func TestParseIntelInspirationAndOEmbedArgs(t *testing.T) {
	if _, err := ParseIntelOEmbedLookupArgs(json.RawMessage(`{}`)); err == nil {
		t.Fatal("expected error when url is missing")
	}

	save, err := ParseIntelInspirationManageArgs(json.RawMessage(`{"action":"save","platform":"instagram","title":"Great hook","tags":["hooks"]}`))
	if err != nil {
		t.Fatalf("unexpected save error: %v", err)
	}
	if save.EnrichOEmbed {
		t.Fatal("expected EnrichOEmbed=false when url is empty")
	}

	list, err := ParseIntelInspirationListArgs(json.RawMessage(`{"format":"compact","limit":10}`))
	if err != nil {
		t.Fatalf("unexpected list error: %v", err)
	}
	if list.Format != "compact" || list.Limit != 10 {
		t.Fatalf("unexpected list args: %+v", list)
	}
	if _, err := ParseIntelInspirationListArgs(json.RawMessage(`{"format":"xml"}`)); err == nil {
		t.Fatal("expected error for invalid format")
	}
}

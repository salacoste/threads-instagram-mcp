package tools_test

import (
	"encoding/json"
	"sort"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/crm"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

func TestCRMTools_CatalogMetadataAndClasses(t *testing.T) {
	entries := tools.CRMTools()
	if len(entries) != 6 {
		t.Fatalf("len(CRMTools()) = %d, want 6", len(entries))
	}

	wantClass := map[string]tools.Class{
		"crm_lead_delete":     tools.ClassDestructive,
		"crm_leads_list":      tools.ClassRead,
		"ig_dm_flow_delete":   tools.ClassDestructive,
		"ig_dm_flow_list":     tools.ClassRead,
		"ig_dm_flow_set":      tools.ClassWrite,
		"ig_dm_flow_simulate": tools.ClassLocal,
	}

	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name)
		if e.Toolset != tools.ToolsetIGDM {
			t.Errorf("%s toolset = %q, want %q", e.Name, e.Toolset, tools.ToolsetIGDM)
		}
		if got, ok := wantClass[e.Name]; !ok || e.Class != got {
			t.Errorf("%s class = %q, want %q", e.Name, e.Class, got)
		}
		if e.Class == tools.ClassRead && !e.Annotations.ReadOnlyHint {
			t.Errorf("%s read tool missing ReadOnlyHint=true", e.Name)
		}
		if e.Class == tools.ClassDestructive && !e.Annotations.DestructiveHint {
			t.Errorf("%s destructive tool missing DestructiveHint=true", e.Name)
		}
		if e.Name == "ig_dm_flow_simulate" && (e.Annotations.ReadOnlyHint || e.Annotations.OpenWorldHint) {
			t.Errorf("ig_dm_flow_simulate annotations = %+v, want ReadOnlyHint=false OpenWorldHint=false", e.Annotations)
		}
		if e.InputSchema == nil || e.OutputSchema == nil {
			t.Errorf("%s missing input or output schema", e.Name)
		}
	}
	if !sort.StringsAreSorted(names) {
		t.Errorf("CRMTools() not in canonical lexicographical order: %v", names)
	}
}

func TestParseIGDMFlowSet_DefaultsAndValidation(t *testing.T) {
	raw := json.RawMessage(`{
		"name": "Guide Funnel",
		"trigger_kind": "comment_keyword",
		"trigger_config": {"media_id": "*", "match_mode": "word", "keywords": ["GUIDE"]},
		"entry_node_id": "n1",
		"dag_json": {
			"nodes": [
				{"id": "n1", "type": "send", "text": "Reply YES for the guide!"}
			]
		},
		"dry_run": true
	}`)
	args, err := tools.ParseIGDMFlowSet(raw)
	if err != nil {
		t.Fatalf("ParseIGDMFlowSet(valid object dag): %v", err)
	}
	if args.Enabled {
		t.Errorf("Enabled defaulted to true, want false")
	}
	if args.HourlyCap != crm.DefaultHourlyCap {
		t.Errorf("HourlyCap = %d, want %d", args.HourlyCap, crm.DefaultHourlyCap)
	}
	if !args.DryRun {
		t.Errorf("DryRun = false, want true")
	}

	// Also accepts JSON-encoded string for dag_json.
	rawStr := json.RawMessage(`{
		"name": "String DAG Funnel",
		"trigger_kind": "dm_keyword",
		"entry_node_id": "n1",
		"dag_json": "{\"nodes\":[{\"id\":\"n1\",\"type\":\"send\",\"text\":\"Hi\"}]}",
		"hourly_cap": 700,
		"enabled": true
	}`)
	argsStr, err := tools.ParseIGDMFlowSet(rawStr)
	if err != nil {
		t.Fatalf("ParseIGDMFlowSet(string dag): %v", err)
	}
	if !argsStr.Enabled || argsStr.HourlyCap != 700 {
		t.Errorf("argsStr = %+v", argsStr)
	}

	// Rejects hourly_cap > 700.
	badCap := json.RawMessage(`{
		"name": "Bad Cap",
		"trigger_kind": "dm_keyword",
		"entry_node_id": "n1",
		"dag_json": {"nodes":[{"id":"n1","type":"send","text":"Hi"}]},
		"hourly_cap": 701
	}`)
	if _, err := tools.ParseIGDMFlowSet(badCap); err == nil {
		t.Fatal("expected hourly_cap > 700 error")
	}

	// Rejects capture_email without consent_notice.
	badDAG := json.RawMessage(`{
		"name": "Missing Consent",
		"trigger_kind": "dm_keyword",
		"entry_node_id": "n1",
		"dag_json": {"nodes":[{"id":"n1","type":"capture_email","prompt":"Your email?"}]}
	}`)
	if _, err := tools.ParseIGDMFlowSet(badDAG); err == nil {
		t.Fatal("expected DAG consent_notice error")
	}

	// Rejects unknown fields.
	unknownField := json.RawMessage(`{
		"name": "Bad",
		"trigger_kind": "dm_keyword",
		"entry_node_id": "n1",
		"dag_json": {"nodes":[{"id":"n1","type":"send","text":"Hi"}]},
		"extra": 123
	}`)
	if _, err := tools.ParseIGDMFlowSet(unknownField); err == nil {
		t.Fatal("expected unknown field error")
	}
}

func TestParseCRMTools_SimulateDeleteAndLeads(t *testing.T) {
	simArgs, err := tools.ParseIGDMFlowSimulate(json.RawMessage(`{
		"trigger_kind": "dm_keyword",
		"entry_node_id": "n1",
		"dag_json": {"nodes":[{"id":"n1","type":"send","text":"Hello"}]},
		"events": [{"kind": "dm", "text": "hi", "offset_seconds": 5}]
	}`))
	if err != nil || simArgs.DAG == nil || len(simArgs.Events) != 1 {
		t.Fatalf("ParseIGDMFlowSimulate = (%+v, %v)", simArgs, err)
	}

	if _, err := tools.ParseIGDMFlowSimulate(json.RawMessage(`{"events":[]}`)); err == nil {
		t.Fatal("expected error when neither flow_id nor dag_json is set")
	}

	delFlow, err := tools.ParseIGDMFlowDelete(json.RawMessage(`{"flow_id":"flw_1","dry_run":true}`))
	if err != nil || delFlow.FlowID != "flw_1" || !delFlow.DryRun {
		t.Fatalf("ParseIGDMFlowDelete = (%+v, %v)", delFlow, err)
	}

	leads, err := tools.ParseCRMLeadsList(json.RawMessage(`{"tag":"vip","has_email":true,"include_email":true,"format":"csv","limit":100}`))
	if err != nil || leads.Format != "csv" || !leads.IncludeEmail || leads.Limit != 100 || leads.HasEmail == nil || !*leads.HasEmail {
		t.Fatalf("ParseCRMLeadsList = (%+v, %v)", leads, err)
	}
	if _, err := tools.ParseCRMLeadsList(json.RawMessage(`{"format":"xml"}`)); err == nil {
		t.Fatal("expected invalid format error")
	}

	delLead, err := tools.ParseCRMLeadDelete(json.RawMessage(`{"contact_id":"ctc_1"}`))
	if err != nil || delLead.ContactID != "ctc_1" {
		t.Fatalf("ParseCRMLeadDelete = (%+v, %v)", delLead, err)
	}
	if _, err := tools.ParseCRMLeadDelete(json.RawMessage(`{}`)); err == nil {
		t.Fatal("expected missing contact_id error")
	}
}

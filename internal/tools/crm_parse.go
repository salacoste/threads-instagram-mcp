package tools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/salacoste/threads-instagram-mcp/internal/crm"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

const (
	maxCRMFlowNameRunes = 120
	defaultCRMLeadLimit = 50
	maxCRMLeadLimit     = 200
)

// IGDMFlowSetArgs holds validated arguments for ig_dm_flow_set (FR-319).
type IGDMFlowSetArgs struct {
	Account       string
	FlowID        string
	Name          string
	TriggerKind   crm.TriggerKind
	TriggerConfig crm.TriggerConfig
	EntryNodeID   string
	DAG           crm.DAG
	HourlyCap     int
	Enabled       bool
	DryRun        bool
}

// ParseIGDMFlowSet validates raw JSON arguments for ig_dm_flow_set.
// Defaults enabled to false and hourly_cap to 200, and runs static crm.ValidateDAG.
func ParseIGDMFlowSet(raw json.RawMessage) (IGDMFlowSetArgs, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return IGDMFlowSetArgs{}, errs.InvalidArgument("name", "name, trigger_kind, entry_node_id, and dag_json are required")
	}

	var in struct {
		Account       string            `json:"account"`
		FlowID        string            `json:"flow_id"`
		Name          string            `json:"name"`
		TriggerKind   string            `json:"trigger_kind"`
		TriggerConfig crm.TriggerConfig `json:"trigger_config"`
		EntryNodeID   string            `json:"entry_node_id"`
		DAGJSON       json.RawMessage   `json:"dag_json"`
		HourlyCap     *int              `json:"hourly_cap"`
		Enabled       *bool             `json:"enabled"`
		DryRun        bool              `json:"dry_run"`
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return IGDMFlowSetArgs{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_dm_flow_set arguments: %v", err))
	}

	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > maxCRMFlowNameRunes {
		return IGDMFlowSetArgs{}, errs.InvalidArgument("name", fmt.Sprintf("name must be 1..%d characters", maxCRMFlowNameRunes))
	}

	triggerKind := crm.TriggerKind(strings.ToLower(strings.TrimSpace(in.TriggerKind)))
	if err := crm.ValidateTriggerKind(triggerKind); err != nil {
		return IGDMFlowSetArgs{}, err
	}

	entryNodeID := strings.TrimSpace(in.EntryNodeID)
	if entryNodeID == "" {
		return IGDMFlowSetArgs{}, errs.InvalidArgument("entry_node_id", "entry_node_id is required")
	}

	dag, err := decodeFlexibleDAG(in.DAGJSON)
	if err != nil {
		return IGDMFlowSetArgs{}, err
	}
	if err := crm.ValidateDAG(triggerKind, entryNodeID, dag); err != nil {
		return IGDMFlowSetArgs{}, err
	}

	hourlyCap := crm.DefaultHourlyCap
	if in.HourlyCap != nil {
		hourlyCap = *in.HourlyCap
	}
	if hourlyCap < 1 || hourlyCap > crm.MaxHourlyCap {
		return IGDMFlowSetArgs{}, errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("hourly_cap must be between 1 and %d", crm.MaxHourlyCap),
			errs.WithDetails{"field": "hourly_cap", "limit": crm.MaxHourlyCap, "actual": hourlyCap},
		)
	}

	// Safe default: newly created/updated flows default to enabled=false (FR-319).
	enabled := false
	if in.Enabled != nil {
		enabled = *in.Enabled
	}

	return IGDMFlowSetArgs{
		Account:       strings.TrimSpace(in.Account),
		FlowID:        strings.TrimSpace(in.FlowID),
		Name:          name,
		TriggerKind:   triggerKind,
		TriggerConfig: in.TriggerConfig,
		EntryNodeID:   entryNodeID,
		DAG:           dag,
		HourlyCap:     hourlyCap,
		Enabled:       enabled,
		DryRun:        in.DryRun,
	}, nil
}

func decodeFlexibleDAG(raw json.RawMessage) (crm.DAG, error) {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		return crm.DAG{}, errs.InvalidArgument("dag_json", "dag_json is required")
	}
	// Accept either an inline JSON object or a JSON-encoded string containing the DAG object.
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return crm.DAG{}, errs.InvalidArgument("dag_json", fmt.Sprintf("invalid dag_json string: %v", err))
		}
		b = bytes.TrimSpace([]byte(s))
	}
	var dag crm.DAG
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&dag); err != nil {
		return crm.DAG{}, errs.InvalidArgument("dag_json", fmt.Sprintf("invalid dag_json: %v", err))
	}
	return dag, nil
}

// IGDMFlowListArgs holds validated arguments for ig_dm_flow_list.
type IGDMFlowListArgs struct {
	Account string
}

// ParseIGDMFlowList validates raw JSON arguments for ig_dm_flow_list.
func ParseIGDMFlowList(raw json.RawMessage) (IGDMFlowListArgs, error) {
	var in struct {
		Account string `json:"account"`
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			return IGDMFlowListArgs{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_dm_flow_list arguments: %v", err))
		}
	}
	return IGDMFlowListArgs{Account: strings.TrimSpace(in.Account)}, nil
}

// IGDMFlowSimulateArgs holds validated arguments for ig_dm_flow_simulate.
type IGDMFlowSimulateArgs struct {
	FlowID        string
	TriggerKind   crm.TriggerKind
	TriggerConfig crm.TriggerConfig
	EntryNodeID   string
	DAG           *crm.DAG
	Events        []crm.SimulationEvent
}

// ParseIGDMFlowSimulate validates raw JSON arguments for ig_dm_flow_simulate.
// Caller must supply either flow_id or inline (trigger_kind + entry_node_id + dag_json).
func ParseIGDMFlowSimulate(raw json.RawMessage) (IGDMFlowSimulateArgs, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return IGDMFlowSimulateArgs{}, errs.InvalidArgument("arguments", "flow_id or inline dag_json is required")
	}

	var in struct {
		FlowID        string                `json:"flow_id"`
		TriggerKind   string                `json:"trigger_kind"`
		TriggerConfig crm.TriggerConfig     `json:"trigger_config"`
		EntryNodeID   string                `json:"entry_node_id"`
		DAGJSON       json.RawMessage       `json:"dag_json"`
		Events        []crm.SimulationEvent `json:"events"`
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return IGDMFlowSimulateArgs{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_dm_flow_simulate arguments: %v", err))
	}

	flowID := strings.TrimSpace(in.FlowID)
	hasDAG := len(bytes.TrimSpace(in.DAGJSON)) > 0 && !bytes.Equal(bytes.TrimSpace(in.DAGJSON), []byte("null"))
	if flowID == "" && !hasDAG {
		return IGDMFlowSimulateArgs{}, errs.InvalidArgument("flow_id", "either flow_id or inline (trigger_kind, entry_node_id, dag_json) is required")
	}

	out := IGDMFlowSimulateArgs{
		FlowID:        flowID,
		TriggerConfig: in.TriggerConfig,
		EntryNodeID:   strings.TrimSpace(in.EntryNodeID),
		Events:        in.Events,
	}
	if hasDAG {
		tk := crm.TriggerKind(strings.ToLower(strings.TrimSpace(in.TriggerKind)))
		if err := crm.ValidateTriggerKind(tk); err != nil {
			return IGDMFlowSimulateArgs{}, err
		}
		if out.EntryNodeID == "" {
			return IGDMFlowSimulateArgs{}, errs.InvalidArgument("entry_node_id", "entry_node_id is required when simulating inline dag_json")
		}
		dag, err := decodeFlexibleDAG(in.DAGJSON)
		if err != nil {
			return IGDMFlowSimulateArgs{}, err
		}
		if err := crm.ValidateDAG(tk, out.EntryNodeID, dag); err != nil {
			return IGDMFlowSimulateArgs{}, err
		}
		out.TriggerKind = tk
		out.DAG = &dag
	}

	for i, ev := range out.Events {
		switch strings.ToLower(strings.TrimSpace(ev.Kind)) {
		case "comment", "dm", "quick_reply", "postback", "resume":
		default:
			return IGDMFlowSimulateArgs{}, errs.InvalidArgument("events", fmt.Sprintf("events[%d].kind %q is invalid", i, ev.Kind))
		}
		if ev.OffsetSeconds < 0 {
			return IGDMFlowSimulateArgs{}, errs.InvalidArgument("events", fmt.Sprintf("events[%d].offset_seconds must be >= 0", i))
		}
	}

	return out, nil
}

// IGDMFlowDeleteArgs holds validated arguments for ig_dm_flow_delete.
type IGDMFlowDeleteArgs struct {
	FlowID string
	DryRun bool
}

// ParseIGDMFlowDelete validates raw JSON arguments for ig_dm_flow_delete.
func ParseIGDMFlowDelete(raw json.RawMessage) (IGDMFlowDeleteArgs, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return IGDMFlowDeleteArgs{}, errs.InvalidArgument("flow_id", "flow_id is required")
	}
	var in struct {
		FlowID string `json:"flow_id"`
		DryRun bool   `json:"dry_run"`
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return IGDMFlowDeleteArgs{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_dm_flow_delete arguments: %v", err))
	}
	fid := strings.TrimSpace(in.FlowID)
	if fid == "" {
		return IGDMFlowDeleteArgs{}, errs.InvalidArgument("flow_id", "flow_id is required")
	}
	return IGDMFlowDeleteArgs{FlowID: fid, DryRun: in.DryRun}, nil
}

// CRMLeadsListArgs holds validated arguments for crm_leads_list.
type CRMLeadsListArgs struct {
	Account      string
	Tag          string
	HasEmail     *bool
	ConsentOnly  bool
	IncludeEmail bool
	Limit        int
	Cursor       string
	Format       string // "json" | "csv"
}

// ParseCRMLeadsList validates raw JSON arguments for crm_leads_list.
func ParseCRMLeadsList(raw json.RawMessage) (CRMLeadsListArgs, error) {
	var in struct {
		Account      string `json:"account"`
		Tag          string `json:"tag"`
		HasEmail     *bool  `json:"has_email"`
		ConsentOnly  bool   `json:"consent_only"`
		IncludeEmail bool   `json:"include_email"`
		Limit        *int   `json:"limit"`
		Cursor       string `json:"cursor"`
		Format       string `json:"format"`
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			return CRMLeadsListArgs{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid crm_leads_list arguments: %v", err))
		}
	}

	limit := defaultCRMLeadLimit
	if in.Limit != nil {
		limit = *in.Limit
	}
	if limit < 1 || limit > maxCRMLeadLimit {
		return CRMLeadsListArgs{}, errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("limit must be between 1 and %d", maxCRMLeadLimit),
			errs.WithDetails{"field": "limit", "limit": maxCRMLeadLimit, "actual": limit},
		)
	}

	format := strings.ToLower(strings.TrimSpace(in.Format))
	if format == "" {
		format = "json"
	}
	if format != "json" && format != "csv" {
		return CRMLeadsListArgs{}, errs.InvalidArgument("format", "format must be json or csv")
	}

	return CRMLeadsListArgs{
		Account:      strings.TrimSpace(in.Account),
		Tag:          strings.TrimSpace(in.Tag),
		HasEmail:     in.HasEmail,
		ConsentOnly:  in.ConsentOnly,
		IncludeEmail: in.IncludeEmail,
		Limit:        limit,
		Cursor:       strings.TrimSpace(in.Cursor),
		Format:       format,
	}, nil
}

// CRMLeadDeleteArgs holds validated arguments for crm_lead_delete.
type CRMLeadDeleteArgs struct {
	ContactID string
	DryRun    bool
}

// ParseCRMLeadDelete validates raw JSON arguments for crm_lead_delete.
func ParseCRMLeadDelete(raw json.RawMessage) (CRMLeadDeleteArgs, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return CRMLeadDeleteArgs{}, errs.InvalidArgument("contact_id", "contact_id is required")
	}
	var in struct {
		ContactID string `json:"contact_id"`
		DryRun    bool   `json:"dry_run"`
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return CRMLeadDeleteArgs{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid crm_lead_delete arguments: %v", err))
	}
	cid := strings.TrimSpace(in.ContactID)
	if cid == "" {
		return CRMLeadDeleteArgs{}, errs.InvalidArgument("contact_id", "contact_id is required")
	}
	return CRMLeadDeleteArgs{ContactID: cid, DryRun: in.DryRun}, nil
}

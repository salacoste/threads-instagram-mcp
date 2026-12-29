package templates_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/crm"
)

type flowTemplateBlueprint struct {
	ID            string            `json:"id"`
	Title         string            `json:"title"`
	Description   string            `json:"description"`
	TriggerKind   crm.TriggerKind   `json:"trigger_kind"`
	TriggerConfig crm.TriggerConfig `json:"trigger_config"`
	HourlyCap     int               `json:"hourly_cap"`
	EntryNodeID   string            `json:"entry_node_id"`
	DAG           crm.DAG           `json:"dag"`
}

func loadTemplatesFromMJS(t *testing.T) []flowTemplateBlueprint {
	t.Helper()
	raw, err := os.ReadFile("flow_templates.mjs")
	if err != nil {
		t.Fatalf("read flow_templates.mjs: %v", err)
	}
	src := string(raw)
	const startMarker = "/*FLOW_TEMPLATES_JSON_START*/"
	const endMarker = "/*FLOW_TEMPLATES_JSON_END*/"
	startIdx := strings.Index(src, startMarker)
	endIdx := strings.Index(src, endMarker)
	if startIdx < 0 || endIdx <= startIdx {
		t.Fatalf("flow_templates.mjs missing JSON template markers")
	}
	jsonPayload := strings.TrimSpace(src[startIdx+len(startMarker) : endIdx])

	var templates []flowTemplateBlueprint
	if err := json.Unmarshal([]byte(jsonPayload), &templates); err != nil {
		t.Fatalf("unmarshal FLOW_TEMPLATES JSON: %v", err)
	}
	return templates
}

func TestFlowTemplates_AllPassValidateDAG(t *testing.T) {
	templates := loadTemplatesFromMJS(t)
	if len(templates) != 3 {
		t.Fatalf("expected exactly 3 built-in flow templates, got %d", len(templates))
	}

	byID := make(map[string]flowTemplateBlueprint, len(templates))
	for _, tpl := range templates {
		if tpl.ID == "" || tpl.Title == "" {
			t.Fatalf("template missing id or title: %+v", tpl)
		}
		if err := crm.ValidateDAG(tpl.TriggerKind, tpl.EntryNodeID, tpl.DAG); err != nil {
			t.Errorf("template %q failed crm.ValidateDAG: %v", tpl.ID, err)
		}
		if tpl.HourlyCap < 1 || tpl.HourlyCap > crm.MaxHourlyCap {
			t.Errorf("template %q hourly_cap = %d out of range", tpl.ID, tpl.HourlyCap)
		}
		byID[tpl.ID] = tpl
	}

	// 1. Lead Magnet: capture_email with consent + n8n webhook.
	lm, ok := byID["lead_magnet"]
	if !ok {
		t.Fatalf("missing lead_magnet template")
	}
	var hasEmail, hasN8N bool
	for _, n := range lm.DAG.Nodes {
		if n.Type == crm.NodeCaptureEmail && strings.TrimSpace(n.ConsentNotice) != "" {
			hasEmail = true
		}
		if n.Type == crm.NodeWebhookEmit && n.Preset == crm.PresetN8N {
			hasN8N = true
		}
	}
	if !hasEmail || !hasN8N {
		t.Errorf("lead_magnet missing expected nodes: hasEmail=%v hasN8N=%v", hasEmail, hasN8N)
	}

	// 2. Interactive Quiz: 3-way quick_reply_wait + hubspot webhook.
	quiz, ok := byID["interactive_quiz"]
	if !ok {
		t.Fatalf("missing interactive_quiz template")
	}
	var has3WayQR, hasHubSpot bool
	for _, n := range quiz.DAG.Nodes {
		if n.Type == crm.NodeQuickReplyWait && len(n.Buttons) == 3 {
			has3WayQR = true
		}
		if n.Type == crm.NodeWebhookEmit && n.Preset == crm.PresetHubSpot {
			hasHubSpot = true
		}
	}
	if !has3WayQR || !hasHubSpot {
		t.Errorf("interactive_quiz missing expected nodes: has3WayQR=%v hasHubSpot=%v", has3WayQR, hasHubSpot)
	}

	// 3. VIP Support / High-Ticket Intake: terminal handoff_human.
	vip, ok := byID["vip_support"]
	if !ok {
		t.Fatalf("missing vip_support template")
	}
	var hasHandoff bool
	for _, n := range vip.DAG.Nodes {
		if n.Type == crm.NodeHandoffHuman {
			hasHandoff = true
		}
	}
	if !hasHandoff {
		t.Errorf("vip_support missing handoff_human node")
	}
}

package mcp_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/crm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

func TestMCP_Wave11_CRMFlows_DoubleOptIn_Simulate_CRUD_And_DestructiveGDPR(t *testing.T) {
	crmToolNames := []string{
		"crm_lead_delete",
		"crm_leads_list",
		"ig_dm_flow_delete",
		"ig_dm_flow_list",
		"ig_dm_flow_set",
		"ig_dm_flow_simulate",
	}

	t.Run("absent_without_double_opt_in", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			opts []serverOpt
		}{
			{
				name: "default_flags_off",
				opts: []serverOpt{withWave2(), withMetafakeSeed("ig-dm-user-wrote-1h-ago"), withToolsets("ops")},
			},
			{
				name: "only_ig_dm_without_autodm",
				opts: []serverOpt{withWave2(), withMetafakeSeed("ig-dm-user-wrote-1h-ago"), withToolsets("ops"), withEnableIGDM()},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ts := newServer(t, tc.opts...)
				c := connect(t, ts, eraModern, tpStdio)
				listed := c.listNames()
				for _, name := range crmToolNames {
					if slices.Contains(listed, name) {
						t.Errorf("%s unexpectedly exposed in tools/list for %s", name, tc.name)
					}
					res := c.call(name, map[string]any{})
					if !res.IsError {
						t.Errorf("%s succeeded without double opt-in (%s)", name, tc.name)
						continue
					}
					if errObj, _ := structured(t, res)["error"].(map[string]any); errObj["kind"] != "tool_disabled" {
						t.Errorf("%s error.kind = %v, want tool_disabled", name, errObj["kind"])
					}
				}
			})
		}
	})

	t.Run("double_opt_in_simulate_set_list_leads_gdpr_delete_and_flow_delete", func(t *testing.T) {
		ts := newServer(t,
			withWave2(),
			withMetafakeSeed("ig-dm-user-wrote-1h-ago"),
			withToolsets("ops", "ig.read"),
			withEnableIGDM(),
			withEnableIGAutoDM(),
			withToolCode(true),
		)
		acct := seedIGAccountDirect(t, ts,
			metafake.IGBusinessAccountID,
			metafake.IGUnifiedUsername,
			domain.AuthUnified,
			metafake.IGUnifiedToken,
			fullIGMessagingScopes(),
		)

		c := connect(t, ts, eraModern, tpHTTPStateless, withManualRoundTrips(), withFormCapability())
		listed := c.listNames()
		for _, name := range crmToolNames {
			if !slices.Contains(listed, name) {
				t.Fatalf("tools/list missing %q with --enable-ig-dm --enable-ig-autodm", name)
			}
		}

		// 1. ig_dm_flow_simulate: pure dry-run trace with 0 external calls.
		dag := map[string]any{
			"nodes": []map[string]any{
				{
					"id":           "n1",
					"type":         "send",
					"text":         "Hey! Reply READY to grab the guide.",
					"next_node_id": "n2",
				},
				{
					"id":   "n2",
					"type": "quick_reply_wait",
					"text": "Tap below to confirm:",
					"buttons": []map[string]any{
						{"title": "Yes", "payload": "tim_qr:yes", "next_node_id": "n3"},
					},
				},
				{
					"id":             "n3",
					"type":           "capture_email",
					"prompt":         "What is your email?",
					"consent_notice": "By replying with your email, you consent to receive updates.",
					"next_node_id":   "n4",
				},
				{
					"id":           "n4",
					"type":         "tag",
					"action":       "add",
					"tags":         []string{"vip-guide"},
					"next_node_id": "n5",
				},
				{
					"id":     "n5",
					"type":   "webhook_emit",
					"url":    "https://hooks.example.com/crm",
					"preset": "n8n",
				},
			},
		}

		simRes := c.call("ig_dm_flow_simulate", map[string]any{
			"trigger_kind": "comment_keyword",
			"trigger_config": map[string]any{
				"media_id":   "*",
				"match_mode": "contains",
				"keywords":   []string{"GUIDE"},
			},
			"entry_node_id": "n1",
			"dag_json":      dag,
			"events": []map[string]any{
				{"kind": "comment", "text": "Send me the GUIDE please", "media_id": "m_1", "offset_seconds": 0},
				{"kind": "dm", "text": "READY", "offset_seconds": 30},
				{"kind": "quick_reply", "quick_reply_payload": "tim_qr:yes", "offset_seconds": 60},
				{"kind": "dm", "text": "lead.user@example.com", "offset_seconds": 90},
			},
		})
		if simRes.IsError {
			t.Fatalf("ig_dm_flow_simulate failed: %+v", simRes.StructuredContent)
		}
		simBody := structured(t, simRes)
		if valid, _ := simBody["valid"].(bool); !valid {
			t.Fatalf("simulate valid = %v, want true (%+v)", simBody["valid"], simBody)
		}
		if simBody["final_status"] != "completed" {
			t.Errorf("simulate final_status = %v, want completed", simBody["final_status"])
		}
		if consent, _ := simBody["consent_recorded"].(bool); !consent {
			t.Errorf("simulate consent_recorded = %v, want true", simBody["consent_recorded"])
		}
		if masked, _ := simBody["captured_email_masked"].(string); masked == "" || strings.Contains(masked, "lead.user@example.com") {
			t.Errorf("simulate captured_email_masked = %q, want non-empty masked email", masked)
		}
		if calls := ts.mf.Inspect().Calls(); len(calls) != 0 {
			t.Fatalf("ig_dm_flow_simulate made %d external Meta calls, want 0", len(calls))
		}

		// 2. ig_dm_flow_set (MRTR confirm) -> ig_dm_flow_list.
		_, setRes := mrtrApprove(t, c, "ig_dm_flow_set", map[string]any{
			"account":      metafake.IGUnifiedUsername,
			"name":         "Guide Lead Capture",
			"trigger_kind": "comment_keyword",
			"trigger_config": map[string]any{
				"media_id":   "*",
				"match_mode": "contains",
				"keywords":   []string{"GUIDE"},
			},
			"entry_node_id": "n1",
			"dag_json":      dag,
			"hourly_cap":    200,
		})
		if setRes.IsError {
			t.Fatalf("ig_dm_flow_set failed: %+v", setRes.StructuredContent)
		}
		setBody := structured(t, setRes)
		if setBody["phase"] != "COMMITTED" {
			t.Fatalf("ig_dm_flow_set phase = %v, want COMMITTED", setBody["phase"])
		}
		flowObj, _ := setBody["flow"].(map[string]any)
		flowID, _ := flowObj["id"].(string)
		if flowID == "" {
			t.Fatalf("missing flow.id in %+v", setBody)
		}

		listRes := c.call("ig_dm_flow_list", map[string]any{"account": metafake.IGUnifiedUsername})
		if listRes.IsError {
			t.Fatalf("ig_dm_flow_list failed: %+v", listRes.StructuredContent)
		}
		flows, _ := structured(t, listRes)["flows"].([]any)
		if len(flows) != 1 {
			t.Fatalf("ig_dm_flow_list len = %d, want 1", len(flows))
		}

		// 3. Seed an encrypted CRM lead & verify crm_leads_list (masked JSON + formula-safe CSV).
		const secretLeadEmail = "gdpr.lead.secret@example.com"
		contact, err := ts.crmStore.UpsertContact(context.Background(), crm.ContactUpsert{
			PrincipalID:   "local",
			AccountID:     acct.ID,
			IGSID:         "igsid_lead_42",
			Username:      "=cmd|' /C calc'!A0",
			Email:         secretLeadEmail,
			ConsentAt:     ts.clk.Now().UTC(),
			ConsentSource: "dm_flow",
			ConsentFlowID: flowID,
		})
		if err != nil {
			t.Fatalf("UpsertContact: %v", err)
		}
		if err := ts.crmStore.AddContactTag(context.Background(), "local", contact.ID, "vip-guide"); err != nil {
			t.Fatalf("AddContactTag: %v", err)
		}

		leadsRes := c.call("crm_leads_list", map[string]any{
			"account":      metafake.IGUnifiedUsername,
			"tag":          "vip-guide",
			"consent_only": true,
		})
		if leadsRes.IsError {
			t.Fatalf("crm_leads_list failed: %+v", leadsRes.StructuredContent)
		}
		leadsBytes, _ := json.Marshal(leadsRes.StructuredContent)
		if strings.Contains(string(leadsBytes), secretLeadEmail) {
			t.Fatalf("crm_leads_list leaked plaintext email when include_email=false: %s", string(leadsBytes))
		}
		if cnt, _ := structured(t, leadsRes)["count"].(float64); cnt != 1 {
			t.Fatalf("crm_leads_list count = %v, want 1", cnt)
		}

		// CSV export neutralizes leading '=' formula injection.
		csvRes := c.call("crm_leads_list", map[string]any{
			"account": metafake.IGUnifiedUsername,
			"format":  "csv",
		})
		if csvRes.IsError {
			t.Fatalf("crm_leads_list(csv) failed: %+v", csvRes.StructuredContent)
		}
		csvText, _ := structured(t, csvRes)["csv"].(string)
		if !strings.Contains(csvText, "'=cmd|") {
			t.Errorf("csv did not neutralize formula cell: %q", csvText)
		}

		// 4. ClassDestructive enforcement: crm_lead_delete & ig_dm_flow_delete FORBID tool_code and SourceScheduled.
		cNoForm := connect(t, ts, eraModern, tpStdio)
		for _, destCall := range []struct {
			tool string
			args map[string]any
		}{
			{"crm_lead_delete", map[string]any{"contact_id": contact.ID}},
			{"ig_dm_flow_delete", map[string]any{"flow_id": flowID}},
		} {
			denied := cNoForm.call(destCall.tool, destCall.args)
			if !denied.IsError {
				t.Fatalf("%s succeeded without interactive human form (tool_code must be forbidden!)", destCall.tool)
			}
			if errObj, _ := structured(t, denied)["error"].(map[string]any); errObj["kind"] != "confirmation_denied" {
				t.Errorf("%s error.kind = %v, want confirmation_denied", destCall.tool, errObj["kind"])
			}
		}

		// Verify confirm.Gate directly rejects SourceScheduled for ClassDestructive.
		gate := confirm.NewGate([]byte("0123456789abcdef0123456789abcdef"))
		schedDec := gate.Decide(confirm.GateInput{
			Class:           confirm.ClassDestructive,
			Caps:            confirm.Caps{MRTRForm: true},
			Era:             confirm.EraModern,
			Transport:       confirm.TransportStdio,
			Mode:            confirm.ModeLocal,
			ToolCodeEnabled: true,
			Source:          confirm.SourceScheduled,
			Op:              confirm.OpMeta{ID: "op_sched_del", Digest: "sha256:abc", Principal: "local", Preview: "delete"},
			Now:             ts.clk.Now(),
		})
		if _, isDeny := schedDec.(confirm.Deny); !isDeny {
			t.Fatalf("Gate.Decide(ClassDestructive, SourceScheduled) = %T, want confirm.Deny", schedDec)
		}

		// 5. MRTR human confirmation succeeds for crm_lead_delete (GDPR erasure).
		_, eraseRes := mrtrApprove(t, c, "crm_lead_delete", map[string]any{"contact_id": contact.ID})
		if eraseRes.IsError {
			t.Fatalf("crm_lead_delete failed: %+v", eraseRes.StructuredContent)
		}
		eraseBody := structured(t, eraseRes)
		if eraseBody["phase"] != "COMMITTED" || eraseBody["erased_at"] == "" {
			t.Fatalf("unexpected crm_lead_delete response: %+v", eraseBody)
		}
		afterLeads := c.call("crm_leads_list", map[string]any{"account": metafake.IGUnifiedUsername})
		if cnt, _ := structured(t, afterLeads)["count"].(float64); cnt != 0 {
			t.Fatalf("crm_leads_list after GDPR erasure count = %v, want 0", cnt)
		}

		// 6. MRTR human confirmation succeeds for ig_dm_flow_delete.
		_, delFlowRes := mrtrApprove(t, c, "ig_dm_flow_delete", map[string]any{"flow_id": flowID})
		if delFlowRes.IsError {
			t.Fatalf("ig_dm_flow_delete failed: %+v", delFlowRes.StructuredContent)
		}
		delBody := structured(t, delFlowRes)
		if delBody["phase"] != "COMMITTED" || delBody["deleted"] != true {
			t.Fatalf("unexpected ig_dm_flow_delete response: %+v", delBody)
		}
		afterFlows := c.call("ig_dm_flow_list", map[string]any{"account": metafake.IGUnifiedUsername})
		if remaining, _ := structured(t, afterFlows)["flows"].([]any); len(remaining) != 0 {
			t.Fatalf("ig_dm_flow_list after delete len = %d, want 0", len(remaining))
		}
	})
}

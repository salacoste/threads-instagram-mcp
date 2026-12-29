package crm_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/crm"
)

func sampleLeadCaptureDAG() crm.DAG {
	return crm.DAG{
		Nodes: []crm.Node{
			{
				ID:         "n_entry",
				Type:       crm.NodeSend,
				Text:       "Hey! Reply YES and I'll send you the free guide.",
				NextNodeID: "n_qr",
			},
			{
				ID:   "n_qr",
				Type: crm.NodeQuickReplyWait,
				Text: "Have you followed our page?",
				Buttons: []crm.QuickReplyButton{
					{Title: "I followed!", Payload: "tim_qr:flw1:n_qr:followed", NextNodeID: "n_email"},
					{Title: "Talk to human", Payload: "tim_qr:flw1:n_qr:human", NextNodeID: "n_handoff"},
				},
				MaxRetries:     2,
				FallbackNodeID: "n_handoff",
			},
			{
				ID:            "n_email",
				Type:          crm.NodeCaptureEmail,
				Prompt:        "Drop your best email to receive the PDF:",
				ConsentNotice: "By replying with your email, you agree to receive the guide and occasional updates.",
				RetryPrompt:   "That didn't look like an email. Please send name@domain.com.",
				MaxRetries:    2,
				NextNodeID:    "n_tag",
			},
			{
				ID:         "n_tag",
				Type:       crm.NodeTag,
				Action:     "add",
				Tags:       []string{"lead-magnet", "guide-2026"},
				NextNodeID: "n_webhook",
			},
			{
				ID:             "n_webhook",
				Type:           crm.NodeWebhookEmit,
				URL:            "https://hooks.example.com/crm/lead",
				Preset:         crm.PresetN8N,
				SecretVaultKey: "crm:webhook:n8n",
				CustomFields:   map[string]string{"campaign": "reels_guide"},
				NextNodeID:     "n_done",
			},
			{
				ID:   "n_done",
				Type: crm.NodeSend,
				Text: "All set! Check your inbox for the guide.",
			},
			{
				ID:      "n_handoff",
				Type:    crm.NodeHandoffHuman,
				Reason:  "User requested human support",
				Message: "Routing you to our team now!",
			},
		},
	}
}

func TestValidateDAG_ValidAndErrors(t *testing.T) {
	if err := crm.ValidateDAG(crm.TriggerCommentKeyword, "n_entry", sampleLeadCaptureDAG()); err != nil {
		t.Fatalf("ValidateDAG(valid) = %v", err)
	}

	t.Run("reject-cycle", func(t *testing.T) {
		dag := crm.DAG{
			Nodes: []crm.Node{
				{ID: "a", Type: crm.NodeSend, Text: "hi", NextNodeID: "b"},
				{ID: "b", Type: crm.NodeSend, Text: "loop", NextNodeID: "a"},
			},
		}
		if err := crm.ValidateDAG(crm.TriggerDMKeyword, "a", dag); err == nil {
			t.Fatal("expected cycle rejection, got nil")
		}
	})

	t.Run("reject-cumulative-delay-over-23h", func(t *testing.T) {
		dag := crm.DAG{
			Nodes: []crm.Node{
				{ID: "d1", Type: crm.NodeDelayInWindow, DelaySeconds: 12 * 3600, NextNodeID: "d2"},
				{ID: "d2", Type: crm.NodeDelayInWindow, DelaySeconds: 12 * 3600, NextNodeID: "s1"},
				{ID: "s1", Type: crm.NodeSend, Text: "too late"},
			},
		}
		if err := crm.ValidateDAG(crm.TriggerDMKeyword, "d1", dag); err == nil {
			t.Fatal("expected >23h cumulative delay rejection, got nil")
		}
	})

	t.Run("reject-missing-consent-notice", func(t *testing.T) {
		dag := crm.DAG{
			Nodes: []crm.Node{
				{ID: "e1", Type: crm.NodeCaptureEmail, Prompt: "Email?"},
			},
		}
		if err := crm.ValidateDAG(crm.TriggerDMKeyword, "e1", dag); err == nil {
			t.Fatal("expected missing consent_notice rejection, got nil")
		}
	})

	t.Run("reject-http-webhook", func(t *testing.T) {
		dag := crm.DAG{
			Nodes: []crm.Node{
				{ID: "w1", Type: crm.NodeWebhookEmit, URL: "http://hooks.example.com/in"},
			},
		}
		if err := crm.ValidateDAG(crm.TriggerDMKeyword, "w1", dag); err == nil {
			t.Fatal("expected http:// webhook rejection, got nil")
		}
	})

	t.Run("reject-comment-trigger-non-send-entry", func(t *testing.T) {
		dag := crm.DAG{
			Nodes: []crm.Node{
				{
					ID:   "qr1",
					Type: crm.NodeQuickReplyWait,
					Text: "Pick one",
					Buttons: []crm.QuickReplyButton{
						{Title: "A", Payload: "tim_qr:f:qr1:a"},
					},
				},
			},
		}
		if err := crm.ValidateDAG(crm.TriggerCommentKeyword, "qr1", dag); err == nil {
			t.Fatal("expected comment_keyword non-send entry rejection, got nil")
		}
	})

	t.Run("reject-quick-reply-limits", func(t *testing.T) {
		var tooMany []crm.QuickReplyButton
		for i := 0; i < 14; i++ {
			tooMany = append(tooMany, crm.QuickReplyButton{
				Title:   fmt.Sprintf("Opt %d", i),
				Payload: fmt.Sprintf("tim_qr:f:qr:%d", i),
			})
		}
		dag := crm.DAG{Nodes: []crm.Node{{ID: "qr", Type: crm.NodeQuickReplyWait, Text: "choose", Buttons: tooMany}}}
		if err := crm.ValidateDAG(crm.TriggerDMKeyword, "qr", dag); err == nil {
			t.Fatal("expected >13 buttons rejection, got nil")
		}

		badTitle := crm.DAG{Nodes: []crm.Node{{
			ID:      "qr",
			Type:    crm.NodeQuickReplyWait,
			Text:    "choose",
			Buttons: []crm.QuickReplyButton{{Title: "123456789012345678901", Payload: "tim_qr:f:qr:a"}},
		}}}
		if err := crm.ValidateDAG(crm.TriggerDMKeyword, "qr", badTitle); err == nil {
			t.Fatal("expected >20 rune button title rejection, got nil")
		}

		badPayload := crm.DAG{Nodes: []crm.Node{{
			ID:      "qr",
			Type:    crm.NodeQuickReplyWait,
			Text:    "choose",
			Buttons: []crm.QuickReplyButton{{Title: "Yes", Payload: "bad_prefix"}},
		}}}
		if err := crm.ValidateDAG(crm.TriggerDMKeyword, "qr", badPayload); err == nil {
			t.Fatal("expected missing tim_qr: prefix rejection, got nil")
		}
	})

	t.Run("reject-over-50-nodes", func(t *testing.T) {
		nodes := make([]crm.Node, 51)
		for i := 0; i < 51; i++ {
			next := ""
			if i < 50 {
				next = fmt.Sprintf("n%d", i+1)
			}
			nodes[i] = crm.Node{ID: fmt.Sprintf("n%d", i), Type: crm.NodeSend, Text: "ok", NextNodeID: next}
		}
		if err := crm.ValidateDAG(crm.TriggerDMKeyword, "n0", crm.DAG{Nodes: nodes}); err == nil {
			t.Fatal("expected >50 nodes rejection, got nil")
		}
	})
}

func TestSimulateFlow_FullLeadCaptureAndPresets(t *testing.T) {
	flow := crm.Flow{
		ID:          "flw_sim_1",
		AccountID:   "acct_1",
		Name:        "Guide Lead Magnet",
		TriggerKind: crm.TriggerCommentKeyword,
		TriggerConfig: crm.TriggerConfig{
			MediaID:   "*",
			MatchMode: "word",
			Keywords:  []string{"GUIDE"},
		},
		EntryNodeID:    "n_entry",
		CurrentVersion: 1,
	}

	events := []crm.SimulationEvent{
		{Kind: "comment", Text: "Send me the GUIDE please!", OffsetSeconds: 0},
		{Kind: "dm", Text: "YES", OffsetSeconds: 60},
		{Kind: "quick_reply", QuickReplyPayload: "tim_qr:flw1:n_qr:followed", OffsetSeconds: 120},
		{Kind: "dm", Text: "not-an-email", OffsetSeconds: 180},
		{Kind: "dm", Text: "Creator.Lead@Example.COM", OffsetSeconds: 240},
	}

	res, err := crm.SimulateFlow(flow, sampleLeadCaptureDAG(), events, time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("SimulateFlow: %v", err)
	}
	if !res.Valid {
		t.Fatalf("expected Valid=true")
	}
	if res.FinalStatus != crm.SessionCompleted {
		t.Fatalf("FinalStatus = %q, want %q", res.FinalStatus, crm.SessionCompleted)
	}
	if res.CapturedEmailMasked != "c***@example.com" {
		t.Errorf("CapturedEmailMasked = %q, want c***@example.com", res.CapturedEmailMasked)
	}
	if !res.ConsentRecorded {
		t.Errorf("ConsentRecorded = false, want true")
	}
	if len(res.Tags) != 2 || res.Tags[0] != "guide-2026" || res.Tags[1] != "lead-magnet" {
		t.Errorf("Tags = %v, want [guide-2026 lead-magnet]", res.Tags)
	}
	if len(res.WebhookPayloads) != 1 {
		t.Fatalf("len(WebhookPayloads) = %d, want 1", len(res.WebhookPayloads))
	}
	if res.WebhookPayloads[0].Preset != crm.PresetN8N {
		t.Errorf("webhook preset = %q, want n8n", res.WebhookPayloads[0].Preset)
	}
	if !strings.Contains(string(res.WebhookPayloads[0].Payload), "crm.lead_captured") {
		t.Errorf("unexpected n8n payload: %s", string(res.WebhookPayloads[0].Payload))
	}

	// Verify all 4 turnkey presets render valid JSON.
	for _, preset := range []string{crm.PresetN8N, crm.PresetMake, crm.PresetHubSpot, crm.PresetGoogleSheets} {
		raw, err := crm.RenderWebhookPayload(preset, crm.WebhookEventInput{
			EventID:       "ev_1",
			OccurredAt:    time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC),
			AccountID:     "acct_1",
			FlowID:        "flw_1",
			ContactID:     "ctc_1",
			IGSID:         "igsid_1",
			Username:      "alice",
			Email:         "alice@example.com",
			Tags:          []string{"vip"},
			ConsentAt:     "2026-12-01T12:00:00Z",
			ConsentSource: "dm_flow",
		})
		if err != nil {
			t.Fatalf("RenderWebhookPayload(%s): %v", preset, err)
		}
		var obj map[string]any
		if err := json.Unmarshal(raw, &obj); err != nil {
			t.Fatalf("preset %s produced invalid json: %v", preset, err)
		}
	}
}

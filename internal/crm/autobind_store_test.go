package crm_test

import (
	"context"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/crm"
	"github.com/salacoste/threads-instagram-mcp/internal/publish"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// Compile-time check that *crm.AutoBinder satisfies publish.OnPublishedHook.
var _ publish.OnPublishedHook = (*crm.AutoBinder)(nil)

func TestAutoBinder_ScheduledPublishBindsMediaIDAndEnablesFlow(t *testing.T) {
	ctx := context.Background()
	tdb := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	env := newTestEnvelope()
	auditLog := audit.NewLog(tdb.DB, audit.WithClock(clk))
	st := crm.NewStore(tdb.DB, crm.WithClock(clk), crm.WithEnvelope(env), crm.WithAudit(auditLog))

	// Create a pre-confirmed DM flow attached to scheduled Reel op_sched_reel_1 via pending_op_id.
	flow, err := st.UpsertFlow(ctx, crm.Flow{
		PrincipalID: "prn_creator",
		AccountID:   "acc_ig_1",
		Name:        "Reel Lead Magnet",
		TriggerKind: crm.TriggerCommentKeyword,
		TriggerConfig: crm.TriggerConfig{
			MediaID:   "",
			MatchMode: "word",
			Keywords:  []string{"GUIDE"},
		},
		EntryNodeID: "n_entry",
		HourlyCap:   200,
		Enabled:     false,
		PendingOpID: "op_sched_reel_1",
	}, sampleLeadCaptureDAG())
	if err != nil {
		t.Fatalf("UpsertFlow: %v", err)
	}
	if flow.Enabled || flow.PendingOpID != "op_sched_reel_1" {
		t.Fatalf("expected disabled pending flow, got %+v", flow)
	}

	var emitted []crm.AutoBindEvent
	var emittedTypes []string
	binder := crm.NewAutoBinder(st, crm.AutoBindConfig{
		EnableIGDM:     true,
		EnableIGAutoDM: true,
		OnBound: func(principalID, eventType string, data any) {
			emittedTypes = append(emittedTypes, eventType)
			if ev, ok := data.(crm.AutoBindEvent); ok {
				emitted = append(emitted, ev)
			}
		},
	})

	// Advance fake clock to scheduled publish time and fire hook.
	clk.Advance(2 * time.Hour)
	if err := binder.OnOperationPublished(ctx, "prn_creator", "op_sched_reel_1", "ig_media_987654"); err != nil {
		t.Fatalf("OnOperationPublished: %v", err)
	}

	// Verify flow is now bound to minted media_id, pending_op_id cleared, and enabled=true.
	got, _, err := st.GetFlow(ctx, "prn_creator", flow.ID)
	if err != nil {
		t.Fatalf("GetFlow: %v", err)
	}
	if !got.Enabled {
		t.Fatalf("expected flow to be enabled after autobind")
	}
	if got.PendingOpID != "" {
		t.Fatalf("expected pending_op_id cleared, got %q", got.PendingOpID)
	}
	if got.TriggerConfig.MediaID != "ig_media_987654" {
		t.Fatalf("TriggerConfig.MediaID = %q, want ig_media_987654", got.TriggerConfig.MediaID)
	}
	if len(got.TriggerConfig.Keywords) != 1 || got.TriggerConfig.Keywords[0] != "GUIDE" {
		t.Fatalf("expected existing trigger keywords preserved, got %+v", got.TriggerConfig)
	}
	if len(emitted) != 1 || emittedTypes[0] != crm.EventFlowAutobound {
		t.Fatalf("expected 1 flow.autobound SSE event, got types=%v events=%+v", emittedTypes, emitted)
	}
	if emitted[0].FlowID != flow.ID || emitted[0].MediaID != "ig_media_987654" || !emitted[0].Enabled {
		t.Fatalf("unexpected SSE event payload: %+v", emitted[0])
	}

	// Replay is strictly idempotent: zero additional SSE events and state unchanged.
	if err := binder.OnOperationPublished(ctx, "prn_creator", "op_sched_reel_1", "ig_media_987654"); err != nil {
		t.Fatalf("replay OnOperationPublished: %v", err)
	}
	if len(emitted) != 1 {
		t.Fatalf("expected idempotent replay with 0 new SSE events, got %d total", len(emitted))
	}
}

func TestAutoBinder_ReadOnlyDoubleOptInAndNonMatchingOpAreNoOps(t *testing.T) {
	ctx := context.Background()
	tdb := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	env := newTestEnvelope()
	st := crm.NewStore(tdb.DB, crm.WithClock(clk), crm.WithEnvelope(env))

	flow, err := st.UpsertFlow(ctx, crm.Flow{
		PrincipalID: "prn_creator",
		AccountID:   "acc_ig_1",
		Name:        "Pending Flow",
		TriggerKind: crm.TriggerCommentKeyword,
		TriggerConfig: crm.TriggerConfig{
			MatchMode: "word",
			Keywords:  []string{"QUIZ"},
		},
		EntryNodeID: "n_entry",
		Enabled:     false,
		PendingOpID: "op_target",
	}, sampleLeadCaptureDAG())
	if err != nil {
		t.Fatalf("UpsertFlow: %v", err)
	}

	sseCalls := 0
	onBound := func(string, string, any) { sseCalls++ }

	// 1. --readonly skips auto-binding.
	roBinder := crm.NewAutoBinder(st, crm.AutoBindConfig{
		ReadOnly:       true,
		EnableIGDM:     true,
		EnableIGAutoDM: true,
		OnBound:        onBound,
	})
	if err := roBinder.OnOperationPublished(ctx, "prn_creator", "op_target", "ig_media_1"); err != nil {
		t.Fatalf("readonly OnOperationPublished: %v", err)
	}

	// 2. Missing double opt-in skips auto-binding.
	noAutoDMBinder := crm.NewAutoBinder(st, crm.AutoBindConfig{
		EnableIGDM:     true,
		EnableIGAutoDM: false,
		OnBound:        onBound,
	})
	if err := noAutoDMBinder.OnOperationPublished(ctx, "prn_creator", "op_target", "ig_media_1"); err != nil {
		t.Fatalf("missing autodm OnOperationPublished: %v", err)
	}

	// 3. Non-matching opID and foreign principal are clean no-ops.
	activeBinder := crm.NewAutoBinder(st, crm.AutoBindConfig{
		EnableIGDM:     true,
		EnableIGAutoDM: true,
		OnBound:        onBound,
	})
	if err := activeBinder.OnOperationPublished(ctx, "prn_creator", "op_other", "ig_media_1"); err != nil {
		t.Fatalf("non-matching op OnOperationPublished: %v", err)
	}
	if err := activeBinder.OnOperationPublished(ctx, "prn_other", "op_target", "ig_media_1"); err != nil {
		t.Fatalf("foreign principal OnOperationPublished: %v", err)
	}

	// Flow must remain untouched and 0 SSE events emitted.
	got, _, err := st.GetFlow(ctx, "prn_creator", flow.ID)
	if err != nil {
		t.Fatalf("GetFlow: %v", err)
	}
	if got.Enabled || got.PendingOpID != "op_target" || got.TriggerConfig.MediaID != "" {
		t.Fatalf("expected flow untouched, got %+v", got)
	}
	if sseCalls != 0 {
		t.Fatalf("expected 0 SSE events for no-ops, got %d", sseCalls)
	}
}

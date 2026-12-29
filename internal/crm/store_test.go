package crm_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/salacoste/threads-instagram-mcp/internal/crm"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

func newTestEnvelope() *secrets.Envelope {
	key := make([]byte, secrets.KEKSize)
	for i := range key {
		key[i] = byte(i + 1)
	}
	return secrets.NewEnvelope(secrets.StaticKEK("testkek1", key))
}

func TestMigration0018_UpDownUp(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "mig0018.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	migDir := filepath.Join("..", "store", "migrations")
	sub := os.DirFS(migDir)
	provider, err := goose.NewProvider(goose.DialectSQLite3, db.SQL(), sub)
	if err != nil {
		t.Fatalf("goose.NewProvider: %v", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("goose Up #1: %v", err)
	}
	if _, err := provider.Down(ctx); err != nil {
		t.Fatalf("goose Down (0018): %v", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("goose Up #2: %v", err)
	}

	// Verify PostgreSQL migration file exists alongside SQLite migration.
	pgBytes, err := fs.ReadFile(os.DirFS(filepath.Join(migDir, "postgres")), "0018_dm_flows_crm.sql")
	if err != nil || len(pgBytes) == 0 {
		t.Fatalf("missing postgres 0018_dm_flows_crm.sql: %v", err)
	}
}

func TestStore_FlowVersioningAndDeleteCancelsSessions(t *testing.T) {
	ctx := context.Background()
	tdb := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	env := newTestEnvelope()
	st := crm.NewStore(tdb.DB, crm.WithClock(clk), crm.WithEnvelope(env))

	v1DAG := sampleLeadCaptureDAG()
	savedV1, err := st.UpsertFlow(ctx, crm.Flow{
		PrincipalID: "p1",
		AccountID:   "acct_1",
		Name:        "Lead Magnet",
		TriggerKind: crm.TriggerCommentKeyword,
		TriggerConfig: crm.TriggerConfig{
			MediaID:   "*",
			MatchMode: "word",
			Keywords:  []string{"GUIDE"},
		},
		EntryNodeID: "n_entry",
		HourlyCap:   150,
		Enabled:     false,
	}, v1DAG)
	if err != nil {
		t.Fatalf("UpsertFlow v1: %v", err)
	}
	if savedV1.CurrentVersion != 1 || savedV1.Enabled {
		t.Fatalf("savedV1 = %+v", savedV1)
	}

	// Create an active session pinned to v1.
	contact, err := st.UpsertContact(ctx, crm.ContactUpsert{
		PrincipalID: "p1",
		AccountID:   "acct_1",
		IGSID:       "igsid_1",
		Username:    "alice",
	})
	if err != nil {
		t.Fatalf("UpsertContact: %v", err)
	}
	sess, err := st.CreateSession(ctx, crm.Session{
		PrincipalID:   "p1",
		AccountID:     "acct_1",
		FlowID:        savedV1.ID,
		FlowVersion:   1,
		ContactID:     contact.ID,
		IGSID:         contact.IGSID,
		Status:        crm.SessionAwaitingFirstReply,
		CurrentNodeID: "n_qr",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// Update flow -> bumps current_version to 2 while preserving v1 immutable snapshot.
	v2DAG := crm.DAG{
		Nodes: []crm.Node{
			{ID: "n_entry", Type: crm.NodeSend, Text: "Updated v2 reply"},
		},
	}
	savedV2, err := st.UpsertFlow(ctx, crm.Flow{
		ID:          savedV1.ID,
		PrincipalID: "p1",
		AccountID:   "acct_1",
		Name:        "Lead Magnet v2",
		TriggerKind: crm.TriggerCommentKeyword,
		EntryNodeID: "n_entry",
		HourlyCap:   200,
		Enabled:     true,
	}, v2DAG)
	if err != nil {
		t.Fatalf("UpsertFlow v2: %v", err)
	}
	if savedV2.CurrentVersion != 2 || !savedV2.Enabled {
		t.Fatalf("savedV2 = %+v", savedV2)
	}

	_, loadedV1DAG, err := st.GetFlowVersion(ctx, "p1", savedV1.ID, 1)
	if err != nil {
		t.Fatalf("GetFlowVersion(v1): %v", err)
	}
	if len(loadedV1DAG.Nodes) != len(v1DAG.Nodes) {
		t.Fatalf("v1 snapshot mutated: got %d nodes, want %d", len(loadedV1DAG.Nodes), len(v1DAG.Nodes))
	}

	// Cross-principal isolation.
	if _, _, err := st.GetFlow(ctx, "other_principal", savedV1.ID); err == nil {
		t.Fatal("expected not_found for other_principal")
	}

	// DeleteFlow cancels active session cleanly.
	deleted, cancelled, err := st.DeleteFlow(ctx, "p1", savedV1.ID)
	if err != nil {
		t.Fatalf("DeleteFlow: %v", err)
	}
	if !deleted || cancelled != 1 {
		t.Fatalf("DeleteFlow = (deleted=%v, cancelled=%d), want (true, 1)", deleted, cancelled)
	}
	afterSess, err := st.GetSessionByID(ctx, sess.ID)
	if err != nil {
		t.Fatalf("GetSessionByID: %v", err)
	}
	if afterSess.Status != crm.SessionCancelled {
		t.Fatalf("session status after DeleteFlow = %q, want cancelled", afterSess.Status)
	}
}

func TestStore_ClaimPrivateReplyAndSessionCASAndPacing(t *testing.T) {
	ctx := context.Background()
	tdb := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	env := newTestEnvelope()
	st := crm.NewStore(tdb.DB, crm.WithClock(clk), crm.WithEnvelope(env))

	// Shared cross-system private reply claim dedup.
	won1, err := st.ClaimPrivateReply(ctx, crm.PrivateReplyClaim{
		AccountID:      "acct_1",
		CommentID:      "cmt_100",
		PrincipalID:    "p1",
		WebhookEventID: "wh_1",
		OwnerKind:      "dm_flow",
		OwnerID:        "flw_1",
	})
	if err != nil || !won1 {
		t.Fatalf("ClaimPrivateReply #1 = (%v, %v), want (true, nil)", won1, err)
	}
	won2, err := st.ClaimPrivateReply(ctx, crm.PrivateReplyClaim{
		AccountID:      "acct_1",
		CommentID:      "cmt_100",
		PrincipalID:    "p1",
		WebhookEventID: "wh_2",
		OwnerKind:      "autodm_rule",
		OwnerID:        "rule_1",
	})
	if err != nil || won2 {
		t.Fatalf("ClaimPrivateReply #2 (same comment) = (%v, %v), want (false, nil)", won2, err)
	}

	// Optimistic CAS conflict test.
	flow, err := st.UpsertFlow(ctx, crm.Flow{
		PrincipalID: "p1",
		AccountID:   "acct_1",
		Name:        "CAS Flow",
		TriggerKind: crm.TriggerDMKeyword,
		EntryNodeID: "n1",
		Enabled:     true,
	}, crm.DAG{Nodes: []crm.Node{{ID: "n1", Type: crm.NodeSend, Text: "ok"}}})
	if err != nil {
		t.Fatalf("UpsertFlow: %v", err)
	}
	contact, err := st.UpsertContact(ctx, crm.ContactUpsert{PrincipalID: "p1", AccountID: "acct_1", IGSID: "ig_cas"})
	if err != nil {
		t.Fatalf("UpsertContact: %v", err)
	}
	sess, err := st.CreateSession(ctx, crm.Session{
		PrincipalID:   "p1",
		AccountID:     "acct_1",
		FlowID:        flow.ID,
		FlowVersion:   1,
		ContactID:     contact.ID,
		IGSID:         contact.IGSID,
		Status:        crm.SessionActive,
		CurrentNodeID: "n1",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// Enforce <= 1 active session per (account_id, contact_id).
	if _, err := st.CreateSession(ctx, crm.Session{
		PrincipalID:   "p1",
		AccountID:     "acct_1",
		FlowID:        flow.ID,
		FlowVersion:   1,
		ContactID:     contact.ID,
		IGSID:         contact.IGSID,
		Status:        crm.SessionActive,
		CurrentNodeID: "n1",
	}); !errors.Is(err, crm.ErrActiveSessionExists) {
		t.Fatalf("second active session err = %v, want ErrActiveSessionExists", err)
	}

	updated, err := st.TransitionSessionCAS(ctx, crm.SessionTransition{
		SessionID:       sess.ID,
		PrincipalID:     "p1",
		AccountID:       "acct_1",
		FlowID:          flow.ID,
		ContactID:       contact.ID,
		ExpectedVersion: 1,
		NewStatus:       crm.SessionActive,
		NewNodeID:       "n1",
		AddTags:         []string{"vip"},
	})
	if err != nil || updated.Version != 2 {
		t.Fatalf("TransitionSessionCAS v1->v2 = (%+v, %v)", updated, err)
	}
	if _, err := st.TransitionSessionCAS(ctx, crm.SessionTransition{
		SessionID:       sess.ID,
		PrincipalID:     "p1",
		AccountID:       "acct_1",
		FlowID:          flow.ID,
		ContactID:       contact.ID,
		ExpectedVersion: 1, // stale!
		NewStatus:       crm.SessionCompleted,
	}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("stale CAS err = %v, want store.ErrConflict", err)
	}

	// Pacing: >= 5s gap and hourly_cap enforcement.
	p1, err := st.CheckAndBumpPacing(ctx, "p1", "acct_1", 2, clk.Now())
	if err != nil || !p1.Allowed || p1.HourCount != 1 {
		t.Fatalf("pacing #1 = (%+v, %v)", p1, err)
	}
	clk.Advance(3 * time.Second)
	pGap, err := st.CheckAndBumpPacing(ctx, "p1", "acct_1", 2, clk.Now())
	if err != nil || pGap.Allowed || pGap.Reason != "pacing_gap" {
		t.Fatalf("pacing gap = (%+v, %v), want pacing_gap", pGap, err)
	}
	clk.Advance(3 * time.Second) // total 6s
	p2, err := st.CheckAndBumpPacing(ctx, "p1", "acct_1", 2, clk.Now())
	if err != nil || !p2.Allowed || p2.HourCount != 2 {
		t.Fatalf("pacing #2 = (%+v, %v)", p2, err)
	}
	clk.Advance(10 * time.Second)
	pCap, err := st.CheckAndBumpPacing(ctx, "p1", "acct_1", 2, clk.Now())
	if err != nil || pCap.Allowed || pCap.Reason != "hourly_cap" {
		t.Fatalf("pacing hourly_cap = (%+v, %v), want hourly_cap", pCap, err)
	}
	// Rollover into next UTC hour resets count.
	clk.Advance(time.Hour)
	pNextHour, err := st.CheckAndBumpPacing(ctx, "p1", "acct_1", 2, clk.Now())
	if err != nil || !pNextHour.Allowed || pNextHour.HourCount != 1 {
		t.Fatalf("pacing next hour = (%+v, %v)", pNextHour, err)
	}
}

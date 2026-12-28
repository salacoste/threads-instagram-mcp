package webhook_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/idgen"
	"github.com/salacoste/threads-instagram-mcp/internal/inbox"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/internal/webhook"
)

func seedIGWebhookAccount(t *testing.T, db *testkit.DB, id, principal, metaUserID, handle string) {
	t.Helper()
	_, err := db.SQL().ExecContext(context.Background(), `
INSERT INTO accounts (id, principal_id, platform, meta_user_id, handle, auth_profile, is_default, status)
VALUES (?, ?, 'instagram', ?, ?, 'unified', 1, 'active')`,
		id, principal, metaUserID, handle,
	)
	if err != nil {
		t.Fatalf("seed ig account: %v", err)
	}
}

// T-20-04-2
// FR-123 AC3
func TestInboxDM_DedupeByMID(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	clk := testkit.FixedClock(t0)
	db := testkit.NewDB(t)
	ids := idgen.NewULID(clk, nil)
	sched := jobs.New(db.DB, clk, ids, jobs.DefaultConfig())

	seedIGWebhookAccount(t, db, "acc_ig_1", "local", "igb_1", "biz_ig")

	var notified []string
	sched.Register(jobs.KindWebhookProcess, webhook.NewProcessHandler(webhook.ProcessDeps{
		DB:          db.DB,
		Clock:       clk,
		IDs:         ids,
		IGDMEnabled: true,
		Notify: webhook.ResourceNotifierFunc(func(_ context.Context, uri string) {
			notified = append(notified, uri)
		}),
	}))

	sink := webhook.NewSinkWithOptions(db.DB, clk, sched, nil, webhook.SinkOptions{IGDMEnabled: true})

	// Envelope 1 and Envelope 2 have different timestamps/envelope bytes (different delivery_key),
	// but carry the exact same message.mid.
	env1 := []byte(`{"object":"instagram","entry":[{"id":"igb_1","time":1796126100,"messaging":[{"sender":{"id":"igsid_100"},"recipient":{"id":"igb_1"},"timestamp":1796126100000,"message":{"mid":"mid_dup_001","text":"Hi, do you ship to Berlin?"}}]}]}`)
	env2 := []byte(`{"object":"instagram","entry":[{"id":"igb_1","time":1796126105,"messaging":[{"sender":{"id":"igsid_100"},"recipient":{"id":"igb_1"},"timestamp":1796126100000,"message":{"mid":"mid_dup_001","text":"Hi, do you ship to Berlin?"}}]}]}`)

	// Deliver env1 twice (delivery_key dedupe) + env2 once (mid dedupe).
	for i, body := range [][]byte{env1, env1, env2} {
		if err := sink.Accept(ctx, webhook.Verified{
			Platform:   webhook.PlatformInstagram,
			Body:       body,
			ReceivedAt: t0,
		}); err != nil {
			t.Fatalf("Accept[%d]: %v", i, err)
		}
	}

	if _, err := sched.RunOnce(ctx); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}

	page, err := inbox.List(ctx, db.DB, inbox.Query{PrincipalID: "local", Kind: inbox.KindDM})
	if err != nil {
		t.Fatalf("inbox.List: %v", err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("len(page.Items) = %d, want 1: %+v", len(page.Items), page.Items)
	}
	if page.Items[0].RefID != "mid_dup_001" {
		t.Errorf("RefID = %q, want mid_dup_001", page.Items[0].RefID)
	}
	if page.Items[0].Text != "Hi, do you ship to Berlin?" {
		t.Errorf("Text = %q, want %q", page.Items[0].Text, "Hi, do you ship to Berlin?")
	}
	if len(notified) != 1 || notified[0] != inbox.ResourceURI {
		t.Errorf("notified = %v, want [%s]", notified, inbox.ResourceURI)
	}

	// Unknown account event sets ignored_reason = "unknown_account" and inserts 0 inbox rows.
	unknownEnv := []byte(`{"object":"instagram","entry":[{"id":"igb_unknown","time":1796126200,"messaging":[{"sender":{"id":"igsid_200"},"recipient":{"id":"igb_unknown"},"timestamp":1796126200000,"message":{"mid":"mid_unknown_001","text":"Hello unknown"}}]}]}`)
	if err := sink.Accept(ctx, webhook.Verified{
		Platform:   webhook.PlatformInstagram,
		Body:       unknownEnv,
		ReceivedAt: t0,
	}); err != nil {
		t.Fatalf("Accept(unknown): %v", err)
	}
	if _, err := sched.RunOnce(ctx); err != nil {
		t.Fatalf("RunOnce(unknown): %v", err)
	}

	var ignoredReason string
	if err := db.SQL().QueryRowContext(ctx,
		`SELECT ignored_reason FROM webhook_events WHERE payload_json LIKE '%mid_unknown_001%'`,
	).Scan(&ignoredReason); err != nil {
		t.Fatalf("query ignored_reason: %v", err)
	}
	if ignoredReason != "unknown_account" {
		t.Errorf("ignored_reason = %q, want unknown_account", ignoredReason)
	}

	pageAfter, err := inbox.List(ctx, db.DB, inbox.Query{PrincipalID: "local", Kind: inbox.KindDM})
	if err != nil {
		t.Fatalf("inbox.List after unknown: %v", err)
	}
	if len(pageAfter.Items) != 1 {
		t.Fatalf("len(pageAfter.Items) = %d, want 1", len(pageAfter.Items))
	}
}

// T-20-04-3
// FR-123 AC3
// NFR-COMP-2
func TestInboxDM_RetentionThirtyDays(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	clk := testkit.FixedClock(t0)
	db := testkit.NewDB(t)

	seedIGWebhookAccount(t, db, "acc_ig_1", "local", "igb_1", "biz_ig")

	insertDM := func(id, mid string, at time.Time) {
		t.Helper()
		_, err := db.SQL().ExecContext(ctx, `
INSERT INTO inbox_items (id, account_id, kind, ref_id, at, seen, text_json, processed_at)
VALUES (?, 'acc_ig_1', 'dm', ?, ?, 0, '{"text":"hello"}', ?)`,
			id, mid, at.UTC().Format("2006-01-02T15:04:05.000000000Z"), t0.UTC().Format("2006-01-02T15:04:05.000000000Z"),
		)
		if err != nil {
			t.Fatalf("insert dm %s: %v", id, err)
		}
	}

	insertDM("inb_old", "mid_31d", t0.Add(-31*24*time.Hour))
	insertDM("inb_keep", "mid_29d", t0.Add(-29*24*time.Hour))

	h := webhook.NewRetentionHandler(db.DB, clk, webhook.DefaultRetention())
	res := h(ctx, jobs.Record{Kind: jobs.KindRetentionPrune})
	if res.Err != nil {
		t.Fatalf("retention handler error: %v", res.Err)
	}

	page, err := inbox.List(ctx, db.DB, inbox.Query{PrincipalID: "local", Kind: inbox.KindDM})
	if err != nil {
		t.Fatalf("inbox.List: %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].RefID != "mid_29d" {
		t.Fatalf("remaining DM rows = %+v, want only mid_29d", page.Items)
	}
}

// T-20-04-4
// FR-123 AC3
func TestInboxDM_FlagOffStoresNoText(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	clk := testkit.FixedClock(t0)
	db := testkit.NewDB(t)
	ids := idgen.NewULID(clk, nil)
	sched := jobs.New(db.DB, clk, ids, jobs.DefaultConfig())

	seedIGWebhookAccount(t, db, "acc_ig_1", "local", "igb_1", "biz_ig")

	sched.Register(jobs.KindWebhookProcess, webhook.NewProcessHandler(webhook.ProcessDeps{
		DB:          db.DB,
		Clock:       clk,
		IDs:         ids,
		IGDMEnabled: false,
	}))

	sink := webhook.NewSinkWithOptions(db.DB, clk, sched, nil, webhook.SinkOptions{IGDMEnabled: false})

	const secretText = "SUPER_PRIVATE_DM_CONTENT_12345"
	raw := []byte(`{"object":"instagram","entry":[{"id":"igb_1","time":1796126100,"messaging":[{"sender":{"id":"igsid_100"},"recipient":{"id":"igb_1"},"timestamp":1796126100000,"message":{"mid":"mid_flagoff_001","text":"` + secretText + `"}}]}]}`)

	if err := sink.Accept(ctx, webhook.Verified{
		Platform:   webhook.PlatformInstagram,
		Body:       raw,
		ReceivedAt: t0,
	}); err != nil {
		t.Fatalf("Accept: %v", err)
	}

	// Verify text was already stripped at sink time before job even runs.
	var storedBefore string
	if err := db.SQL().QueryRowContext(ctx, `SELECT payload_json FROM webhook_events`).Scan(&storedBefore); err != nil {
		t.Fatalf("query webhook_events before process: %v", err)
	}
	if strings.Contains(storedBefore, secretText) {
		t.Fatalf("webhook_events.payload_json stored DM text with flag off: %s", storedBefore)
	}

	if _, err := sched.RunOnce(ctx); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}

	// Verify no inbox row was created.
	page, err := inbox.List(ctx, db.DB, inbox.Query{PrincipalID: "local"})
	if err != nil {
		t.Fatalf("inbox.List: %v", err)
	}
	if len(page.Items) != 0 {
		t.Fatalf("expected 0 inbox items when flag off, got %+v", page.Items)
	}

	// Also verify processor directly strips text even if a row was inserted raw.
	_, err = db.SQL().ExecContext(ctx, `
INSERT INTO webhook_events (id, platform, delivery_key, received_at, payload_json, processed_at)
VALUES ('wh_direct', 'instagram', 'dk_direct', ?, ?, '')`,
		t0.Format("2006-01-02T15:04:05.000000000Z"), string(raw),
	)
	if err != nil {
		t.Fatalf("insert raw webhook_event: %v", err)
	}
	proc := webhook.NewProcessHandler(webhook.ProcessDeps{
		DB:          db.DB,
		Clock:       clk,
		IDs:         ids,
		IGDMEnabled: false,
	})
	res := proc(ctx, jobs.Record{
		Kind:        jobs.KindWebhookProcess,
		PayloadJSON: []byte(`{"event_id":"wh_direct"}`),
	})
	if res.Err != nil {
		t.Fatalf("direct process: %v", res.Err)
	}
	var storedAfter string
	if err := db.SQL().QueryRowContext(ctx, `SELECT payload_json FROM webhook_events WHERE id = 'wh_direct'`).Scan(&storedAfter); err != nil {
		t.Fatalf("query webhook_events after process: %v", err)
	}
	if strings.Contains(storedAfter, secretText) {
		t.Fatalf("direct processor left DM text in payload_json: %s", storedAfter)
	}
}

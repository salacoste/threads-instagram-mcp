package webhook_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/inbox"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/internal/webhook"
)

type recordingResourceNotifier struct {
	mu   sync.Mutex
	uris []string
}

func (r *recordingResourceNotifier) NotifyResourceUpdated(_ context.Context, uri string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.uris = append(r.uris, uri)
}

func (r *recordingResourceNotifier) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.uris)
}

func seedTestAccount(t *testing.T, db *testkit.DB, id, principalID, metaUserID, handle string) {
	t.Helper()
	_, err := db.SQL().ExecContext(context.Background(), `
INSERT INTO accounts (id, principal_id, platform, meta_user_id, handle, status)
VALUES (?, ?, 'threads', ?, ?, 'active')`,
		id, principalID, metaUserID, handle,
	)
	if err != nil {
		t.Fatalf("seed account: %v", err)
	}
}

func insertWebhookEvent(t *testing.T, db *testkit.DB, id, deliveryKey, payload string) {
	t.Helper()
	_, err := db.SQL().ExecContext(context.Background(), `
INSERT INTO webhook_events (id, platform, delivery_key, received_at, payload_json, processed_at)
VALUES (?, 'threads', ?, ?, ?, '')`,
		id, deliveryKey, testkit.T0.UTC().Format(tsLayout), payload,
	)
	if err != nil {
		t.Fatalf("insert webhook_event %s: %v", id, err)
	}
}

func jobRecForEvent(t *testing.T, eventID string) jobs.Record {
	t.Helper()
	b, err := json.Marshal(webhook.ProcessPayload{EventID: eventID})
	if err != nil {
		t.Fatalf("marshal ProcessPayload: %v", err)
	}
	return jobs.Record{
		ID:          jobs.JobID("job_" + eventID),
		Kind:        jobs.KindWebhookProcess,
		PayloadJSON: b,
	}
}

// T-13-04-3
// FR-092 AC1
func TestWebhookProcess_InboxUniquePerEvent(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	notifier := &recordingResourceNotifier{}

	seedTestAccount(t, db, "acc_1", "prn_1", "78901", "test_owner")

	p1 := `{"app_id":"1","target_id":"78901","time":1723226877,"values":{"field":"replies","value":{"id":"18000000000000001","text":"hi","username":"commenter"}}}`
	p2 := `{"app_id":"1","target_id":"78901","time":1723226878,"values":{"field":"replies","value":{"id":"18000000000000001","text":"hi","username":"commenter"}}}`
	insertWebhookEvent(t, db, "wh_1", "dk_1", p1)
	insertWebhookEvent(t, db, "wh_2", "dk_2", p2)

	h := webhook.NewProcessHandler(webhook.ProcessDeps{
		DB:     db.DB,
		Notify: notifier,
		Clock:  clk,
	})

	if res := h(ctx, jobRecForEvent(t, "wh_1")); res.Outcome != jobs.OutcomeDone {
		t.Fatalf("wh_1 outcome = %v, err=%v", res.Outcome, res.Err)
	}
	if res := h(ctx, jobRecForEvent(t, "wh_2")); res.Outcome != jobs.OutcomeDone {
		t.Fatalf("wh_2 outcome = %v, err=%v", res.Outcome, res.Err)
	}

	if n := countTable(t, db, `SELECT COUNT(*) FROM inbox_items`); n != 1 {
		t.Errorf("inbox_items count = %d, want 1", n)
	}
	if notifier.count() != 1 {
		t.Errorf("resource notifications = %d, want 1", notifier.count())
	}
	if notifier.uris[0] != inbox.ResourceURI {
		t.Errorf("notified URI = %q, want %q", notifier.uris[0], inbox.ResourceURI)
	}
}

// T-13-04-4
// FR-092 AC2
func TestWebhookProcess_UnknownAccount(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	alog := audit.NewLog(db.DB, audit.WithClock(clk))
	notifier := &recordingResourceNotifier{}

	seedTestAccount(t, db, "acc_1", "prn_1", "thr_1001", "known_user")
	insertWebhookEvent(t, db, "wh_unk", "dk_unk",
		`{"app_id":"1","target_id":"9999","time":1723226877,"values":{"field":"mentions","value":{"id":"m_1","text":"hello"}}}`)

	h := webhook.NewProcessHandler(webhook.ProcessDeps{
		DB:     db.DB,
		Audit:  alog,
		Notify: notifier,
		Clock:  clk,
	})

	if res := h(ctx, jobRecForEvent(t, "wh_unk")); res.Outcome != jobs.OutcomeDone {
		t.Fatalf("outcome = %v, err=%v", res.Outcome, res.Err)
	}
	if n := countTable(t, db, `SELECT COUNT(*) FROM inbox_items`); n != 0 {
		t.Errorf("inbox_items count = %d, want 0", n)
	}
	if notifier.count() != 0 {
		t.Errorf("notifications = %d, want 0", notifier.count())
	}

	var processedAt string
	if err := db.SQL().QueryRowContext(ctx, `SELECT processed_at FROM webhook_events WHERE id = 'wh_unk'`).Scan(&processedAt); err != nil {
		t.Fatalf("read processed_at: %v", err)
	}
	if processedAt == "" {
		t.Errorf("processed_at is empty, want set")
	}

	aud, err := audit.Query(ctx, db.DB, audit.QueryFilter{Action: webhook.ActWebhookUnknownAccount})
	if err != nil {
		t.Fatalf("audit.Query: %v", err)
	}
	if len(aud.Items) != 1 {
		t.Fatalf("webhook_unknown_account audit count = %d, want 1", len(aud.Items))
	}
}

// T-13-04-5
// FR-092 AC2
func TestWebhookProcess_ParseErrorFails(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)

	insertWebhookEvent(t, db, "wh_bad", "dk_bad", `{"entry":`)

	h := webhook.NewProcessHandler(webhook.ProcessDeps{
		DB:    db.DB,
		Clock: clk,
	})

	res := h(ctx, jobRecForEvent(t, "wh_bad"))
	if res.Outcome != jobs.OutcomeFail {
		t.Fatalf("outcome = %v, want OutcomeFail", res.Outcome)
	}
	if res.Err == nil || !strings.HasPrefix(res.Err.Error(), "webhook_parse_error") {
		t.Errorf("err = %v, want prefix webhook_parse_error", res.Err)
	}

	var processedAt string
	if err := db.SQL().QueryRowContext(ctx, `SELECT processed_at FROM webhook_events WHERE id = 'wh_bad'`).Scan(&processedAt); err != nil {
		t.Fatalf("read processed_at: %v", err)
	}
	if processedAt != "" {
		t.Errorf("processed_at = %q, want empty on parse error", processedAt)
	}
	if n := countTable(t, db, `SELECT COUNT(*) FROM inbox_items`); n != 0 {
		t.Errorf("inbox_items count = %d, want 0", n)
	}
}

// T-13-04-8
// FR-092 AC3
func TestWebhookProcess_EndToEndWithInboxList(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	notifier := &recordingResourceNotifier{}

	// Resolve via root_post.owner_id when target_id is a media ID (real Threads replies webhook).
	seedTestAccount(t, db, "acc_owner", "prn_owner", "123456", "test_username_2")

	body := loadFixtureBody(t, "webhook_replies")
	insertWebhookEvent(t, db, "wh_fx", "dk_fx", string(body))

	h := webhook.NewProcessHandler(webhook.ProcessDeps{
		DB:     db.DB,
		Notify: notifier,
		Clock:  clk,
	})

	if res := h(ctx, jobRecForEvent(t, "wh_fx")); res.Outcome != jobs.OutcomeDone {
		t.Fatalf("outcome = %v, err=%v", res.Outcome, res.Err)
	}
	if notifier.count() != 1 {
		t.Fatalf("notifications = %d, want 1", notifier.count())
	}

	page, err := inbox.List(ctx, db.DB, inbox.Query{PrincipalID: "prn_owner"})
	if err != nil {
		t.Fatalf("inbox.List: %v", err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("items len = %d, want 1", len(page.Items))
	}
	it := page.Items[0]
	if it.Kind != inbox.KindReply || it.RefID != "8901234" || it.Text != "Reply" || it.Username != "test_username" {
		t.Errorf("unexpected inbox item: %+v", it)
	}
}

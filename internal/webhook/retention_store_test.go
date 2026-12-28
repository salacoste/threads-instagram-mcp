package webhook_test

import (
	"context"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/internal/webhook"
)

const tsLayout = "2006-01-02T15:04:05.000000000Z"

// T-13-03-4
// FR-092 AC1
func TestRetention_PrunesByAge(t *testing.T) {
	ctx := context.Background()
	now := testkit.T0

	insertRows := func(t *testing.T, db *testkit.DB) {
		t.Helper()
		_, err := db.SQL().ExecContext(ctx, `
INSERT INTO webhook_events (id, platform, delivery_key, received_at, payload_json, processed_at)
VALUES
  ('wh_old', 'threads', 'k_old', ?, '{}', ''),
  ('wh_new', 'threads', 'k_new', ?, '{}', '')`,
			now.Add(-webhook.DefaultRawTTL-time.Second).UTC().Format(tsLayout),
			now.Add(-webhook.DefaultRawTTL+time.Second).UTC().Format(tsLayout),
		)
		if err != nil {
			t.Fatalf("insert webhook_events: %v", err)
		}
		_, err = db.SQL().ExecContext(ctx, `
INSERT INTO inbox_items (id, account_id, kind, ref_id, at, seen, text_json, processed_at)
VALUES
  ('inb_old', 'acc_1', 'reply', 'r_old', ?, 0, '{}', ''),
  ('inb_new', 'acc_1', 'reply', 'r_new', ?, 0, '{}', '')`,
			now.Add(-webhook.DefaultInboxTTL-time.Second).UTC().Format(tsLayout),
			now.Add(-webhook.DefaultInboxTTL+time.Second).UTC().Format(tsLayout),
		)
		if err != nil {
			t.Fatalf("insert inbox_items: %v", err)
		}
	}

	t.Run("defaults", func(t *testing.T) {
		db := testkit.NewDB(t)
		clk := testkit.FixedClock(now)
		insertRows(t, db)

		h := webhook.NewRetentionHandler(db.DB, clk, webhook.DefaultRetention())
		res := h(ctx, jobs.Record{Kind: jobs.KindRetentionPrune})
		if res.Outcome != jobs.OutcomeDone {
			t.Fatalf("outcome = %v, want Done (err=%v)", res.Outcome, res.Err)
		}

		if n := countTable(t, db, `SELECT COUNT(*) FROM webhook_events`); n != 1 {
			t.Errorf("webhook_events remaining = %d, want 1", n)
		}
		if n := countTable(t, db, `SELECT COUNT(*) FROM webhook_events WHERE id = 'wh_new'`); n != 1 {
			t.Errorf("wh_new was wrongly deleted")
		}
		if n := countTable(t, db, `SELECT COUNT(*) FROM inbox_items`); n != 1 {
			t.Errorf("inbox_items remaining = %d, want 1", n)
		}
		if n := countTable(t, db, `SELECT COUNT(*) FROM inbox_items WHERE id = 'inb_new'`); n != 1 {
			t.Errorf("inb_new was wrongly deleted")
		}
	})

	t.Run("webhook_raw_disabled", func(t *testing.T) {
		db := testkit.NewDB(t)
		clk := testkit.FixedClock(now)
		insertRows(t, db)

		ret := webhook.Retention{WebhookRaw: 0, Inbox: webhook.DefaultInboxTTL}
		h := webhook.NewRetentionHandler(db.DB, clk, ret)
		res := h(ctx, jobs.Record{Kind: jobs.KindRetentionPrune})
		if res.Outcome != jobs.OutcomeDone {
			t.Fatalf("outcome = %v, want Done", res.Outcome)
		}

		if n := countTable(t, db, `SELECT COUNT(*) FROM webhook_events`); n != 2 {
			t.Errorf("webhook_events remaining = %d, want 2 when WebhookRaw=0", n)
		}
		if n := countTable(t, db, `SELECT COUNT(*) FROM inbox_items`); n != 1 {
			t.Errorf("inbox_items remaining = %d, want 1", n)
		}
	})
}

// T-13-03-5
// FR-092 AC1
func TestScheduleRetention_Next0300UTC(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)

	// Start at 00:00 UTC -> next run is 03:00 UTC same day.
	t0 := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	clk := testkit.FixedClock(t0)
	sched := newTestScheduler(db, clk)

	if err := webhook.ScheduleRetention(ctx, sched, clk); err != nil {
		t.Fatalf("ScheduleRetention: %v", err)
	}
	// Duplicate call for same day dedupes.
	if err := webhook.ScheduleRetention(ctx, sched, clk); err != nil {
		t.Fatalf("second ScheduleRetention: %v", err)
	}

	if n := countTable(t, db, `SELECT COUNT(*) FROM jobs WHERE kind = 'retention_prune'`); n != 1 {
		t.Fatalf("retention jobs = %d, want 1", n)
	}

	var runAtStr, dedupeKey string
	if err := db.SQL().QueryRowContext(ctx, `SELECT run_at, dedupe_key FROM jobs WHERE kind = 'retention_prune'`).Scan(&runAtStr, &dedupeKey); err != nil {
		t.Fatalf("query job: %v", err)
	}
	wantRunAt := time.Date(2026, 6, 1, 3, 0, 0, 0, time.UTC).Format(tsLayout)
	if runAtStr != wantRunAt {
		t.Errorf("run_at = %q, want %q", runAtStr, wantRunAt)
	}
	if dedupeKey != "retention:2026-06-01" {
		t.Errorf("dedupe_key = %q, want retention:2026-06-01", dedupeKey)
	}

	// Advance to 03:00 UTC -> next run is 03:00 UTC next day.
	clk.Advance(3 * time.Hour)
	if err := webhook.ScheduleRetention(ctx, sched, clk); err != nil {
		t.Fatalf("next day ScheduleRetention: %v", err)
	}
	if n := countTable(t, db, `SELECT COUNT(*) FROM jobs WHERE kind = 'retention_prune'`); n != 2 {
		t.Errorf("retention jobs after advancing to 03:00 = %d, want 2", n)
	}
}

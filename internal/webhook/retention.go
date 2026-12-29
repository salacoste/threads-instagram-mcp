package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/intel"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const (
	// DefaultRawTTL is the default retention period for raw webhook_events rows (7 days / 168h).
	DefaultRawTTL = 7 * 24 * time.Hour
	// DefaultInboxTTL is the default retention period for inbox_items rows (30 days / 720h).
	DefaultInboxTTL = 30 * 24 * time.Hour
)

// Retention configures pruning ages for webhook_events and inbox_items.
// A zero duration disables pruning for that table.
type Retention struct {
	WebhookRaw time.Duration
	Inbox      time.Duration
}

// DefaultRetention returns the standard retention durations (7d raw webhooks, 30d inbox).
func DefaultRetention() Retention {
	return Retention{
		WebhookRaw: DefaultRawTTL,
		Inbox:      DefaultInboxTTL,
	}
}

// NewRetentionHandler returns a jobs.Handler for jobs.KindRetentionPrune that deletes
// expired webhook_events and inbox_items rows based on ret.
func NewRetentionHandler(db *store.DB, clk clock.Clock, ret Retention) jobs.Handler {
	if clk == nil {
		clk = clock.Real{}
	}
	return func(ctx context.Context, _ jobs.Record) jobs.Result {
		if db == nil {
			return jobs.Fail(errors.New("webhook: retention db is nil"))
		}
		now := clk.Now().UTC()

		if ret.WebhookRaw > 0 {
			cutoff := formatTime(now.Add(-ret.WebhookRaw))
			if _, err := db.SQL().ExecContext(ctx,
				`DELETE FROM webhook_events WHERE received_at < ?`, cutoff,
			); err != nil {
				return jobs.Retry(fmt.Errorf("webhook: prune webhook_events: %w", err))
			}
		}

		if ret.Inbox > 0 {
			cutoff := formatTime(now.Add(-ret.Inbox))
			if _, err := db.SQL().ExecContext(ctx,
				`DELETE FROM inbox_items WHERE at < ?`, cutoff,
			); err != nil {
				return jobs.Retry(fmt.Errorf("webhook: prune inbox_items: %w", err))
			}
		}

		if _, err := intel.PruneRetention(ctx, db, now); err != nil {
			return jobs.Retry(fmt.Errorf("webhook: prune intel retention: %w", err))
		}

		intelStore := intel.NewStore(db, intel.WithClock(clk))
		if _, err := intelStore.PruneStaleRadarItems(ctx, now.Add(-intel.DefaultRadarItemsTTL)); err != nil {
			return jobs.Retry(fmt.Errorf("webhook: prune stale trend radar items: %w", err))
		}

		return jobs.Done()
	}
}

// NextRetentionRun returns the next daily 03:00:00 UTC instant strictly after now.
func NextRetentionRun(now time.Time) time.Time {
	u := now.UTC()
	candidate := time.Date(u.Year(), u.Month(), u.Day(), 3, 0, 0, 0, time.UTC)
	if !candidate.After(u) {
		candidate = candidate.AddDate(0, 0, 1)
	}
	return candidate
}

// ScheduleRetention enqueues the next daily 03:00 UTC jobs.KindRetentionPrune job
// deduplicated by calendar date ("retention:YYYY-MM-DD").
func ScheduleRetention(ctx context.Context, enq jobs.Enqueuer, clk clock.Clock) error {
	if enq == nil {
		return errors.New("webhook: retention enqueuer is nil")
	}
	if clk == nil {
		clk = clock.Real{}
	}
	next := NextRetentionRun(clk.Now().UTC())
	_, err := enq.Enqueue(ctx, jobs.Job{
		Kind:        jobs.KindRetentionPrune,
		PayloadJSON: json.RawMessage(`{}`),
		DedupeKey:   "retention:" + next.Format("2006-01-02"),
	}, next)
	return err
}

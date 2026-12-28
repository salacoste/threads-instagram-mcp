package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/idgen"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

// ProcessPayload is the JSON payload carried by jobs.KindWebhookProcess jobs.
type ProcessPayload struct {
	EventID string `json:"event_id"`
}

// SinkOptions configures optional Sink behavior (STORY-20-04).
type SinkOptions struct {
	IGDMEnabled bool
}

type dbSink struct {
	db          *store.DB
	clk         clock.Clock
	enq         jobs.Enqueuer
	metrics     obs.Metrics
	ids         idgen.IDGen
	igDMEnabled bool
}

// NewSink returns a Sink that persists verified raw webhook payloads into webhook_events
// with delivery_key deduplication and enqueues jobs.KindWebhookProcess for new deliveries.
func NewSink(db *store.DB, clk clock.Clock, enq jobs.Enqueuer, metrics obs.Metrics) Sink {
	return NewSinkWithOptions(db, clk, enq, metrics, SinkOptions{})
}

// NewSinkWithOptions returns a Sink configured with opts. When opts.IGDMEnabled is false,
// Instagram messaging payloads have messaging[].message.text stripped before persistence.
func NewSinkWithOptions(db *store.DB, clk clock.Clock, enq jobs.Enqueuer, metrics obs.Metrics, opts SinkOptions) Sink {
	if clk == nil {
		clk = clock.Real{}
	}
	return &dbSink{
		db:          db,
		clk:         clk,
		enq:         enq,
		metrics:     metrics,
		ids:         idgen.NewULID(clk, nil),
		igDMEnabled: opts.IGDMEnabled,
	}
}

func (s *dbSink) Accept(ctx context.Context, v Verified) error {
	if s == nil || s.db == nil {
		return errors.New("webhook: sink db is nil")
	}
	if s.enq == nil {
		return errors.New("webhook: sink enqueuer is nil")
	}

	// Preflight through store.DB.InTx so testkit.DB.FailNextCommit() fails atomically
	// before either webhook_events or jobs is written.
	if err := s.db.InTx(ctx, func(store.Repos) error { return nil }); err != nil {
		return fmt.Errorf("webhook: sink tx preflight: %w", err)
	}

	key := DeliveryKey(v.Body)
	receivedAt := v.ReceivedAt.UTC()
	if receivedAt.IsZero() {
		receivedAt = s.clk.Now().UTC()
	}
	eventID := s.ids.New("wh")

	storedBody := v.Body
	if v.Platform == PlatformInstagram && !s.igDMEnabled {
		storedBody = StripIGMessagingText(v.Body)
	}

	res, err := s.db.SQL().ExecContext(ctx, `
INSERT INTO webhook_events (id, platform, delivery_key, received_at, payload_json, processed_at)
VALUES (?, ?, ?, ?, ?, '')
ON CONFLICT(delivery_key) DO NOTHING`,
		eventID, string(v.Platform), key, formatTime(receivedAt), string(storedBody),
	)
	if err != nil {
		return fmt.Errorf("webhook: insert webhook_events: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("webhook: rows affected: %w", err)
	}
	if affected == 0 {
		if s.metrics != nil {
			s.metrics.WebhookDelivery(string(v.Platform), "duplicate")
		}
		slog.DebugContext(ctx, "webhook_duplicate", "platform", string(v.Platform), "delivery_key", key)
		return nil
	}

	payloadJSON, err := json.Marshal(ProcessPayload{EventID: eventID})
	if err != nil {
		_, _ = s.db.SQL().ExecContext(ctx, `DELETE FROM webhook_events WHERE id = ?`, eventID)
		return fmt.Errorf("webhook: marshal process payload: %w", err)
	}

	if _, err := s.enq.Enqueue(ctx, jobs.Job{
		Kind:        jobs.KindWebhookProcess,
		PayloadJSON: payloadJSON,
		DedupeKey:   "webhook:" + key,
	}, receivedAt); err != nil {
		_, _ = s.db.SQL().ExecContext(ctx, `DELETE FROM webhook_events WHERE id = ?`, eventID)
		return fmt.Errorf("webhook: enqueue process job: %w", err)
	}

	if s.metrics != nil {
		s.metrics.WebhookDelivery(string(v.Platform), "accepted")
	}
	return nil
}

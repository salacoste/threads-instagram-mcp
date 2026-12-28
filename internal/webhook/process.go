package webhook

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/idgen"
	"github.com/salacoste/threads-instagram-mcp/internal/inbox"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

// ResourceNotifier notifies MCP subscribers when a resource URI updates.
type ResourceNotifier interface {
	NotifyResourceUpdated(ctx context.Context, uri string)
}

// ResourceNotifierFunc adapts a function to ResourceNotifier.
type ResourceNotifierFunc func(ctx context.Context, uri string)

// NotifyResourceUpdated implements ResourceNotifier.
func (f ResourceNotifierFunc) NotifyResourceUpdated(ctx context.Context, uri string) {
	f(ctx, uri)
}

// ProcessDeps configures NewProcessHandler.
type ProcessDeps struct {
	DB          *store.DB
	Audit       *audit.Log
	Notify      ResourceNotifier
	Clock       clock.Clock
	IDs         idgen.IDGen
	IGDMEnabled bool
}

// NewProcessHandler returns a jobs.Handler for jobs.KindWebhookProcess.
// It loads the raw webhook_events row, parses it, resolves the account, inserts deduplicated
// inbox_items rows, marks processed_at in one transaction, and notifies inbox resource subscribers
// only after commit when at least one new inbox item was inserted.
func NewProcessHandler(deps ProcessDeps) jobs.Handler {
	clk := deps.Clock
	if clk == nil {
		clk = clock.Real{}
	}
	ids := deps.IDs
	if ids == nil {
		ids = idgen.NewULID(clk, nil)
	}

	return func(ctx context.Context, rec jobs.Record) jobs.Result {
		if deps.DB == nil {
			return jobs.Fail(errors.New("webhook_parse_error: db is nil"))
		}

		var payload ProcessPayload
		if err := json.Unmarshal(rec.PayloadJSON, &payload); err != nil || strings.TrimSpace(payload.EventID) == "" {
			return jobs.Fail(errors.New("webhook_parse_error: invalid job payload"))
		}

		var (
			platform    string
			payloadJSON string
			processedAt string
		)
		err := deps.DB.SQL().QueryRowContext(ctx,
			`SELECT platform, payload_json, processed_at FROM webhook_events WHERE id = ?`,
			payload.EventID,
		).Scan(&platform, &payloadJSON, &processedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return jobs.Fail(fmt.Errorf("webhook_parse_error: event %q not found", payload.EventID))
		}
		if err != nil {
			return jobs.Retry(fmt.Errorf("webhook: load event %q: %w", payload.EventID, err))
		}
		if processedAt != "" {
			return jobs.Done()
		}

		if platform == string(PlatformInstagram) {
			return processInstagramWebhook(ctx, deps, clk, ids, payload.EventID, payloadJSON)
		}

		events, err := ParseThreads([]byte(payloadJSON))
		if err != nil {
			return jobs.Fail(fmt.Errorf("webhook_parse_error: %w", err))
		}

		now := clk.Now().UTC()
		nowStr := formatTime(now)

		tx, err := deps.DB.SQL().BeginTx(ctx, nil)
		if err != nil {
			return jobs.Retry(fmt.Errorf("webhook: begin process tx: %w", err))
		}
		committed := false
		defer func() {
			if !committed {
				_ = tx.Rollback()
			}
		}()

		inserted := 0
		for _, ev := range events {
			acctID, found, err := resolveAccountTx(ctx, tx, platform, ev)
			if err != nil {
				return jobs.Retry(fmt.Errorf("webhook: resolve account: %w", err))
			}
			if !found {
				if deps.Audit != nil {
					if _, err := deps.Audit.AppendTx(ctx, tx, audit.Entry{
						At:     now,
						Actor:  "webhook",
						Action: ActWebhookUnknownAccount,
						Target: platform,
						Detail: map[string]any{
							"platform":  platform,
							"target_id": ev.TargetID,
							"owner_id":  ev.OwnerID,
							"ref_id":    ev.RefID,
						},
					}); err != nil {
						return jobs.Retry(fmt.Errorf("webhook: audit unknown account: %w", err))
					}
				}
				continue
			}

			textJSON, err := inbox.EncodeTextJSON(ev.Text, ev.Username)
			if err != nil {
				return jobs.Fail(fmt.Errorf("webhook_parse_error: %w", err))
			}

			at := ev.At.UTC()
			if at.IsZero() {
				at = now
			}

			itemID := ids.New("inb")
			res, err := tx.ExecContext(ctx, `
INSERT INTO inbox_items (id, account_id, kind, ref_id, at, seen, text_json, processed_at)
VALUES (?, ?, ?, ?, ?, 0, ?, ?)
ON CONFLICT(account_id, kind, ref_id) DO NOTHING`,
				itemID, acctID, string(ev.Kind), ev.RefID, formatTime(at), textJSON, nowStr,
			)
			if err != nil {
				return jobs.Retry(fmt.Errorf("webhook: insert inbox_item: %w", err))
			}
			if n, err := res.RowsAffected(); err == nil && n > 0 {
				inserted += int(n)
			}
		}

		if _, err := tx.ExecContext(ctx,
			`UPDATE webhook_events SET processed_at = ? WHERE id = ?`,
			nowStr, payload.EventID,
		); err != nil {
			return jobs.Retry(fmt.Errorf("webhook: mark processed_at: %w", err))
		}

		if err := tx.Commit(); err != nil {
			return jobs.Retry(fmt.Errorf("webhook: commit process tx: %w", err))
		}
		committed = true

		if inserted > 0 && deps.Notify != nil {
			deps.Notify.NotifyResourceUpdated(ctx, inbox.ResourceURI)
		}
		return jobs.Done()
	}
}

func resolveAccountTx(ctx context.Context, tx *sql.Tx, platform string, ev InboxEvent) (string, bool, error) {
	if platform == "" {
		platform = string(PlatformThreads)
	}
	for _, metaUserID := range []string{ev.TargetID, ev.OwnerID} {
		if metaUserID == "" {
			continue
		}
		var acctID string
		err := tx.QueryRowContext(ctx,
			`SELECT id FROM accounts WHERE platform = ? AND meta_user_id = ? LIMIT 1`,
			platform, metaUserID,
		).Scan(&acctID)
		if err == nil && acctID != "" {
			return acctID, true, nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", false, err
		}
	}
	if ev.RootUsername != "" {
		var acctID string
		err := tx.QueryRowContext(ctx,
			`SELECT id FROM accounts WHERE platform = ? AND LOWER(handle) = LOWER(?) LIMIT 1`,
			platform, ev.RootUsername,
		).Scan(&acctID)
		if err == nil && acctID != "" {
			return acctID, true, nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", false, err
		}
	}
	return "", false, nil
}

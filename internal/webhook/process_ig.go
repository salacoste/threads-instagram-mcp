package webhook

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/idgen"
	"github.com/salacoste/threads-instagram-mcp/internal/inbox"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
)

func processInstagramWebhook(
	ctx context.Context,
	deps ProcessDeps,
	clk clock.Clock,
	ids idgen.IDGen,
	eventID string,
	payloadJSON string,
) jobs.Result {
	now := clk.Now().UTC()
	nowStr := formatTime(now)

	// When --enable-ig-dm is OFF, strip any DM text from stored raw payload, create no inbox row,
	// and mark processed with an audit-free debug log line (FR-123 AC3).
	if !deps.IGDMEnabled {
		stripped := string(StripIGMessagingText([]byte(payloadJSON)))
		if _, err := deps.DB.SQL().ExecContext(ctx,
			`UPDATE webhook_events SET payload_json = ?, processed_at = ?, ignored_reason = 'ig_dm_disabled' WHERE id = ?`,
			stripped, nowStr, eventID,
		); err != nil {
			return jobs.Retry(fmt.Errorf("webhook: mark ig dm disabled: %w", err))
		}
		slog.DebugContext(ctx, "webhook_ig_dm_ignored", "event_id", eventID, "reason", "ig_dm_disabled")
		return jobs.Done()
	}

	msgs, err := ParseIGMessaging([]byte(payloadJSON))
	if err != nil {
		return jobs.Fail(fmt.Errorf("webhook_parse_error: %w", err))
	}

	tx, err := deps.DB.SQL().BeginTx(ctx, nil)
	if err != nil {
		return jobs.Retry(fmt.Errorf("webhook: begin ig process tx: %w", err))
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	inserted := 0
	ignoredReason := ""
	for _, msg := range msgs {
		acctID, found, err := resolveIGAccountTx(ctx, tx, msg.AccountIGID)
		if err != nil {
			return jobs.Retry(fmt.Errorf("webhook: resolve ig account: %w", err))
		}
		if !found {
			ignoredReason = "unknown_account"
			if deps.Audit != nil {
				if _, err := deps.Audit.AppendTx(ctx, tx, audit.Entry{
					At:     now,
					Actor:  "webhook",
					Action: ActWebhookUnknownAccount,
					Target: string(PlatformInstagram),
					Detail: map[string]any{
						"platform":      string(PlatformInstagram),
						"account_ig_id": msg.AccountIGID,
						"mid":           msg.MID,
					},
				}); err != nil {
					return jobs.Retry(fmt.Errorf("webhook: audit unknown ig account: %w", err))
				}
			}
			continue
		}

		snippet := truncateSnippet(msg.Text, MaxDMSnippetRunes)
		textJSON, err := inbox.EncodeTextJSON(snippet, msg.SenderIGSID)
		if err != nil {
			return jobs.Fail(fmt.Errorf("webhook_parse_error: %w", err))
		}

		at := msg.At.UTC()
		if at.IsZero() {
			at = now
		}

		itemID := ids.New("inb")
		res, err := tx.ExecContext(ctx, `
INSERT INTO inbox_items (id, account_id, kind, ref_id, at, seen, text_json, processed_at)
VALUES (?, ?, ?, ?, ?, 0, ?, ?)
ON CONFLICT(account_id, kind, ref_id) DO NOTHING`,
			itemID, acctID, string(inbox.KindDM), msg.MID, formatTime(at), textJSON, nowStr,
		)
		if err != nil {
			return jobs.Retry(fmt.Errorf("webhook: insert dm inbox_item: %w", err))
		}
		if n, err := res.RowsAffected(); err == nil && n > 0 {
			inserted += int(n)
		}
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE webhook_events SET processed_at = ?, ignored_reason = ? WHERE id = ?`,
		nowStr, ignoredReason, eventID,
	); err != nil {
		return jobs.Retry(fmt.Errorf("webhook: mark ig processed_at: %w", err))
	}

	if err := tx.Commit(); err != nil {
		return jobs.Retry(fmt.Errorf("webhook: commit ig process tx: %w", err))
	}
	committed = true

	if inserted > 0 && deps.Notify != nil {
		deps.Notify.NotifyResourceUpdated(ctx, inbox.ResourceURI)
	}
	return jobs.Done()
}

func resolveIGAccountTx(ctx context.Context, tx *sql.Tx, metaUserID string) (string, bool, error) {
	if metaUserID == "" {
		return "", false, nil
	}
	var acctID string
	err := tx.QueryRowContext(ctx,
		`SELECT id FROM accounts WHERE platform = ? AND meta_user_id = ? LIMIT 1`,
		string(PlatformInstagram), metaUserID,
	).Scan(&acctID)
	if err == nil && acctID != "" {
		return acctID, true, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", false, err
	}
	return "", false, nil
}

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
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

type autoDMContextKey struct{}
type crmHandlerContextKey struct{}

// CRMHandler receives verified Instagram comment and inbound DM webhook events
// asynchronously after X-Hub-Signature-256 verification and webhook_events commit (FR-318, NFR-34-3).
type CRMHandler interface {
	HandleCommentEvent(ctx context.Context, webhookEventID, principalID, accountID string, comment IGCommentEvent) error
	HandleInboundDMEvent(ctx context.Context, webhookEventID, principalID, accountID string, msg IGMessage) error
}

// WithAutoDMEvaluator attaches an optional AutoDMEvaluator to ctx for verified Instagram
// comment webhook processing.
func WithAutoDMEvaluator(ctx context.Context, eval *AutoDMEvaluator) context.Context {
	if eval == nil {
		return ctx
	}
	return context.WithValue(ctx, autoDMContextKey{}, eval)
}

func autoDMFromContext(ctx context.Context) *AutoDMEvaluator {
	if ctx == nil {
		return nil
	}
	eval, _ := ctx.Value(autoDMContextKey{}).(*AutoDMEvaluator)
	return eval
}

// WithCRMHandler attaches an optional CRMHandler to ctx for verified Instagram comment
// and inbound DM webhook processing.
func WithCRMHandler(ctx context.Context, h CRMHandler) context.Context {
	if h == nil {
		return ctx
	}
	return context.WithValue(ctx, crmHandlerContextKey{}, h)
}

func crmHandlerFromContext(ctx context.Context) CRMHandler {
	if ctx == nil {
		return nil
	}
	h, _ := ctx.Value(crmHandlerContextKey{}).(CRMHandler)
	return h
}

// NewProcessHandlerWithAutoDM wraps NewProcessHandler so verified Instagram comment
// webhooks are evaluated by autoDM after X-Hub-Signature-256 HMAC verification has
// already succeeded.
func NewProcessHandlerWithAutoDM(deps ProcessDeps, autoDM *AutoDMEvaluator) jobs.Handler {
	return NewProcessHandlerWithCRM(deps, autoDM, nil)
}

// NewProcessHandlerWithCRM wraps NewProcessHandler so verified Instagram comment and
// inbound DM webhooks are dispatched to crmHandler and legacy autoDM after
// X-Hub-Signature-256 HMAC verification has already succeeded (FR-318, NFR-34-3).
func NewProcessHandlerWithCRM(deps ProcessDeps, autoDM *AutoDMEvaluator, crmHandler CRMHandler) jobs.Handler {
	base := NewProcessHandler(deps)
	if autoDM == nil && crmHandler == nil {
		return base
	}
	return func(ctx context.Context, rec jobs.Record) jobs.Result {
		if autoDM != nil {
			ctx = WithAutoDMEvaluator(ctx, autoDM)
		}
		if crmHandler != nil {
			ctx = WithCRMHandler(ctx, crmHandler)
		}
		return base(ctx, rec)
	}
}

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

	// Dispatch verified inbound DM and comment webhooks to the optional CRM flow engine
	// ONLY after X-Hub-Signature-256 HMAC verification and webhook_events commit.
	crmH := crmHandlerFromContext(ctx)
	autoDM := autoDMFromContext(ctx)

	var comments []IGCommentEvent
	if crmH != nil || autoDM != nil {
		if parsed, cErr := ParseIGComments([]byte(payloadJSON)); cErr == nil {
			comments = parsed
		}
	}

	if crmH != nil {
		for _, msg := range msgs {
			acctID, principalID, found, rErr := resolveIGAccountWithPrincipal(ctx, deps.DB, msg.AccountIGID)
			if rErr != nil || !found {
				continue
			}
			if hErr := crmH.HandleInboundDMEvent(ctx, eventID, principalID, acctID, msg); hErr != nil {
				slog.WarnContext(ctx, "webhook_crm_dm_error", "event_id", eventID, "account_id", acctID, "err", hErr)
			}
		}
		for _, comment := range comments {
			acctID, principalID, found, rErr := resolveIGAccountWithPrincipal(ctx, deps.DB, comment.AccountIGID)
			if rErr != nil || !found {
				continue
			}
			if hErr := crmH.HandleCommentEvent(ctx, eventID, principalID, acctID, comment); hErr != nil {
				slog.WarnContext(ctx, "webhook_crm_comment_error", "event_id", eventID, "account_id", acctID, "err", hErr)
			}
		}
	}

	// Evaluate opt-in AutoDM rules on verified Instagram comment webhooks ONLY after
	// X-Hub-Signature-256 HMAC verification (in NewPostHandler) and webhook_events commit.
	if autoDM != nil && len(comments) > 0 {
		for _, comment := range comments {
			acctID, principalID, found, rErr := resolveIGAccountWithPrincipal(ctx, deps.DB, comment.AccountIGID)
			if rErr != nil || !found {
				continue
			}
			if _, evalErr := autoDM.EvaluateComment(ctx, eventID, principalID, acctID, comment); evalErr != nil {
				slog.WarnContext(ctx, "webhook_autodm_eval_error", "event_id", eventID, "account_id", acctID, "err", evalErr)
			}
		}
	}
	return jobs.Done()
}

func resolveIGAccountWithPrincipal(ctx context.Context, db *store.DB, metaUserID string) (acctID, principalID string, found bool, err error) {
	if db == nil || db.SQL() == nil || metaUserID == "" {
		return "", "", false, nil
	}
	err = db.SQL().QueryRowContext(ctx,
		`SELECT id, principal_id FROM accounts WHERE platform = ? AND meta_user_id = ? LIMIT 1`,
		string(PlatformInstagram), metaUserID,
	).Scan(&acctID, &principalID)
	if err == nil && acctID != "" {
		return acctID, principalID, true, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", "", false, err
	}
	return "", "", false, nil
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

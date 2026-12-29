package crm

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/netguard"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

// Outbound HMAC-SHA256 webhook signature headers (FR-322).
const (
	HeaderEventID      = "X-TIM-Event-ID"
	HeaderTimestamp    = "X-TIM-Timestamp"
	HeaderSignature256 = "X-TIM-Signature-256"
)

// NewOutboxHTTPClient returns a dedicated SSRF-guarded *http.Client for outbound CRM webhook
// delivery: HTTPS only (AllowHTTP: false), 0 redirects (MaxRedirects: 0), 10s timeout, and
// 64 KiB response cap, blocking loopback, RFC1918, link-local, 169.254.169.254, and DNS rebinding.
func NewOutboxHTTPClient(opts ...netguard.Option) *http.Client {
	return netguard.New(netguard.Policy{
		AllowHTTP:       false,
		MaxRedirects:    0,
		MaxRedirectsSet: true,
		MaxBytes:        OutboxMaxResponseBytes,
		Timeout:         OutboxHTTPTimeout,
	}, opts...)
}

// SignWebhookPayload computes the FR-322 HMAC-SHA256 signature header value:
//
//	sha256=<hex(HMAC-SHA256(secret, timestamp + "." + raw_body))>
func SignWebhookPayload(secret []byte, timestampUnix int64, rawBody []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(strconv.FormatInt(timestampUnix, 10)))
	mac.Write([]byte("."))
	mac.Write(rawBody)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// OutboxBackoff returns the exponential retry delay for 1-indexed attempt:
// 15s * 2^(attempt-1) capped at 1h (FR-322).
func OutboxBackoff(attempt int) time.Duration {
	if attempt <= 1 {
		return OutboxBackoffBase
	}
	d := OutboxBackoffBase
	for i := 1; i < attempt; i++ {
		if d >= OutboxBackoffMax/2 {
			return OutboxBackoffMax
		}
		d *= 2
	}
	if d > OutboxBackoffMax {
		return OutboxBackoffMax
	}
	return d
}

// OutboxWorkerOptions configures OutboxWorker.
type OutboxWorkerOptions struct {
	Store      *Store
	Vault      *secrets.Vault
	HTTPClient *http.Client
	Clock      clock.Clock
	Registry   *obs.SecretRegistry
	OwnerID    string
	Lease      time.Duration
	ReadOnly   bool
	// JitterFunc optionally returns a jitter multiplier in [0.0, 0.25] applied to backoff.
	// When nil, crypto/rand jitter in [0.0, 0.20] is used.
	JitterFunc func() float64
}

// OutboxProcessStats reports outcomes from one OutboxWorker.ProcessOnce batch.
type OutboxProcessStats struct {
	Claimed    int
	Delivered  int
	Retried    int
	DeadLetter int
	Halted     bool
}

// OutboxWorker claims due crm_webhook_outbox rows (PostgreSQL 17 FOR UPDATE SKIP LOCKED
// RETURNING / SQLite _txlock=immediate) and delivers HMAC-SHA256 signed HTTPS webhooks via netguard.
type OutboxWorker struct {
	store      *Store
	vault      *secrets.Vault
	httpClient *http.Client
	clk        clock.Clock
	reg        *obs.SecretRegistry
	ownerID    string
	lease      time.Duration
	readOnly   bool
	jitterFn   func() float64
}

// NewOutboxWorker constructs an OutboxWorker from opts.
func NewOutboxWorker(opts OutboxWorkerOptions) *OutboxWorker {
	clk := opts.Clock
	if clk == nil {
		clk = clock.Real{}
	}
	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = NewOutboxHTTPClient()
	}
	reg := opts.Registry
	if reg == nil {
		reg = obs.DefaultRegistry()
	}
	ownerID := strings.TrimSpace(opts.OwnerID)
	if ownerID == "" {
		ownerID = jobs.DefaultOwnerID(nil)
	}
	lease := opts.Lease
	if lease <= 0 {
		lease = 2 * time.Minute
	}
	return &OutboxWorker{
		store:      opts.Store,
		vault:      opts.Vault,
		httpClient: httpClient,
		clk:        clk,
		reg:        reg,
		ownerID:    ownerID,
		lease:      lease,
		readOnly:   opts.ReadOnly,
		jitterFn:   opts.JitterFunc,
	}
}

// JobHandler returns a jobs.Handler for JobKindCRMOutbox ("crm.outbox").
func (w *OutboxWorker) JobHandler() jobs.Handler {
	return func(ctx context.Context, _ jobs.Record) jobs.Result {
		if _, err := w.ProcessOnce(ctx, 25); err != nil {
			return jobs.Retry(err)
		}
		return jobs.Done()
	}
}

// EnqueueOutbox inserts a single encrypted outbox item directly (useful for standalone tests
// or manual triggers outside TransitionSessionCAS).
func (s *Store) EnqueueOutbox(ctx context.Context, principalID, accountID, contactID, flowID, sessionID string, in OutboxEnqueueInput) (OutboxItem, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return OutboxItem{}, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	env, err := s.requireEnvelope()
	if err != nil {
		return OutboxItem{}, err
	}
	id := s.ids.New("obx")
	ct, err := env.Seal(ctx, in.PayloadPlain, outboxPayloadAAD(id))
	if err != nil {
		return OutboxItem{}, err
	}
	kekID, _ := secrets.ExtractKEKID(ct)
	preset, err := NormalizePreset(in.Preset)
	if err != nil {
		return OutboxItem{}, err
	}
	maxAttempts := in.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = DefaultOutboxMaxAttempts
	}
	nowStr := formatTime(s.now())

	_, err = s.db.SQL().ExecContext(ctx, `
INSERT INTO crm_webhook_outbox (
	id, principal_id, account_id, contact_id, flow_id, session_id,
	idempotency_key, url, preset, secret_vault_key, payload_ct, kek_id,
	status, attempts, max_attempts, next_attempt_at, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?)
ON CONFLICT(idempotency_key) DO NOTHING`,
		id, principalID, accountID, contactID, flowID, sessionID,
		in.IdempotencyKey, in.URL, preset, in.SecretVaultKey, ct, kekID,
		string(OutboxPending), maxAttempts, nowStr, nowStr, nowStr,
	)
	if err != nil {
		return OutboxItem{}, fmt.Errorf("crm: enqueue outbox: %w", err)
	}
	return s.GetOutboxItem(ctx, principalID, id)
}

// GetOutboxItem loads one outbox row (without decrypting payload_ct) scoped to principalID.
func (s *Store) GetOutboxItem(ctx context.Context, principalID, outboxID string) (OutboxItem, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return OutboxItem{}, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	var (
		item      OutboxItem
		statusStr string
		payloadCT []byte
		kekID     string
	)
	err := s.db.SQL().QueryRowContext(ctx, `
SELECT id, principal_id, account_id, contact_id, flow_id, session_id,
       idempotency_key, url, preset, secret_vault_key, payload_ct, kek_id,
       status, attempts, max_attempts, next_attempt_at, lease_owner, lease_until,
       last_error, delivered_at, created_at, updated_at
FROM crm_webhook_outbox
WHERE id = ? AND principal_id = ?`, strings.TrimSpace(outboxID), strings.TrimSpace(principalID)).Scan(
		&item.ID, &item.PrincipalID, &item.AccountID, &item.ContactID, &item.FlowID, &item.SessionID,
		&item.IdempotencyKey, &item.URL, &item.Preset, &item.SecretVaultKey, &payloadCT, &kekID,
		&statusStr, &item.Attempts, &item.MaxAttempts, &item.NextAttemptAt, &item.LeaseOwner, &item.LeaseUntil,
		&item.LastError, &item.DeliveredAt, &item.CreatedAt, &item.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return OutboxItem{}, errs.New(errs.CodeNotFound, "outbox item not found")
	}
	if err != nil {
		return OutboxItem{}, fmt.Errorf("crm: get outbox item: %w", err)
	}
	item.Status = OutboxStatus(statusStr)
	return item, nil
}

// ListDLQ lists dead-letter webhook outbox items owned by principalID.
func (s *Store) ListDLQ(ctx context.Context, principalID string, limit int) ([]OutboxItem, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return nil, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.SQL().QueryContext(ctx, `
SELECT id, principal_id, account_id, contact_id, flow_id, session_id,
       idempotency_key, url, preset, secret_vault_key,
       status, attempts, max_attempts, next_attempt_at, lease_owner, lease_until,
       last_error, delivered_at, created_at, updated_at
FROM crm_webhook_outbox
WHERE principal_id = ? AND status = ?
ORDER BY updated_at DESC, id DESC
LIMIT ?`, strings.TrimSpace(principalID), string(OutboxDeadLetter), limit)
	if err != nil {
		return nil, fmt.Errorf("crm: list dlq: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]OutboxItem, 0)
	for rows.Next() {
		var (
			item      OutboxItem
			statusStr string
		)
		if err := rows.Scan(
			&item.ID, &item.PrincipalID, &item.AccountID, &item.ContactID, &item.FlowID, &item.SessionID,
			&item.IdempotencyKey, &item.URL, &item.Preset, &item.SecretVaultKey,
			&statusStr, &item.Attempts, &item.MaxAttempts, &item.NextAttemptAt, &item.LeaseOwner, &item.LeaseUntil,
			&item.LastError, &item.DeliveredAt, &item.CreatedAt, &item.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("crm: scan dlq row: %w", err)
		}
		item.Status = OutboxStatus(statusStr)
		out = append(out, item)
	}
	return out, rows.Err()
}

// ReplayDLQ resets a dead-letter outbox row back to pending with attempts=0 and records a
// PII-free crm.outbox_replay audit entry.
func (s *Store) ReplayDLQ(ctx context.Context, principalID, outboxID, actor string) (OutboxItem, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return OutboxItem{}, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	pid := strings.TrimSpace(principalID)
	oid := strings.TrimSpace(outboxID)
	now := s.now()
	nowStr := formatTime(now)

	res, err := s.db.SQL().ExecContext(ctx, `
UPDATE crm_webhook_outbox
SET status = ?, attempts = 0, next_attempt_at = ?, lease_owner = '', lease_until = '',
    last_error = '', updated_at = ?
WHERE id = ? AND principal_id = ? AND status = ?`,
		string(OutboxPending), nowStr, nowStr, oid, pid, string(OutboxDeadLetter),
	)
	if err != nil {
		return OutboxItem{}, fmt.Errorf("crm: replay dlq: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return OutboxItem{}, errs.New(errs.CodeNotFound, "dead-letter outbox item not found")
	}
	item, err := s.GetOutboxItem(ctx, pid, oid)
	if err != nil {
		return OutboxItem{}, err
	}
	if s.auditLog != nil {
		_, _ = s.auditLog.Append(ctx, audit.Entry{
			At:          now,
			PrincipalID: pid,
			Actor:       nonEmptyActor(actor, pid),
			Action:      ActOutboxReplay,
			Target:      item.AccountID,
			Detail: map[string]any{
				"outbox_id":       item.ID,
				"idempotency_key": item.IdempotencyKey,
			},
		})
	}
	return item, nil
}

// ProcessOnce claims up to limit due outbox rows and delivers each via netguard + HMAC-SHA256.
// Halts immediately with 0 claims and 0 HTTP calls when --readonly is true.
func (w *OutboxWorker) ProcessOnce(ctx context.Context, limit int) (OutboxProcessStats, error) {
	if w == nil || w.store == nil || w.store.db == nil {
		return OutboxProcessStats{Halted: true}, nil
	}
	if w.readOnly {
		return OutboxProcessStats{Halted: true}, nil
	}
	if limit <= 0 {
		limit = 25
	}

	items, err := w.claimBatch(ctx, limit)
	if err != nil {
		return OutboxProcessStats{}, err
	}
	stats := OutboxProcessStats{Claimed: len(items)}
	for _, item := range items {
		outcome, dErr := w.deliverItem(ctx, item)
		if dErr != nil {
			return stats, dErr
		}
		switch outcome {
		case OutboxDelivered:
			stats.Delivered++
		case OutboxPending:
			stats.Retried++
		case OutboxDeadLetter:
			stats.DeadLetter++
		case OutboxDelivering, OutboxCancelled:
			// Terminal cancellation or in-flight lease requires no counter increment.
		}
	}
	return stats, nil
}

func (w *OutboxWorker) claimBatch(ctx context.Context, limit int) ([]OutboxItem, error) {
	now := w.clk.Now().UTC()
	nowStr := formatTime(now)
	leaseUntilStr := formatTime(now.Add(w.lease))

	if w.store.db.Dialect() == "postgres" {
		return w.claimBatchPostgres(ctx, limit, nowStr, leaseUntilStr)
	}
	for attempt := 0; attempt < 5; attempt++ {
		items, err := w.claimBatchSQLite(ctx, limit, nowStr, leaseUntilStr)
		if err != nil && store.IsRetryable(err) {
			continue
		}
		return items, err
	}
	return nil, store.ErrBusy
}

func (w *OutboxWorker) claimBatchPostgres(ctx context.Context, limit int, nowStr, leaseUntilStr string) ([]OutboxItem, error) {
	rows, err := w.store.db.SQL().QueryContext(ctx, `
WITH due AS (
	SELECT id FROM crm_webhook_outbox
	WHERE (status = 'pending' AND next_attempt_at <= ?)
	   OR (status = 'delivering' AND lease_until <= ?)
	ORDER BY next_attempt_at ASC, id ASC
	LIMIT ?
	FOR UPDATE SKIP LOCKED
)
UPDATE crm_webhook_outbox o
SET status = 'delivering',
    attempts = o.attempts + 1,
    lease_owner = ?,
    lease_until = ?,
    updated_at = ?
FROM due
WHERE o.id = due.id
RETURNING o.id, o.principal_id, o.account_id, o.contact_id, o.flow_id, o.session_id,
          o.idempotency_key, o.url, o.preset, o.secret_vault_key, o.payload_ct,
          o.status, o.attempts, o.max_attempts, o.next_attempt_at, o.lease_owner, o.lease_until,
          o.last_error, o.delivered_at, o.created_at, o.updated_at`,
		nowStr, nowStr, limit, w.ownerID, leaseUntilStr, nowStr,
	)
	if err != nil {
		return nil, fmt.Errorf("crm: claim outbox pg: %w", err)
	}
	defer func() { _ = rows.Close() }()

	return w.scanClaimedRows(ctx, rows)
}

func (w *OutboxWorker) claimBatchSQLite(ctx context.Context, limit int, nowStr, leaseUntilStr string) ([]OutboxItem, error) {
	tx, err := w.store.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("crm: begin outbox claim tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	rows, err := tx.QueryContext(ctx, `
SELECT id, principal_id, account_id, contact_id, flow_id, session_id,
       idempotency_key, url, preset, secret_vault_key, payload_ct,
       status, attempts, max_attempts, next_attempt_at, lease_owner, lease_until,
       last_error, delivered_at, created_at, updated_at
FROM crm_webhook_outbox
WHERE (status = 'pending' AND next_attempt_at <= ?)
   OR (status = 'delivering' AND lease_until <= ?)
ORDER BY next_attempt_at ASC, id ASC
LIMIT ?`, nowStr, nowStr, limit)
	if err != nil {
		return nil, fmt.Errorf("crm: select due outbox sqlite: %w", err)
	}
	items, scanErr := w.scanClaimedRows(ctx, rows)
	_ = rows.Close()
	if scanErr != nil {
		return nil, scanErr
	}

	for i := range items {
		items[i].Status = OutboxDelivering
		items[i].Attempts++
		items[i].LeaseOwner = w.ownerID
		items[i].LeaseUntil = leaseUntilStr
		items[i].UpdatedAt = nowStr
		if _, err := tx.ExecContext(ctx, `
UPDATE crm_webhook_outbox
SET status = 'delivering',
    attempts = ?,
    lease_owner = ?,
    lease_until = ?,
    updated_at = ?
WHERE id = ?`,
			items[i].Attempts, w.ownerID, leaseUntilStr, nowStr, items[i].ID,
		); err != nil {
			return nil, fmt.Errorf("crm: mark outbox delivering sqlite: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("crm: commit outbox claim sqlite: %w", err)
	}
	committed = true
	return items, nil
}

func (w *OutboxWorker) scanClaimedRows(ctx context.Context, rows *sql.Rows) ([]OutboxItem, error) {
	var out []OutboxItem
	for rows.Next() {
		var (
			item      OutboxItem
			payloadCT []byte
			statusStr string
		)
		if err := rows.Scan(
			&item.ID, &item.PrincipalID, &item.AccountID, &item.ContactID, &item.FlowID, &item.SessionID,
			&item.IdempotencyKey, &item.URL, &item.Preset, &item.SecretVaultKey, &payloadCT,
			&statusStr, &item.Attempts, &item.MaxAttempts, &item.NextAttemptAt, &item.LeaseOwner, &item.LeaseUntil,
			&item.LastError, &item.DeliveredAt, &item.CreatedAt, &item.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("crm: scan outbox item: %w", err)
		}
		item.Status = OutboxStatus(statusStr)
		if len(payloadCT) > 0 && w.store.env != nil {
			plain, err := w.store.env.Open(ctx, payloadCT, outboxPayloadAAD(item.ID))
			if err != nil {
				return nil, fmt.Errorf("crm: decrypt outbox payload: %w", err)
			}
			item.PayloadPlain = plain
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (w *OutboxWorker) deliverItem(ctx context.Context, item OutboxItem) (OutboxStatus, error) {
	now := w.clk.Now().UTC()
	if len(item.PayloadPlain) == 0 {
		return w.finalizeDeadLetter(ctx, item, "empty_or_erased_payload", now)
	}

	var signingSecret []byte
	if key := strings.TrimSpace(item.SecretVaultKey); key != "" {
		vault := w.vault
		if vault == nil {
			vault = w.store.vault
		}
		if vault == nil {
			return w.finalizeRetryOrDLQ(ctx, item, "vault_unconfigured", now)
		}
		sec, err := vault.Get(ctx, key)
		if err != nil {
			if errors.Is(err, secrets.ErrNotFound) {
				return w.finalizeDeadLetter(ctx, item, "signing_secret_not_found", now)
			}
			return w.finalizeRetryOrDLQ(ctx, item, "signing_secret_unavailable", now)
		}
		defer clear(sec)
		signingSecret = sec
		if w.reg != nil {
			w.reg.Register(string(sec))
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, item.URL, bytes.NewReader(item.PayloadPlain))
	if err != nil {
		return w.finalizeDeadLetter(ctx, item, "invalid_request_url", now)
	}
	tsUnix := now.Unix()
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(HeaderEventID, item.IdempotencyKey)
	req.Header.Set(HeaderTimestamp, strconv.FormatInt(tsUnix, 10))
	if len(signingSecret) > 0 {
		req.Header.Set(HeaderSignature256, SignWebhookPayload(signingSecret, tsUnix, item.PayloadPlain))
	}

	resp, err := w.httpClient.Do(req)
	if err != nil {
		if de, ok := errs.As(err); ok && de.Code == errs.CodeURLBlocked {
			reason := "url_blocked"
			if r, ok := de.Details["reason"].(string); ok && r != "" {
				reason = "url_blocked:" + r
			}
			return w.finalizeDeadLetter(ctx, item, reason, now)
		}
		return w.finalizeRetryOrDLQ(ctx, item, "network_error", now)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, OutboxMaxResponseBytes))
		_ = resp.Body.Close()
	}()

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return w.finalizeDelivered(ctx, item, now)
	case resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != http.StatusRequestTimeout && resp.StatusCode != http.StatusTooManyRequests:
		return w.finalizeDeadLetter(ctx, item, fmt.Sprintf("http_%d", resp.StatusCode), now)
	default:
		return w.finalizeRetryOrDLQ(ctx, item, fmt.Sprintf("http_%d", resp.StatusCode), now)
	}
}

func (w *OutboxWorker) finalizeDelivered(ctx context.Context, item OutboxItem, now time.Time) (OutboxStatus, error) {
	nowStr := formatTime(now)
	_, err := w.store.db.SQL().ExecContext(ctx, `
UPDATE crm_webhook_outbox
SET status = ?, delivered_at = ?, last_error = '', lease_owner = '', lease_until = '', updated_at = ?
WHERE id = ? AND lease_owner = ?`,
		string(OutboxDelivered), nowStr, nowStr, item.ID, w.ownerID,
	)
	if err != nil {
		return "", fmt.Errorf("crm: mark outbox delivered: %w", err)
	}
	return OutboxDelivered, nil
}

func (w *OutboxWorker) finalizeDeadLetter(ctx context.Context, item OutboxItem, errCode string, now time.Time) (OutboxStatus, error) {
	nowStr := formatTime(now)
	_, err := w.store.db.SQL().ExecContext(ctx, `
UPDATE crm_webhook_outbox
SET status = ?, last_error = ?, lease_owner = '', lease_until = '', updated_at = ?
WHERE id = ? AND lease_owner = ?`,
		string(OutboxDeadLetter), sanitizeOutboxError(errCode, w.reg), nowStr, item.ID, w.ownerID,
	)
	if err != nil {
		return "", fmt.Errorf("crm: mark outbox dead_letter: %w", err)
	}
	return OutboxDeadLetter, nil
}

func (w *OutboxWorker) finalizeRetryOrDLQ(ctx context.Context, item OutboxItem, errCode string, now time.Time) (OutboxStatus, error) {
	maxAttempts := item.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = DefaultOutboxMaxAttempts
	}
	if item.Attempts >= maxAttempts {
		return w.finalizeDeadLetter(ctx, item, errCode, now)
	}

	delay := OutboxBackoff(item.Attempts)
	jitterFrac := w.nextJitter()
	if jitterFrac > 0 {
		jitter := time.Duration(float64(delay) * jitterFrac)
		delay += jitter
		if delay > OutboxBackoffMax {
			delay = OutboxBackoffMax
		}
	}
	nextAtStr := formatTime(now.Add(delay))
	nowStr := formatTime(now)

	_, err := w.store.db.SQL().ExecContext(ctx, `
UPDATE crm_webhook_outbox
SET status = ?, next_attempt_at = ?, last_error = ?, lease_owner = '', lease_until = '', updated_at = ?
WHERE id = ? AND lease_owner = ?`,
		string(OutboxPending), nextAtStr, sanitizeOutboxError(errCode, w.reg), nowStr, item.ID, w.ownerID,
	)
	if err != nil {
		return "", fmt.Errorf("crm: schedule outbox retry: %w", err)
	}
	return OutboxPending, nil
}

func (w *OutboxWorker) nextJitter() float64 {
	if w.jitterFn != nil {
		j := w.jitterFn()
		if j < 0 {
			return 0
		}
		if j > 0.25 {
			return 0.25
		}
		return j
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0
	}
	v := binary.LittleEndian.Uint64(b[:]) % 200
	return float64(v) / 1000.0 // [0.000, 0.199]
}

func sanitizeOutboxError(s string, reg *obs.SecretRegistry) string {
	clean := strings.TrimSpace(s)
	if reg != nil {
		clean = reg.RedactString(clean)
	}
	if len(clean) > 128 {
		clean = clean[:128]
	}
	return clean
}

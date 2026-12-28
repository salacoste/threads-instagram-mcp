package confirm

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const (
	// ApprovalLinkTokenBytes is the entropy length of an approval-link token (256 bits -> 43 base64url chars).
	ApprovalLinkTokenBytes = 32

	// DefaultApprovalLinkTTL is the fallback TTL when op.ExpiresAt is zero (15m, OQ-11).
	DefaultApprovalLinkTTL = 15 * time.Minute

	linkTimeLayout = "2006-01-02T15:04:05.000000000Z"
)

// LinkRecord represents a persisted row in the approval_links table.
type LinkRecord struct {
	TokenHash string
	OpID      string
	ExpiresAt time.Time
	UsedAt    time.Time
}

// LinkOption configures a LinkIssuer.
type LinkOption func(*LinkIssuer)

// WithLinkRand overrides the entropy source used to mint approval-link tokens.
func WithLinkRand(r io.Reader) LinkOption {
	return func(l *LinkIssuer) {
		if r != nil {
			l.rand = r
		}
	}
}

// WithLinkAudit attaches an audit log that records approval_link_issued events (without the raw token).
func WithLinkAudit(a *audit.Log) LinkOption {
	return func(l *LinkIssuer) {
		l.audit = a
	}
}

// LinkIssuer mints, looks up, and single-use consumes remote approval-link capabilities (STORY-12-01).
type LinkIssuer struct {
	db        *store.DB
	clk       clock.Clock
	publicURL string
	reg       *obs.SecretRegistry
	rand      io.Reader
	audit     *audit.Log
}

// NewLinkIssuer constructs a LinkIssuer backed by db, clk, publicURL, and SecretRegistry.
func NewLinkIssuer(db *store.DB, clk clock.Clock, publicURL string, reg *obs.SecretRegistry, opts ...LinkOption) *LinkIssuer {
	if clk == nil {
		clk = clock.Real{}
	}
	if reg == nil {
		reg = obs.DefaultRegistry()
	}
	l := &LinkIssuer{
		db:        db,
		clk:       clk,
		publicURL: strings.TrimRight(strings.TrimSpace(publicURL), "/"),
		reg:       reg,
		rand:      rand.Reader,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(l)
		}
	}
	return l
}

// HashToken returns the lowercase hex-encoded SHA-256 digest of raw.
func HashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// Issue generates a 256-bit cryptographically random base64url token, registers it in
// SecretRegistry, stores only sha256(token) in approval_links, and returns the raw token,
// full approval URL ({publicURL}/approve/{token}), and expiry timestamp.
func (l *LinkIssuer) Issue(ctx context.Context, op domain.Operation) (rawToken, approvalURL string, expiresAt time.Time, err error) {
	if l == nil || l.db == nil || l.clk == nil {
		return "", "", time.Time{}, errs.New(errs.CodeInternal, "approval link issuer is not initialized")
	}
	if strings.TrimSpace(op.ID) == "" {
		return "", "", time.Time{}, errs.InvalidArgument("op_id", "operation id is required")
	}

	rnd := l.rand
	if rnd == nil {
		rnd = rand.Reader
	}
	buf := make([]byte, ApprovalLinkTokenBytes)
	if _, err := io.ReadFull(rnd, buf); err != nil {
		return "", "", time.Time{}, fmt.Errorf("confirm: generate approval link token: %w", err)
	}
	rawToken = base64.RawURLEncoding.EncodeToString(buf)

	// Register the raw token so logs, JSON, and audit details automatically redact it.
	obs.DefaultRegistry().Register(rawToken)
	if l.reg != nil && l.reg != obs.DefaultRegistry() {
		l.reg.Register(rawToken)
	}

	if !op.ExpiresAt.IsZero() {
		expiresAt = op.ExpiresAt.UTC()
	} else {
		expiresAt = l.clk.Now().UTC().Add(DefaultApprovalLinkTTL)
	}

	tokenHash := HashToken(rawToken)
	_, err = l.db.SQL().ExecContext(ctx, `
		INSERT INTO approval_links (token_hash, op_id, expires_at, used_at)
		VALUES (?, ?, ?, '')
	`, tokenHash, op.ID, expiresAt.Format(linkTimeLayout))
	if err != nil {
		return "", "", time.Time{}, fmt.Errorf("confirm: persist approval link for %s: %w", op.ID, err)
	}

	if l.audit != nil {
		if _, auditErr := l.audit.Append(ctx, audit.Entry{
			At:          l.clk.Now().UTC(),
			PrincipalID: op.PrincipalID,
			Actor:       "system",
			Action:      "approval_link_issued",
			Target:      op.ID,
			OpID:        op.ID,
			Detail: map[string]any{
				"op_id":      op.ID,
				"expires_at": expiresAt.UTC().Format(time.RFC3339),
			},
		}); auditErr != nil {
			return "", "", time.Time{}, fmt.Errorf("confirm: audit approval link issued for %s: %w", op.ID, auditErr)
		}
	}

	approvalURL = l.publicURL + "/approve/" + rawToken
	return rawToken, approvalURL, expiresAt, nil
}

// Lookup fetches the approval_links row for rawToken using constant-time hash comparison.
func (l *LinkIssuer) Lookup(ctx context.Context, rawToken string) (LinkRecord, error) {
	if l == nil || l.db == nil {
		return LinkRecord{}, errs.New(errs.CodeInternal, "approval link issuer is not initialized")
	}
	if strings.TrimSpace(rawToken) == "" {
		return LinkRecord{}, errs.New(errs.CodeNotFound, "approval link not found")
	}

	hash := HashToken(rawToken)
	var (
		storedHash string
		opID       string
		expiresStr string
		usedStr    string
	)
	err := l.db.SQL().QueryRowContext(ctx, `
		SELECT token_hash, op_id, expires_at, used_at
		FROM approval_links
		WHERE token_hash = ?
	`, hash).Scan(&storedHash, &opID, &expiresStr, &usedStr)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return LinkRecord{}, errs.New(errs.CodeNotFound, "approval link not found")
		}
		return LinkRecord{}, fmt.Errorf("confirm: lookup approval link: %w", err)
	}
	if subtle.ConstantTimeCompare([]byte(storedHash), []byte(hash)) != 1 {
		return LinkRecord{}, errs.New(errs.CodeNotFound, "approval link not found")
	}

	expiresAt, err := parseLinkTime(expiresStr)
	if err != nil {
		return LinkRecord{}, fmt.Errorf("confirm: parse approval link expires_at: %w", err)
	}
	usedAt, err := parseLinkTime(usedStr)
	if err != nil {
		return LinkRecord{}, fmt.Errorf("confirm: parse approval link used_at: %w", err)
	}
	return LinkRecord{
		TokenHash: storedHash,
		OpID:      opID,
		ExpiresAt: expiresAt,
		UsedAt:    usedAt,
	}, nil
}

// Consume atomically validates and marks the approval link for rawToken as used (single-use CAS)
// and mints a valid Approval with channel ChannelApprovalLink ("approval_link") inside package confirm.
func (l *LinkIssuer) Consume(ctx context.Context, rawToken, principalID string, op domain.Operation) (Approval, error) {
	if l == nil || l.db == nil || l.clk == nil {
		return Approval{}, errs.New(errs.CodeInternal, "approval link issuer is not initialized")
	}
	if strings.TrimSpace(rawToken) == "" {
		return Approval{}, errs.New(errs.CodeNotFound, "approval link not found")
	}
	if op.ID == "" || op.PayloadDigest == "" {
		return Approval{}, errs.New(errs.CodeConfirmationMismatch, "operation is missing id or payload digest")
	}
	if principalID != op.PrincipalID {
		return Approval{}, errs.New(
			errs.CodeConfirmationDenied,
			"approval belongs to another principal",
			errs.WithDetails{"reason": "foreign_principal"},
		)
	}

	now := l.clk.Now().UTC()
	hash := HashToken(rawToken)

	tx, err := l.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return Approval{}, fmt.Errorf("confirm: begin consume tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	var (
		storedHash string
		rowOpID    string
		expiresStr string
		usedStr    string
	)
	err = tx.QueryRowContext(ctx, `
		SELECT token_hash, op_id, expires_at, used_at
		FROM approval_links
		WHERE token_hash = ?
	`, hash).Scan(&storedHash, &rowOpID, &expiresStr, &usedStr)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Approval{}, errs.New(errs.CodeNotFound, "approval link not found")
		}
		return Approval{}, fmt.Errorf("confirm: select approval link for consume: %w", err)
	}
	if subtle.ConstantTimeCompare([]byte(storedHash), []byte(hash)) != 1 {
		return Approval{}, errs.New(errs.CodeNotFound, "approval link not found")
	}
	if rowOpID != op.ID {
		return Approval{}, errs.New(errs.CodeConfirmationMismatch, "approval link does not match operation")
	}
	if usedStr != "" {
		return Approval{}, errs.New(errs.CodeApprovalUsed, "approval link has already been used")
	}

	expiresAt, err := parseLinkTime(expiresStr)
	if err != nil {
		return Approval{}, fmt.Errorf("confirm: parse approval link expiry: %w", err)
	}
	if !now.Before(expiresAt) || (!op.ExpiresAt.IsZero() && !now.Before(op.ExpiresAt.UTC())) {
		return Approval{}, errs.New(errs.CodeApprovalExpired, "approval link has expired")
	}
	if op.Phase != domain.PREPARED {
		if op.Phase == domain.EXPIRED {
			return Approval{}, errs.New(errs.CodeApprovalExpired, "operation has expired")
		}
		return Approval{}, errs.New(errs.CodeApprovalUsed, "operation is no longer pending approval")
	}

	res, err := tx.ExecContext(ctx, `
		UPDATE approval_links
		SET used_at = ?
		WHERE token_hash = ? AND used_at = ''
	`, now.Format(linkTimeLayout), hash)
	if err != nil {
		return Approval{}, fmt.Errorf("confirm: mark approval link used: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Approval{}, fmt.Errorf("confirm: approval link rows affected: %w", err)
	}
	if n != 1 {
		return Approval{}, errs.New(errs.CodeApprovalUsed, "approval link has already been used")
	}

	if err := tx.Commit(); err != nil {
		return Approval{}, fmt.Errorf("confirm: commit approval link consume: %w", err)
	}
	committed = true

	return newApproval(op.ID, op.PayloadDigest, op.PrincipalID, string(ChannelApprovalLink), now), nil
}

// MarkUsed atomically marks an unused, non-expired approval link as used (e.g. on human rejection).
func (l *LinkIssuer) MarkUsed(ctx context.Context, rawToken string) error {
	if l == nil || l.db == nil || l.clk == nil {
		return errs.New(errs.CodeInternal, "approval link issuer is not initialized")
	}
	if strings.TrimSpace(rawToken) == "" {
		return errs.New(errs.CodeNotFound, "approval link not found")
	}

	now := l.clk.Now().UTC()
	hash := HashToken(rawToken)

	tx, err := l.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("confirm: begin mark_used tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	var (
		storedHash string
		expiresStr string
		usedStr    string
	)
	err = tx.QueryRowContext(ctx, `
		SELECT token_hash, expires_at, used_at
		FROM approval_links
		WHERE token_hash = ?
	`, hash).Scan(&storedHash, &expiresStr, &usedStr)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return errs.New(errs.CodeNotFound, "approval link not found")
		}
		return fmt.Errorf("confirm: select approval link for mark_used: %w", err)
	}
	if subtle.ConstantTimeCompare([]byte(storedHash), []byte(hash)) != 1 {
		return errs.New(errs.CodeNotFound, "approval link not found")
	}
	if usedStr != "" {
		return errs.New(errs.CodeApprovalUsed, "approval link has already been used")
	}
	expiresAt, err := parseLinkTime(expiresStr)
	if err != nil {
		return fmt.Errorf("confirm: parse approval link expiry: %w", err)
	}
	if !now.Before(expiresAt) {
		return errs.New(errs.CodeApprovalExpired, "approval link has expired")
	}

	res, err := tx.ExecContext(ctx, `
		UPDATE approval_links
		SET used_at = ?
		WHERE token_hash = ? AND used_at = ''
	`, now.Format(linkTimeLayout), hash)
	if err != nil {
		return fmt.Errorf("confirm: update approval link used_at: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("confirm: mark_used rows affected: %w", err)
	}
	if n != 1 {
		return errs.New(errs.CodeApprovalUsed, "approval link has already been used")
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("confirm: commit mark_used tx: %w", err)
	}
	committed = true
	return nil
}

// SealApproved seals a verified human Approval (e.g. from approval_link) into an opaque,
// HMAC-authenticated ScheduledGrant for handoff to a background execute_approved job (STORY-12-03).
func SealApproved(codec *StateCodec, approval Approval, op domain.Operation) (ScheduledGrant, error) {
	return SealScheduled(codec, approval, op)
}

// OpenApproved verifies an HMAC-authenticated grant sealed by SealApproved against op and now,
// minting a valid Approval inside package confirm while preserving its original approval channel
// (defaulting to ChannelApprovalLink).
func OpenApproved(codec *StateCodec, grant ScheduledGrant, op domain.Operation, now time.Time) (Approval, error) {
	if codec == nil || len(codec.key) == 0 {
		return Approval{}, mismatchErr("approved grant codec is not configured")
	}
	claims, err := decodeScheduledGrant(codec.key, grant)
	if err != nil {
		return Approval{}, err
	}
	if claims.opID == "" || claims.digest == "" ||
		claims.opID != op.ID ||
		claims.digest != op.PayloadDigest ||
		claims.principal != op.PrincipalID {
		return Approval{}, mismatchErr("approved grant does not match operation digest or principal")
	}
	if !claims.expiresAt.IsZero() && !now.IsZero() && !now.UTC().Before(claims.expiresAt) {
		return Approval{}, mismatchErr("approved grant has expired")
	}
	ch := claims.approvedChannel
	if ch == "" {
		ch = string(ChannelApprovalLink)
	}
	return newApproval(op.ID, op.PayloadDigest, op.PrincipalID, ch, claims.approvedAt), nil
}

func parseLinkTime(s string) (time.Time, error) {
	if strings.TrimSpace(s) == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

package webui

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/idgen"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const (
	// DefaultReviewLinkTTL is the default validity window for a remote client review link (72h).
	DefaultReviewLinkTTL = 72 * time.Hour

	// MaxReviewLinkTTL is the maximum permitted validity window for a client review link (30d).
	MaxReviewLinkTTL = 30 * 24 * time.Hour

	// MaxReviewLinkOpIDs caps the number of operations scoped to a single review link.
	MaxReviewLinkOpIDs = 50

	// MaxReviewLabelBytes caps the human label attached to a review link.
	MaxReviewLabelBytes = 200

	reviewSortableTimeLayout = "2006-01-02T15:04:05.000000000Z"
)

// ReviewLink represents a revocable, expiring external client review link stored in
// studio_review_links. The raw token is NEVER persisted and NEVER serialized on list/get.
type ReviewLink struct {
	ID                  string   `json:"id"`
	PrincipalID         string   `json:"-"`
	TokenHash           string   `json:"-"`
	OpIDs               []string `json:"op_ids"`
	Label               string   `json:"label"`
	AllowApprove        bool     `json:"allow_approve"`
	AllowRequestChanges bool     `json:"allow_request_changes"`
	ExpiresAt           string   `json:"expires_at"`
	RevokedAt           string   `json:"revoked_at,omitempty"`
	CreatedAt           string   `json:"created_at"`
	Status              string   `json:"status"` // "active" | "revoked" | "expired"
}

// ReviewLinkCreateInput specifies the parameters for minting a new client review link.
type ReviewLinkCreateInput struct {
	PrincipalID         string
	OpIDs               []string
	Label               string
	AllowApprove        bool
	AllowRequestChanges bool
	TTL                 time.Duration
}

// ReviewLinkStore persists and validates remote agency client review links on both
// SQLite WAL and PostgreSQL 17.
type ReviewLinkStore struct {
	db  *store.DB
	clk clock.Clock
	ids idgen.IDGen
	reg *obs.SecretRegistry
}

// NewReviewLinkStore constructs a ReviewLinkStore backed by db.
func NewReviewLinkStore(db *store.DB, clk clock.Clock, ids idgen.IDGen, reg *obs.SecretRegistry) *ReviewLinkStore {
	if clk == nil {
		clk = clock.Real{}
	}
	if ids == nil {
		ids = idgen.NewULID(clk, nil)
	}
	if reg == nil {
		reg = obs.DefaultRegistry()
	}
	return &ReviewLinkStore{
		db:  db,
		clk: clk,
		ids: ids,
		reg: reg,
	}
}

func (s *ReviewLinkStore) now() time.Time {
	if s == nil || s.clk == nil {
		return clock.Real{}.Now().UTC()
	}
	return s.clk.Now().UTC()
}

func (s *ReviewLinkStore) registerSecret(raw string) {
	obs.DefaultRegistry().Register(raw)
	if s.reg != nil && s.reg != obs.DefaultRegistry() {
		s.reg.Register(raw)
	}
}

// Create mints a 256-bit crypto-random token, persists ONLY its SHA-256 token_hash in
// studio_review_links, and returns the ReviewLink metadata plus the raw token ONCE.
func (s *ReviewLinkStore) Create(ctx context.Context, in ReviewLinkCreateInput) (ReviewLink, string, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return ReviewLink{}, "", errs.New(errs.CodeUnavailable, "review link store is not configured")
	}

	principalID := strings.TrimSpace(in.PrincipalID)
	if principalID == "" {
		return ReviewLink{}, "", errs.InvalidArgument("principal_id", "principal_id is required")
	}

	opIDs := dedupeNonEmptyStrings(in.OpIDs)
	if len(opIDs) == 0 {
		return ReviewLink{}, "", errs.InvalidArgument("op_ids", "at least one op_id is required")
	}
	if len(opIDs) > MaxReviewLinkOpIDs {
		return ReviewLink{}, "", errs.InvalidArgument(
			"op_ids",
			fmt.Sprintf("op_ids cannot exceed %d operations", MaxReviewLinkOpIDs),
		)
	}
	if !in.AllowApprove && !in.AllowRequestChanges {
		return ReviewLink{}, "", errs.InvalidArgument(
			"permissions",
			"at least one of allow_approve or allow_request_changes must be true",
		)
	}

	label := strings.TrimSpace(in.Label)
	if len(label) > MaxReviewLabelBytes {
		return ReviewLink{}, "", errs.InvalidArgument(
			"label",
			fmt.Sprintf("label cannot exceed %d bytes", MaxReviewLabelBytes),
		)
	}

	ttl := in.TTL
	if ttl <= 0 {
		ttl = DefaultReviewLinkTTL
	}
	if ttl > MaxReviewLinkTTL {
		return ReviewLink{}, "", errs.InvalidArgument(
			"expires_in_hours",
			fmt.Sprintf("review link TTL cannot exceed %d days", int(MaxReviewLinkTTL/(24*time.Hour))),
		)
	}

	rawToken, err := randomStudioToken()
	if err != nil {
		return ReviewLink{}, "", err
	}
	s.registerSecret(rawToken)
	tokenHash := hashStudioToken(rawToken)

	opIDsBytes, err := json.Marshal(opIDs)
	if err != nil {
		return ReviewLink{}, "", fmt.Errorf("webui: marshal review link op_ids: %w", err)
	}

	now := s.now()
	expiresAt := now.Add(ttl)
	nowStr := now.Format(reviewSortableTimeLayout)
	expStr := expiresAt.Format(reviewSortableTimeLayout)
	linkID := s.ids.New("rvw")

	tx, err := s.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return ReviewLink{}, "", fmt.Errorf("webui: begin review link create tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if err := s.db.SerializeWrite(ctx, tx, "review_link:"+principalID); err != nil {
		return ReviewLink{}, "", err
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO studio_review_links (
			id, principal_id, token_hash, op_ids_json, label,
			allow_approve, allow_request_changes, expires_at, revoked_at, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, '', ?)
	`, linkID, principalID, tokenHash, string(opIDsBytes), label,
		reviewBoolToInt(in.AllowApprove), reviewBoolToInt(in.AllowRequestChanges),
		expStr, nowStr,
	)
	if err != nil {
		return ReviewLink{}, "", fmt.Errorf("webui: insert studio_review_links: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return ReviewLink{}, "", fmt.Errorf("webui: commit review link create tx: %w", err)
	}
	committed = true

	return ReviewLink{
		ID:                  linkID,
		PrincipalID:         principalID,
		TokenHash:           tokenHash,
		OpIDs:               opIDs,
		Label:               label,
		AllowApprove:        in.AllowApprove,
		AllowRequestChanges: in.AllowRequestChanges,
		ExpiresAt:           expiresAt.UTC().Format(time.RFC3339),
		CreatedAt:           now.UTC().Format(time.RFC3339),
		Status:              "active",
	}, rawToken, nil
}

// List returns all review links owned by principalID ordered newest first.
// Raw tokens are never stored and therefore never returned.
func (s *ReviewLinkStore) List(ctx context.Context, principalID string) ([]ReviewLink, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return nil, errs.New(errs.CodeUnavailable, "review link store is not configured")
	}
	pid := strings.TrimSpace(principalID)
	if pid == "" {
		return nil, errs.InvalidArgument("principal_id", "principal_id is required")
	}

	rows, err := s.db.SQL().QueryContext(ctx, `
		SELECT id, principal_id, token_hash, op_ids_json, label,
		       allow_approve, allow_request_changes, expires_at, revoked_at, created_at
		FROM studio_review_links
		WHERE principal_id = ?
		ORDER BY created_at DESC, id DESC
	`, pid)
	if err != nil {
		return nil, fmt.Errorf("webui: list studio_review_links: %w", err)
	}
	defer func() { _ = rows.Close() }()

	now := s.now()
	out := make([]ReviewLink, 0)
	for rows.Next() {
		link, scanErr := scanReviewLink(rows.Scan, now)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, link)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("webui: iterate studio_review_links: %w", err)
	}
	return out, nil
}

// Revoke immediately revokes a principal-owned review link.
func (s *ReviewLinkStore) Revoke(ctx context.Context, principalID, linkID string) error {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return errs.New(errs.CodeUnavailable, "review link store is not configured")
	}
	pid := strings.TrimSpace(principalID)
	id := strings.TrimSpace(linkID)
	if pid == "" || id == "" {
		return errs.InvalidArgument("id", "review link id is required")
	}

	nowStr := s.now().Format(reviewSortableTimeLayout)
	res, err := s.db.SQL().ExecContext(ctx, `
		UPDATE studio_review_links
		SET revoked_at = ?
		WHERE id = ? AND principal_id = ? AND revoked_at = ''
	`, nowStr, id, pid)
	if err != nil {
		return fmt.Errorf("webui: revoke studio_review_links %s: %w", id, err)
	}
	if affected, _ := res.RowsAffected(); affected > 0 {
		return nil
	}

	// Verify existence so revoking an already-revoked link is idempotent while
	// unknown/foreign IDs return 404.
	var existingRevoked string
	err = s.db.SQL().QueryRowContext(ctx, `
		SELECT revoked_at FROM studio_review_links WHERE id = ? AND principal_id = ?
	`, id, pid).Scan(&existingRevoked)
	if errors.Is(err, sql.ErrNoRows) {
		return errs.New(errs.CodeNotFound, "review link not found")
	}
	if err != nil {
		return fmt.Errorf("webui: check review link %s: %w", id, err)
	}
	return nil
}

// GetByTokenHash loads a review link by its SHA-256 token hash and verifies that it is
// neither revoked nor expired according to the configured clock.Clock.
func (s *ReviewLinkStore) GetByTokenHash(ctx context.Context, tokenHash string) (ReviewLink, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return ReviewLink{}, errs.New(errs.CodeUnavailable, "review link store is not configured")
	}
	hash := strings.TrimSpace(tokenHash)
	if hash == "" {
		return ReviewLink{}, errs.New(errs.CodeNotFound, "review link not found")
	}

	now := s.now()
	row := s.db.SQL().QueryRowContext(ctx, `
		SELECT id, principal_id, token_hash, op_ids_json, label,
		       allow_approve, allow_request_changes, expires_at, revoked_at, created_at
		FROM studio_review_links
		WHERE token_hash = ?
	`, hash)

	link, err := scanReviewLink(row.Scan, now)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ReviewLink{}, errs.New(errs.CodeNotFound, "review link not found")
		}
		return ReviewLink{}, err
	}

	if link.Status == "revoked" {
		return ReviewLink{}, errs.New(
			errs.CodeApprovalExpired,
			"review link has been revoked",
			errs.WithDetails{"reason": "revoked"},
		)
	}
	if link.Status == "expired" {
		return ReviewLink{}, errs.New(
			errs.CodeApprovalExpired,
			"review link has expired",
			errs.WithDetails{"reason": "expired"},
		)
	}

	return link, nil
}

// LookupRawToken hashes rawToken with SHA-256 and delegates to GetByTokenHash.
func (s *ReviewLinkStore) LookupRawToken(ctx context.Context, rawToken string) (ReviewLink, error) {
	trimmed := strings.TrimSpace(rawToken)
	if trimmed == "" {
		return ReviewLink{}, errs.New(errs.CodeNotFound, "review link not found")
	}
	return s.GetByTokenHash(ctx, hashStudioToken(trimmed))
}

func scanReviewLink(scan func(dest ...any) error, now time.Time) (ReviewLink, error) {
	var (
		link        ReviewLink
		opIDsJSON   string
		allowApp    int
		allowReqChg int
		expRaw      string
		revRaw      string
		createdRaw  string
	)
	if err := scan(
		&link.ID,
		&link.PrincipalID,
		&link.TokenHash,
		&opIDsJSON,
		&link.Label,
		&allowApp,
		&allowReqChg,
		&expRaw,
		&revRaw,
		&createdRaw,
	); err != nil {
		return ReviewLink{}, err
	}

	if err := json.Unmarshal([]byte(opIDsJSON), &link.OpIDs); err != nil {
		return ReviewLink{}, fmt.Errorf("webui: decode review link op_ids_json: %w", err)
	}
	link.AllowApprove = allowApp != 0
	link.AllowRequestChanges = allowReqChg != 0

	expTime := parseReviewTime(expRaw)
	if !expTime.IsZero() {
		link.ExpiresAt = expTime.UTC().Format(time.RFC3339)
	}
	if revRaw != "" {
		if revTime := parseReviewTime(revRaw); !revTime.IsZero() {
			link.RevokedAt = revTime.UTC().Format(time.RFC3339)
		} else {
			link.RevokedAt = revRaw
		}
	}
	if cTime := parseReviewTime(createdRaw); !cTime.IsZero() {
		link.CreatedAt = cTime.UTC().Format(time.RFC3339)
	} else {
		link.CreatedAt = createdRaw
	}

	switch {
	case strings.TrimSpace(revRaw) != "":
		link.Status = "revoked"
	case !expTime.IsZero() && !now.Before(expTime):
		link.Status = "expired"
	default:
		link.Status = "active"
	}

	return link, nil
}

func parseReviewTime(raw string) time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{reviewSortableTimeLayout, time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

func reviewBoolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func dedupeNonEmptyStrings(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

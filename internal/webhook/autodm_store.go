package webhook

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
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

// AutoDMRule defines one opt-in Comment-to-DM rule stored in ig_autodm_rules (STORY-30-02).
type AutoDMRule struct {
	ID                   string
	PrincipalID          string
	AccountID            string
	MediaID              string // specific Instagram media ID or "*"
	MatchMode            string // "any" | "contains" | "word" | "exact"
	Keywords             []string
	Exclude              []string
	DMTemplates          []string
	PublicReplyTemplates []string
	Enabled              bool
	MatchedCount         int64
	SentCount            int64
	LastFiredAt          string
	CreatedAt            string
	UpdatedAt            string
}

// AutoDMDelivery records one claimed/dispatched AutoDM delivery for anti-replay and
// anti-spam deduplication in ig_autodm_deliveries (STORY-30-02).
type AutoDMDelivery struct {
	ID             string
	PrincipalID    string
	RuleID         string
	AccountID      string
	MediaID        string
	CommentID      string
	CommenterID    string
	WebhookEventID string
	DMMessageID    string
	ReplyCommentID string
	Status         string // "sent" | "failed"
	CreatedAt      string
}

// AutoDMStore persists opt-in Comment-to-DM rules and delivery dedup records with strict
// principal_id isolation across SQLite WAL and PostgreSQL 17.
type AutoDMStore struct {
	db  *store.DB
	clk clock.Clock
	ids idgen.IDGen
}

// NewAutoDMStore constructs an AutoDMStore backed by db.
func NewAutoDMStore(db *store.DB, clk clock.Clock, ids idgen.IDGen) *AutoDMStore {
	if clk == nil {
		clk = clock.Real{}
	}
	if ids == nil {
		ids = idgen.NewULID(clk, nil)
	}
	return &AutoDMStore{
		db:  db,
		clk: clk,
		ids: ids,
	}
}

// UpsertRule creates or updates a Comment-to-DM rule scoped strictly to rule.PrincipalID.
// Attempting to overwrite a rule owned by a different principal returns CodeNotFound.
func (s *AutoDMStore) UpsertRule(ctx context.Context, rule AutoDMRule) (AutoDMRule, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return AutoDMRule{}, errs.New(errs.CodeUnavailable, "autodm store is not configured")
	}

	principalID := strings.TrimSpace(rule.PrincipalID)
	accountID := strings.TrimSpace(rule.AccountID)
	mediaID := strings.TrimSpace(rule.MediaID)
	matchMode := strings.TrimSpace(rule.MatchMode)
	if principalID == "" {
		return AutoDMRule{}, errs.InvalidArgument("principal_id", "principal_id is required")
	}
	if accountID == "" {
		return AutoDMRule{}, errs.InvalidArgument("account_id", "account_id is required")
	}
	if mediaID == "" {
		return AutoDMRule{}, errs.InvalidArgument("media_id", "media_id is required")
	}
	if matchMode == "" {
		return AutoDMRule{}, errs.InvalidArgument("match", "match mode is required")
	}

	keywordsJSON, err := marshalStringSlice(rule.Keywords)
	if err != nil {
		return AutoDMRule{}, fmt.Errorf("webhook: encode autodm keywords: %w", err)
	}
	excludeJSON, err := marshalStringSlice(rule.Exclude)
	if err != nil {
		return AutoDMRule{}, fmt.Errorf("webhook: encode autodm exclude: %w", err)
	}
	dmTemplatesJSON, err := marshalStringSlice(rule.DMTemplates)
	if err != nil {
		return AutoDMRule{}, fmt.Errorf("webhook: encode autodm dm_templates: %w", err)
	}
	replyTemplatesJSON, err := marshalStringSlice(rule.PublicReplyTemplates)
	if err != nil {
		return AutoDMRule{}, fmt.Errorf("webhook: encode autodm public_reply_templates: %w", err)
	}

	nowStr := formatTime(s.clk.Now().UTC())
	enabledInt := boolToInt(rule.Enabled)

	ruleID := strings.TrimSpace(rule.ID)
	isNew := ruleID == ""
	if isNew {
		ruleID = s.ids.New("adm")
	}

	tx, err := s.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return AutoDMRule{}, fmt.Errorf("webhook: begin autodm upsert tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	var (
		existingPrincipal string
		createdAt         string
		matchedCount      int64
		sentCount         int64
		lastFiredAt       string
		exists            bool
	)
	if !isNew {
		qErr := tx.QueryRowContext(ctx, `
SELECT principal_id, created_at, matched_count, sent_count, last_fired_at
FROM ig_autodm_rules
WHERE id = ?`, ruleID).Scan(&existingPrincipal, &createdAt, &matchedCount, &sentCount, &lastFiredAt)
		switch {
		case qErr == nil:
			if existingPrincipal != principalID {
				return AutoDMRule{}, errs.New(errs.CodeNotFound, fmt.Sprintf("autodm rule %q not found", ruleID))
			}
			exists = true
		case errors.Is(qErr, sql.ErrNoRows):
			exists = false
		default:
			return AutoDMRule{}, fmt.Errorf("webhook: lookup autodm rule: %w", qErr)
		}
	}

	if exists {
		if _, err := tx.ExecContext(ctx, `
UPDATE ig_autodm_rules
SET account_id = ?,
    media_id = ?,
    match_mode = ?,
    keywords_json = ?,
    exclude_json = ?,
    dm_templates_json = ?,
    public_reply_templates_json = ?,
    enabled = ?,
    updated_at = ?
WHERE id = ? AND principal_id = ?`,
			accountID, mediaID, matchMode,
			keywordsJSON, excludeJSON, dmTemplatesJSON, replyTemplatesJSON,
			enabledInt, nowStr, ruleID, principalID,
		); err != nil {
			return AutoDMRule{}, fmt.Errorf("webhook: update autodm rule: %w", err)
		}
	} else {
		createdAt = nowStr
		if _, err := tx.ExecContext(ctx, `
INSERT INTO ig_autodm_rules (
    id, principal_id, account_id, media_id, match_mode,
    keywords_json, exclude_json, dm_templates_json, public_reply_templates_json,
    enabled, matched_count, sent_count, last_fired_at, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0, '', ?, ?)`,
			ruleID, principalID, accountID, mediaID, matchMode,
			keywordsJSON, excludeJSON, dmTemplatesJSON, replyTemplatesJSON,
			enabledInt, createdAt, nowStr,
		); err != nil {
			return AutoDMRule{}, fmt.Errorf("webhook: insert autodm rule: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return AutoDMRule{}, fmt.Errorf("webhook: commit autodm upsert tx: %w", err)
	}
	committed = true

	out := AutoDMRule{
		ID:                   ruleID,
		PrincipalID:          principalID,
		AccountID:            accountID,
		MediaID:              mediaID,
		MatchMode:            matchMode,
		Keywords:             copyStringSlice(rule.Keywords),
		Exclude:              copyStringSlice(rule.Exclude),
		DMTemplates:          copyStringSlice(rule.DMTemplates),
		PublicReplyTemplates: copyStringSlice(rule.PublicReplyTemplates),
		Enabled:              rule.Enabled,
		MatchedCount:         matchedCount,
		SentCount:            sentCount,
		LastFiredAt:          lastFiredAt,
		CreatedAt:            createdAt,
		UpdatedAt:            nowStr,
	}
	return out, nil
}

// GetRule returns one rule owned by principalID.
func (s *AutoDMStore) GetRule(ctx context.Context, principalID, ruleID string) (AutoDMRule, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return AutoDMRule{}, errs.New(errs.CodeUnavailable, "autodm store is not configured")
	}
	row := s.db.SQL().QueryRowContext(ctx, `
SELECT id, principal_id, account_id, media_id, match_mode,
       keywords_json, exclude_json, dm_templates_json, public_reply_templates_json,
       enabled, matched_count, sent_count, last_fired_at, created_at, updated_at
FROM ig_autodm_rules
WHERE principal_id = ? AND id = ?`,
		strings.TrimSpace(principalID), strings.TrimSpace(ruleID),
	)
	rule, err := scanAutoDMRule(row)
	if errors.Is(err, sql.ErrNoRows) {
		return AutoDMRule{}, errs.New(errs.CodeNotFound, fmt.Sprintf("autodm rule %q not found", ruleID))
	}
	if err != nil {
		return AutoDMRule{}, fmt.Errorf("webhook: get autodm rule: %w", err)
	}
	return rule, nil
}

// ListRules returns all rules for principalID, optionally filtered by accountID.
func (s *AutoDMStore) ListRules(ctx context.Context, principalID, accountID string) ([]AutoDMRule, error) {
	return s.listRulesFiltered(ctx, principalID, accountID, false)
}

// ListEnabledRules returns enabled rules for principalID and accountID.
func (s *AutoDMStore) ListEnabledRules(ctx context.Context, principalID, accountID string) ([]AutoDMRule, error) {
	return s.listRulesFiltered(ctx, principalID, accountID, true)
}

func (s *AutoDMStore) listRulesFiltered(ctx context.Context, principalID, accountID string, onlyEnabled bool) ([]AutoDMRule, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return nil, errs.New(errs.CodeUnavailable, "autodm store is not configured")
	}
	principalID = strings.TrimSpace(principalID)
	accountID = strings.TrimSpace(accountID)

	var (
		query strings.Builder
		args  []any
	)
	query.WriteString(`
SELECT id, principal_id, account_id, media_id, match_mode,
       keywords_json, exclude_json, dm_templates_json, public_reply_templates_json,
       enabled, matched_count, sent_count, last_fired_at, created_at, updated_at
FROM ig_autodm_rules
WHERE principal_id = ?`)
	args = append(args, principalID)

	if accountID != "" {
		query.WriteString(` AND account_id = ?`)
		args = append(args, accountID)
	}
	if onlyEnabled {
		query.WriteString(` AND enabled = 1`)
	}
	query.WriteString(` ORDER BY created_at ASC, id ASC`)

	rows, err := s.db.SQL().QueryContext(ctx, query.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("webhook: list autodm rules: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]AutoDMRule, 0)
	for rows.Next() {
		r, err := scanAutoDMRule(rows)
		if err != nil {
			return nil, fmt.Errorf("webhook: scan autodm rule: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("webhook: iterate autodm rules: %w", err)
	}
	return out, nil
}

// DeleteRule removes a rule owned by principalID. Returns true if a row was deleted.
func (s *AutoDMStore) DeleteRule(ctx context.Context, principalID, ruleID string) (bool, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return false, errs.New(errs.CodeUnavailable, "autodm store is not configured")
	}
	res, err := s.db.SQL().ExecContext(ctx, `
DELETE FROM ig_autodm_rules
WHERE principal_id = ? AND id = ?`,
		strings.TrimSpace(principalID), strings.TrimSpace(ruleID),
	)
	if err != nil {
		return false, fmt.Errorf("webhook: delete autodm rule: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("webhook: delete autodm rule rows affected: %w", err)
	}
	return affected > 0, nil
}

// ClaimDelivery atomically claims a delivery slot in ig_autodm_deliveries using
// ON CONFLICT DO NOTHING so concurrent replays across SQLite WAL and PostgreSQL 17
// never fire more than once for the same (rule_id, comment_id),
// (rule_id, media_id, commenter_id), or webhook_event_id.
func (s *AutoDMStore) ClaimDelivery(ctx context.Context, d AutoDMDelivery) (bool, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return false, errs.New(errs.CodeUnavailable, "autodm store is not configured")
	}

	id := strings.TrimSpace(d.ID)
	if id == "" {
		id = s.ids.New("admd")
	}
	status := strings.TrimSpace(d.Status)
	if status == "" {
		status = "failed"
	}
	createdAt := strings.TrimSpace(d.CreatedAt)
	if createdAt == "" {
		createdAt = formatTime(s.clk.Now().UTC())
	}

	res, err := s.db.SQL().ExecContext(ctx, `
INSERT INTO ig_autodm_deliveries (
    id, principal_id, rule_id, account_id, media_id,
    comment_id, commenter_id, webhook_event_id,
    dm_message_id, reply_comment_id, status, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT DO NOTHING`,
		id,
		strings.TrimSpace(d.PrincipalID),
		strings.TrimSpace(d.RuleID),
		strings.TrimSpace(d.AccountID),
		strings.TrimSpace(d.MediaID),
		strings.TrimSpace(d.CommentID),
		strings.TrimSpace(d.CommenterID),
		strings.TrimSpace(d.WebhookEventID),
		strings.TrimSpace(d.DMMessageID),
		strings.TrimSpace(d.ReplyCommentID),
		status,
		createdAt,
	)
	if err != nil {
		return false, fmt.Errorf("webhook: claim autodm delivery: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("webhook: claim autodm delivery rows affected: %w", err)
	}
	return affected > 0, nil
}

// ClaimPrivateReply atomically inserts into the shared dm_private_reply_claims ledger
// so legacy ig_autodm_rules and multi-step dm_flows never double-send on the same
// (account_id, comment_id).
func (s *AutoDMStore) ClaimPrivateReply(
	ctx context.Context,
	principalID, accountID, commentID, webhookEventID, ownerKind, ownerID string,
	claimedAt time.Time,
) (bool, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return false, errs.New(errs.CodeUnavailable, "autodm store is not configured")
	}
	if claimedAt.IsZero() {
		claimedAt = s.clk.Now().UTC()
	}
	res, err := s.db.SQL().ExecContext(ctx, `
INSERT INTO dm_private_reply_claims (
    account_id, comment_id, principal_id, webhook_event_id, owner_kind, owner_id, claimed_at
) VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT DO NOTHING`,
		strings.TrimSpace(accountID),
		strings.TrimSpace(commentID),
		strings.TrimSpace(principalID),
		strings.TrimSpace(webhookEventID),
		strings.TrimSpace(ownerKind),
		strings.TrimSpace(ownerID),
		formatTime(claimedAt.UTC()),
	)
	if err != nil {
		return false, fmt.Errorf("webhook: claim shared private reply: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("webhook: claim shared private reply rows affected: %w", err)
	}
	return affected > 0, nil
}

// FinalizeDelivery updates the delivery outcome and atomically increments rule counters
// (matched_count always; sent_count and last_fired_at when status == "sent").
func (s *AutoDMStore) FinalizeDelivery(ctx context.Context, deliveryID, ruleID, status, dmMsgID, replyID string, now time.Time) error {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return errs.New(errs.CodeUnavailable, "autodm store is not configured")
	}
	if now.IsZero() {
		now = s.clk.Now().UTC()
	}
	nowStr := formatTime(now.UTC())
	status = strings.TrimSpace(status)
	if status != "sent" {
		status = "failed"
	}

	tx, err := s.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("webhook: begin finalize autodm delivery tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if _, err := tx.ExecContext(ctx, `
UPDATE ig_autodm_deliveries
SET status = ?, dm_message_id = ?, reply_comment_id = ?
WHERE id = ?`,
		status, strings.TrimSpace(dmMsgID), strings.TrimSpace(replyID), strings.TrimSpace(deliveryID),
	); err != nil {
		return fmt.Errorf("webhook: update autodm delivery: %w", err)
	}

	if status == "sent" {
		if _, err := tx.ExecContext(ctx, `
UPDATE ig_autodm_rules
SET matched_count = matched_count + 1,
    sent_count = sent_count + 1,
    last_fired_at = ?,
    updated_at = ?
WHERE id = ?`,
			nowStr, nowStr, strings.TrimSpace(ruleID),
		); err != nil {
			return fmt.Errorf("webhook: increment autodm rule sent counters: %w", err)
		}
	} else {
		if _, err := tx.ExecContext(ctx, `
UPDATE ig_autodm_rules
SET matched_count = matched_count + 1,
    updated_at = ?
WHERE id = ?`,
			nowStr, strings.TrimSpace(ruleID),
		); err != nil {
			return fmt.Errorf("webhook: increment autodm rule matched counter: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("webhook: commit finalize autodm delivery tx: %w", err)
	}
	committed = true
	return nil
}

type ruleScanner interface {
	Scan(dest ...any) error
}

func scanAutoDMRule(row ruleScanner) (AutoDMRule, error) {
	var (
		r                  AutoDMRule
		keywordsJSON       string
		excludeJSON        string
		dmTemplatesJSON    string
		replyTemplatesJSON string
		enabledInt         int
	)
	if err := row.Scan(
		&r.ID,
		&r.PrincipalID,
		&r.AccountID,
		&r.MediaID,
		&r.MatchMode,
		&keywordsJSON,
		&excludeJSON,
		&dmTemplatesJSON,
		&replyTemplatesJSON,
		&enabledInt,
		&r.MatchedCount,
		&r.SentCount,
		&r.LastFiredAt,
		&r.CreatedAt,
		&r.UpdatedAt,
	); err != nil {
		return AutoDMRule{}, err
	}
	r.Enabled = enabledInt != 0
	r.Keywords = unmarshalStringSlice(keywordsJSON)
	r.Exclude = unmarshalStringSlice(excludeJSON)
	r.DMTemplates = unmarshalStringSlice(dmTemplatesJSON)
	r.PublicReplyTemplates = unmarshalStringSlice(replyTemplatesJSON)
	return r, nil
}

func marshalStringSlice(items []string) (string, error) {
	if len(items) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal(items)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func unmarshalStringSlice(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return []string{}
	}
	return out
}

func copyStringSlice(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

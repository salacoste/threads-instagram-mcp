package crm

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/idgen"
	"github.com/salacoste/threads-instagram-mcp/internal/inbox"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const (
	sortableTimeLayout   = "2006-01-02T15:04:05.000000000Z"
	emailPepperVaultName = "crm:email_hmac_pepper"
)

// ErrActiveSessionExists is returned when creating a session for a contact who already has
// an active session on the same account (idx_dm_sessions_one_active).
var ErrActiveSessionExists = errors.New("crm: active session already exists")

// StoreOption configures a CRM Store.
type StoreOption func(*Store)

// WithClock sets the clock used for timestamps and pacing windows.
func WithClock(c clock.Clock) StoreOption {
	return func(s *Store) {
		if c != nil {
			s.clk = c
		}
	}
}

// WithIDGen sets the ID generator used for flows, contacts, sessions, and outbox rows.
func WithIDGen(ids idgen.IDGen) StoreOption {
	return func(s *Store) {
		if ids != nil {
			s.ids = ids
		}
	}
}

// WithEnvelope sets the AEAD Envelope used to encrypt email_ct, custom_fields_ct, vars_ct, and payload_ct.
func WithEnvelope(env *secrets.Envelope) StoreOption {
	return func(s *Store) {
		s.env = env
	}
}

// WithVault sets the Vault used to persist the email HMAC pepper and read webhook signing secrets.
func WithVault(v *secrets.Vault) StoreOption {
	return func(s *Store) {
		s.vault = v
	}
}

// WithEmailPepper configures an explicit HMAC-SHA256 pepper for crm_contacts.email_hmac.
func WithEmailPepper(pepper []byte) StoreOption {
	return func(s *Store) {
		if len(pepper) > 0 {
			cp := make([]byte, len(pepper))
			copy(cp, pepper)
			s.pepper = cp
		}
	}
}

// WithAudit attaches an *audit.Log for CRM access, erasure, handoff, and outbox replay entries.
func WithAudit(a *audit.Log) StoreOption {
	return func(s *Store) {
		s.auditLog = a
	}
}

// WithSecretRegistry sets the SecretRegistry used to register sensitive pepper/signing values.
func WithSecretRegistry(reg *obs.SecretRegistry) StoreOption {
	return func(s *Store) {
		if reg != nil {
			s.reg = reg
		}
	}
}

// Store persists DM flows, immutable flow versions, encrypted CRM contacts, CAS sessions,
// private-reply dedup claims, multi-replica pacing, and webhook outbox rows.
type Store struct {
	db       *store.DB
	clk      clock.Clock
	ids      idgen.IDGen
	env      *secrets.Envelope
	vault    *secrets.Vault
	auditLog *audit.Log
	reg      *obs.SecretRegistry

	pepperMu sync.Mutex
	pepper   []byte
}

// NewStore constructs a CRM Store backed by db.
func NewStore(db *store.DB, opts ...StoreOption) *Store {
	s := &Store{
		db:  db,
		clk: clock.Real{},
		reg: obs.DefaultRegistry(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	if s.ids == nil {
		s.ids = idgen.NewULID(s.clk, nil)
	}
	return s
}

// DB returns the underlying *store.DB.
func (s *Store) DB() *store.DB {
	if s == nil {
		return nil
	}
	return s.db
}

func (s *Store) now() time.Time {
	if s == nil || s.clk == nil {
		return time.Now().UTC()
	}
	return s.clk.Now().UTC()
}

func (s *Store) requireEnvelope() (*secrets.Envelope, error) {
	if s == nil || s.env == nil {
		return nil, errs.New(errs.CodeKEKUnavailable, "crm encryption envelope is not configured")
	}
	return s.env, nil
}

func (s *Store) emailPepper(ctx context.Context) ([]byte, error) {
	s.pepperMu.Lock()
	defer s.pepperMu.Unlock()

	if len(s.pepper) > 0 {
		return s.pepper, nil
	}
	if s.vault != nil {
		p, err := s.vault.Get(ctx, emailPepperVaultName)
		if err == nil && len(p) > 0 {
			s.pepper = p
			if s.reg != nil {
				s.reg.Register(string(p))
			}
			return s.pepper, nil
		}
		if err != nil && !errors.Is(err, secrets.ErrNotFound) {
			return nil, fmt.Errorf("crm: load email pepper: %w", err)
		}
		fresh := make([]byte, 32)
		if _, rErr := rand.Read(fresh); rErr != nil {
			return nil, fmt.Errorf("crm: generate email pepper: %w", rErr)
		}
		if putErr := s.vault.Put(ctx, emailPepperVaultName, fresh); putErr != nil {
			return nil, fmt.Errorf("crm: store email pepper: %w", putErr)
		}
		s.pepper = fresh
		if s.reg != nil {
			s.reg.Register(string(fresh))
		}
		return s.pepper, nil
	}
	// Fallback ephemeral pepper when neither explicit pepper nor vault is wired (e.g. unit tests).
	fresh := make([]byte, 32)
	if _, err := rand.Read(fresh); err != nil {
		return nil, fmt.Errorf("crm: generate ephemeral email pepper: %w", err)
	}
	s.pepper = fresh
	return s.pepper, nil
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(sortableTimeLayout)
}

func parseTime(raw string) time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{sortableTimeLayout, time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func sessionVarsAAD(sessionID string) []byte  { return []byte("crm:session:" + sessionID) }
func contactEmailAAD(contactID string) []byte { return []byte("crm:contact:email:" + contactID) }
func contactFieldsAAD(contactID string) []byte {
	return []byte("crm:contact:fields:" + contactID)
}
func outboxPayloadAAD(outboxID string) []byte { return []byte("crm:outbox:" + outboxID) }

// UpsertFlow creates a new DM flow (version 1) or updates an existing flow (bumping
// current_version and writing an immutable dm_flow_versions snapshot so in-flight sessions
// complete cleanly on their pinned version).
func (s *Store) UpsertFlow(ctx context.Context, flow Flow, dag DAG) (Flow, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return Flow{}, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	principalID := strings.TrimSpace(flow.PrincipalID)
	accountID := strings.TrimSpace(flow.AccountID)
	name := strings.TrimSpace(flow.Name)
	entryNodeID := strings.TrimSpace(flow.EntryNodeID)
	if principalID == "" {
		return Flow{}, errs.InvalidArgument("principal_id", "principal_id is required")
	}
	if accountID == "" {
		return Flow{}, errs.InvalidArgument("account_id", "account_id is required")
	}
	if name == "" {
		return Flow{}, errs.InvalidArgument("name", "flow name is required")
	}
	if err := ValidateDAG(flow.TriggerKind, entryNodeID, dag); err != nil {
		return Flow{}, err
	}
	hourlyCap := flow.HourlyCap
	if hourlyCap == 0 {
		hourlyCap = DefaultHourlyCap
	}
	if hourlyCap < 1 || hourlyCap > MaxHourlyCap {
		return Flow{}, errs.InvalidArgument("hourly_cap", fmt.Sprintf("hourly_cap must be between 1 and %d", MaxHourlyCap))
	}

	trigJSON, err := json.Marshal(flow.TriggerConfig)
	if err != nil {
		return Flow{}, fmt.Errorf("crm: marshal trigger_config: %w", err)
	}
	dagBytes, err := json.Marshal(dag)
	if err != nil {
		return Flow{}, fmt.Errorf("crm: marshal dag: %w", err)
	}

	nowStr := formatTime(s.now())
	flowID := strings.TrimSpace(flow.ID)

	tx, err := s.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return Flow{}, fmt.Errorf("crm: begin upsert flow tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if err := s.db.SerializeWrite(ctx, tx, "crm_flow:"+principalID); err != nil {
		return Flow{}, err
	}

	var version int
	var createdAt string
	var statsStarted, statsCompleted int64

	if flowID == "" {
		flowID = s.ids.New("flw")
		version = 1
		createdAt = nowStr
		if _, err := tx.ExecContext(ctx, `
INSERT INTO dm_flows (
	id, principal_id, account_id, name, trigger_kind, trigger_config,
	entry_node_id, current_version, enabled, hourly_cap, pending_op_id,
	stats_started, stats_completed, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0, ?, ?)`,
			flowID, principalID, accountID, name, string(flow.TriggerKind), string(trigJSON),
			entryNodeID, version, boolToInt(flow.Enabled), hourlyCap, strings.TrimSpace(flow.PendingOpID),
			createdAt, nowStr,
		); err != nil {
			return Flow{}, fmt.Errorf("crm: insert dm_flow: %w", err)
		}
	} else {
		var ownerPrincipal string
		var curVer int
		err := tx.QueryRowContext(ctx, `
SELECT principal_id, current_version, stats_started, stats_completed, created_at
FROM dm_flows
WHERE id = ?`, flowID).Scan(&ownerPrincipal, &curVer, &statsStarted, &statsCompleted, &createdAt)
		if errors.Is(err, sql.ErrNoRows) {
			return Flow{}, errs.New(errs.CodeNotFound, "dm flow not found")
		}
		if err != nil {
			return Flow{}, fmt.Errorf("crm: load dm_flow for update: %w", err)
		}
		if ownerPrincipal != principalID {
			return Flow{}, errs.New(errs.CodeNotFound, "dm flow not found")
		}
		version = curVer + 1
		if _, err := tx.ExecContext(ctx, `
UPDATE dm_flows
SET account_id = ?, name = ?, trigger_kind = ?, trigger_config = ?,
    entry_node_id = ?, current_version = ?, enabled = ?, hourly_cap = ?,
    pending_op_id = ?, updated_at = ?
WHERE id = ? AND principal_id = ?`,
			accountID, name, string(flow.TriggerKind), string(trigJSON),
			entryNodeID, version, boolToInt(flow.Enabled), hourlyCap,
			strings.TrimSpace(flow.PendingOpID), nowStr,
			flowID, principalID,
		); err != nil {
			return Flow{}, fmt.Errorf("crm: update dm_flow: %w", err)
		}
	}

	// Write immutable version snapshot.
	if _, err := tx.ExecContext(ctx, `
INSERT INTO dm_flow_versions (flow_id, version, principal_id, entry_node_id, dag_json, created_at)
VALUES (?, ?, ?, ?, ?, ?)`,
		flowID, version, principalID, entryNodeID, string(dagBytes), nowStr,
	); err != nil {
		return Flow{}, fmt.Errorf("crm: insert dm_flow_version: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return Flow{}, fmt.Errorf("crm: commit upsert flow: %w", err)
	}
	committed = true

	return Flow{
		ID:             flowID,
		PrincipalID:    principalID,
		AccountID:      accountID,
		Name:           name,
		TriggerKind:    flow.TriggerKind,
		TriggerConfig:  flow.TriggerConfig,
		EntryNodeID:    entryNodeID,
		CurrentVersion: version,
		Enabled:        flow.Enabled,
		HourlyCap:      hourlyCap,
		PendingOpID:    strings.TrimSpace(flow.PendingOpID),
		StatsStarted:   statsStarted,
		StatsCompleted: statsCompleted,
		CreatedAt:      createdAt,
		UpdatedAt:      nowStr,
	}, nil
}

// GetFlow loads a flow and its current version's immutable DAG scoped to principalID.
func (s *Store) GetFlow(ctx context.Context, principalID, flowID string) (Flow, DAG, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return Flow{}, DAG{}, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	f, err := s.scanFlowRow(s.db.SQL().QueryRowContext(ctx, `
SELECT id, principal_id, account_id, name, trigger_kind, trigger_config,
       entry_node_id, current_version, enabled, hourly_cap, pending_op_id,
       stats_started, stats_completed, created_at, updated_at
FROM dm_flows
WHERE id = ? AND principal_id = ?`, strings.TrimSpace(flowID), strings.TrimSpace(principalID)))
	if errors.Is(err, sql.ErrNoRows) {
		return Flow{}, DAG{}, errs.New(errs.CodeNotFound, "dm flow not found")
	}
	if err != nil {
		return Flow{}, DAG{}, fmt.Errorf("crm: get flow: %w", err)
	}
	_, dag, err := s.GetFlowVersion(ctx, principalID, f.ID, f.CurrentVersion)
	if err != nil {
		return Flow{}, DAG{}, err
	}
	return f, dag, nil
}

// GetFlowVersion loads an immutable DAG snapshot for (flowID, version).
func (s *Store) GetFlowVersion(ctx context.Context, principalID, flowID string, version int) (FlowVersion, DAG, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return FlowVersion{}, DAG{}, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	var fv FlowVersion
	var dagStr string
	err := s.db.SQL().QueryRowContext(ctx, `
SELECT flow_id, version, principal_id, entry_node_id, dag_json, created_at
FROM dm_flow_versions
WHERE flow_id = ? AND version = ? AND principal_id = ?`,
		strings.TrimSpace(flowID), version, strings.TrimSpace(principalID),
	).Scan(&fv.FlowID, &fv.Version, &fv.PrincipalID, &fv.EntryNodeID, &dagStr, &fv.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return FlowVersion{}, DAG{}, errs.New(errs.CodeNotFound, "dm flow version not found")
	}
	if err != nil {
		return FlowVersion{}, DAG{}, fmt.Errorf("crm: get flow version: %w", err)
	}
	fv.DAGJSON = json.RawMessage(dagStr)
	var dag DAG
	if err := json.Unmarshal([]byte(dagStr), &dag); err != nil {
		return FlowVersion{}, DAG{}, fmt.Errorf("crm: decode flow version dag: %w", err)
	}
	return fv, dag, nil
}

// ListFlows lists flows owned by principalID, optionally filtered by accountID.
func (s *Store) ListFlows(ctx context.Context, principalID, accountID string) ([]Flow, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return nil, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	pid := strings.TrimSpace(principalID)
	aid := strings.TrimSpace(accountID)

	var (
		rows *sql.Rows
		err  error
	)
	if aid != "" {
		rows, err = s.db.SQL().QueryContext(ctx, `
SELECT id, principal_id, account_id, name, trigger_kind, trigger_config,
       entry_node_id, current_version, enabled, hourly_cap, pending_op_id,
       stats_started, stats_completed, created_at, updated_at
FROM dm_flows
WHERE principal_id = ? AND account_id = ?
ORDER BY created_at DESC, id DESC`, pid, aid)
	} else {
		rows, err = s.db.SQL().QueryContext(ctx, `
SELECT id, principal_id, account_id, name, trigger_kind, trigger_config,
       entry_node_id, current_version, enabled, hourly_cap, pending_op_id,
       stats_started, stats_completed, created_at, updated_at
FROM dm_flows
WHERE principal_id = ?
ORDER BY created_at DESC, id DESC`, pid)
	}
	if err != nil {
		return nil, fmt.Errorf("crm: list flows: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]Flow, 0)
	for rows.Next() {
		f, scanErr := s.scanFlowRow(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("crm: scan flow: %w", scanErr)
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("crm: iterate flows: %w", err)
	}
	return out, nil
}

// ListEnabledFlowsForAccount returns enabled flows matching (principalID, accountID, triggerKind).
func (s *Store) ListEnabledFlowsForAccount(ctx context.Context, principalID, accountID string, triggerKind TriggerKind) ([]Flow, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return nil, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	rows, err := s.db.SQL().QueryContext(ctx, `
SELECT id, principal_id, account_id, name, trigger_kind, trigger_config,
       entry_node_id, current_version, enabled, hourly_cap, pending_op_id,
       stats_started, stats_completed, created_at, updated_at
FROM dm_flows
WHERE principal_id = ? AND account_id = ? AND trigger_kind = ? AND enabled = 1
ORDER BY created_at ASC, id ASC`,
		strings.TrimSpace(principalID), strings.TrimSpace(accountID), string(triggerKind),
	)
	if err != nil {
		return nil, fmt.Errorf("crm: list enabled flows: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []Flow
	for rows.Next() {
		f, scanErr := s.scanFlowRow(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("crm: scan enabled flow: %w", scanErr)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// SetFlowEnabled toggles a flow's enabled state scoped to principalID.
func (s *Store) SetFlowEnabled(ctx context.Context, principalID, flowID string, enabled bool) (Flow, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return Flow{}, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	nowStr := formatTime(s.now())
	res, err := s.db.SQL().ExecContext(ctx, `
UPDATE dm_flows
SET enabled = ?, updated_at = ?
WHERE id = ? AND principal_id = ?`,
		boolToInt(enabled), nowStr, strings.TrimSpace(flowID), strings.TrimSpace(principalID),
	)
	if err != nil {
		return Flow{}, fmt.Errorf("crm: set flow enabled: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Flow{}, errs.New(errs.CodeNotFound, "dm flow not found")
	}
	f, _, err := s.GetFlow(ctx, principalID, flowID)
	return f, err
}

// DeleteFlow deletes a flow definition (cascading dm_flow_versions) and cancels all active
// sessions for that flow cleanly inside a single transaction (FR-319).
func (s *Store) DeleteFlow(ctx context.Context, principalID, flowID string) (bool, int64, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return false, 0, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	pid := strings.TrimSpace(principalID)
	fid := strings.TrimSpace(flowID)
	nowStr := formatTime(s.now())

	tx, err := s.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return false, 0, fmt.Errorf("crm: begin delete flow tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if err := s.db.SerializeWrite(ctx, tx, "crm_flow:"+pid); err != nil {
		return false, 0, err
	}

	cancelRes, err := tx.ExecContext(ctx, `
UPDATE dm_sessions
SET status = ?, vars_ct = NULL, kek_id = '', updated_at = ?, version = version + 1
WHERE flow_id = ? AND principal_id = ? AND status IN ('awaiting_first_reply', 'active', 'delayed')`,
		string(SessionCancelled), nowStr, fid, pid,
	)
	if err != nil {
		return false, 0, fmt.Errorf("crm: cancel active flow sessions: %w", err)
	}
	cancelled, _ := cancelRes.RowsAffected()

	delRes, err := tx.ExecContext(ctx, `DELETE FROM dm_flows WHERE id = ? AND principal_id = ?`, fid, pid)
	if err != nil {
		return false, 0, fmt.Errorf("crm: delete dm_flow: %w", err)
	}
	deletedRows, _ := delRes.RowsAffected()

	if err := tx.Commit(); err != nil {
		return false, 0, fmt.Errorf("crm: commit delete flow: %w", err)
	}
	committed = true
	return deletedRows > 0, cancelled, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func (s *Store) scanFlowRow(sc rowScanner) (Flow, error) {
	var (
		f        Flow
		trigKind string
		trigJSON string
		enabled  int
	)
	if err := sc.Scan(
		&f.ID, &f.PrincipalID, &f.AccountID, &f.Name, &trigKind, &trigJSON,
		&f.EntryNodeID, &f.CurrentVersion, &enabled, &f.HourlyCap, &f.PendingOpID,
		&f.StatsStarted, &f.StatsCompleted, &f.CreatedAt, &f.UpdatedAt,
	); err != nil {
		return Flow{}, err
	}
	f.TriggerKind = TriggerKind(trigKind)
	f.Enabled = enabled != 0
	if strings.TrimSpace(trigJSON) != "" {
		_ = json.Unmarshal([]byte(trigJSON), &f.TriggerConfig)
	}
	return f, nil
}

// ClaimPrivateReply atomically inserts a claim into dm_private_reply_claims using
// PRIMARY KEY (account_id, comment_id) and UNIQUE(webhook_event_id).
// Returns (true, nil) if this caller won the claim, or (false, nil) if already claimed by
// either dm_flows or legacy ig_autodm_rules (FR-318, FR-320 AC2).
func (s *Store) ClaimPrivateReply(ctx context.Context, claim PrivateReplyClaim) (bool, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return false, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	acctID := strings.TrimSpace(claim.AccountID)
	commentID := strings.TrimSpace(claim.CommentID)
	pid := strings.TrimSpace(claim.PrincipalID)
	eventID := strings.TrimSpace(claim.WebhookEventID)
	if acctID == "" || commentID == "" || pid == "" || eventID == "" {
		return false, errs.InvalidArgument("claim", "account_id, comment_id, principal_id, and webhook_event_id are required")
	}
	at := claim.ClaimedAt
	if at.IsZero() {
		at = s.now()
	}

	res, err := s.db.SQL().ExecContext(ctx, `
INSERT INTO dm_private_reply_claims (
	account_id, comment_id, principal_id, webhook_event_id, owner_kind, owner_id, claimed_at
) VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT DO NOTHING`,
		acctID, commentID, pid, eventID, strings.TrimSpace(claim.OwnerKind), strings.TrimSpace(claim.OwnerID), formatTime(at),
	)
	if err != nil {
		return false, fmt.Errorf("crm: claim private reply: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// CreateSession inserts a new dm_sessions row with encrypted vars_ct and increments
// dm_flows.stats_started inside a single transaction.
func (s *Store) CreateSession(ctx context.Context, sess Session) (Session, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return Session{}, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	if sess.ID == "" {
		sess.ID = s.ids.New("dms")
	}
	if sess.Version <= 0 {
		sess.Version = 1
	}

	var (
		varsCT []byte
		kekID  string
	)
	if len(sess.Vars) > 0 {
		env, err := s.requireEnvelope()
		if err != nil {
			return Session{}, err
		}
		rawVars, err := json.Marshal(sess.Vars)
		if err != nil {
			return Session{}, fmt.Errorf("crm: marshal session vars: %w", err)
		}
		varsCT, err = env.Seal(ctx, rawVars, sessionVarsAAD(sess.ID))
		if err != nil {
			return Session{}, err
		}
		kekID, _ = secrets.ExtractKEKID(varsCT)
	}

	nowStr := formatTime(s.now())
	tx, err := s.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return Session{}, fmt.Errorf("crm: begin create session tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if err := s.db.SerializeWrite(ctx, tx, "crm_session_acct:"+sess.AccountID+":"+sess.ContactID); err != nil {
		return Session{}, err
	}

	_, err = tx.ExecContext(ctx, `
INSERT INTO dm_sessions (
	id, principal_id, account_id, flow_id, flow_version, contact_id, igsid,
	status, current_node_id, retry_count, version, last_inbound_at, window_expires_at,
	vars_ct, kek_id, handoff_until, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sess.ID, sess.PrincipalID, sess.AccountID, sess.FlowID, sess.FlowVersion, sess.ContactID, sess.IGSID,
		string(sess.Status), sess.CurrentNodeID, sess.RetryCount, sess.Version,
		formatTime(sess.LastInboundAt), formatTime(sess.WindowExpiresAt),
		varsCT, kekID, formatTime(sess.HandoffUntil), nowStr, nowStr,
	)
	if err != nil {
		if isUniqueConstraintError(err) {
			return Session{}, ErrActiveSessionExists
		}
		return Session{}, fmt.Errorf("crm: insert dm_session: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `
UPDATE dm_flows SET stats_started = stats_started + 1, updated_at = ?
WHERE id = ? AND principal_id = ?`, nowStr, sess.FlowID, sess.PrincipalID); err != nil {
		return Session{}, fmt.Errorf("crm: increment stats_started: %w", err)
	}
	if sess.Status == SessionCompleted {
		if _, err := tx.ExecContext(ctx, `
UPDATE dm_flows SET stats_completed = stats_completed + 1, updated_at = ?
WHERE id = ? AND principal_id = ?`, nowStr, sess.FlowID, sess.PrincipalID); err != nil {
			return Session{}, fmt.Errorf("crm: increment stats_completed: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return Session{}, fmt.Errorf("crm: commit create session: %w", err)
	}
	committed = true

	sess.CreatedAt = nowStr
	sess.UpdatedAt = nowStr
	return sess, nil
}

// GetActiveSession returns the active session (if any) for (accountID, contactID).
func (s *Store) GetActiveSession(ctx context.Context, accountID, contactID string) (Session, bool, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return Session{}, false, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	sess, err := s.scanSessionRow(ctx, s.db.SQL().QueryRowContext(ctx, `
SELECT id, principal_id, account_id, flow_id, flow_version, contact_id, igsid,
       status, current_node_id, retry_count, version, last_inbound_at, window_expires_at,
       vars_ct, handoff_until, created_at, updated_at
FROM dm_sessions
WHERE account_id = ? AND contact_id = ? AND status IN ('awaiting_first_reply', 'active', 'delayed')
LIMIT 1`, strings.TrimSpace(accountID), strings.TrimSpace(contactID)))
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, false, nil
	}
	if err != nil {
		return Session{}, false, fmt.Errorf("crm: get active session: %w", err)
	}
	return sess, true, nil
}

// GetSessionByID returns a session by primary key.
func (s *Store) GetSessionByID(ctx context.Context, sessionID string) (Session, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return Session{}, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	sess, err := s.scanSessionRow(ctx, s.db.SQL().QueryRowContext(ctx, `
SELECT id, principal_id, account_id, flow_id, flow_version, contact_id, igsid,
       status, current_node_id, retry_count, version, last_inbound_at, window_expires_at,
       vars_ct, handoff_until, created_at, updated_at
FROM dm_sessions
WHERE id = ?`, strings.TrimSpace(sessionID)))
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, errs.New(errs.CodeNotFound, "dm session not found")
	}
	if err != nil {
		return Session{}, fmt.Errorf("crm: get session: %w", err)
	}
	return sess, nil
}

// ListSessions lists sessions for a flow scoped to principalID.
func (s *Store) ListSessions(ctx context.Context, principalID, flowID string, statusFilter SessionStatus, limit int) ([]Session, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return nil, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var (
		rows *sql.Rows
		err  error
	)
	if statusFilter != "" {
		rows, err = s.db.SQL().QueryContext(ctx, `
SELECT id, principal_id, account_id, flow_id, flow_version, contact_id, igsid,
       status, current_node_id, retry_count, version, last_inbound_at, window_expires_at,
       vars_ct, handoff_until, created_at, updated_at
FROM dm_sessions
WHERE principal_id = ? AND flow_id = ? AND status = ?
ORDER BY updated_at DESC, id DESC
LIMIT ?`, strings.TrimSpace(principalID), strings.TrimSpace(flowID), string(statusFilter), limit)
	} else {
		rows, err = s.db.SQL().QueryContext(ctx, `
SELECT id, principal_id, account_id, flow_id, flow_version, contact_id, igsid,
       status, current_node_id, retry_count, version, last_inbound_at, window_expires_at,
       vars_ct, handoff_until, created_at, updated_at
FROM dm_sessions
WHERE principal_id = ? AND flow_id = ?
ORDER BY updated_at DESC, id DESC
LIMIT ?`, strings.TrimSpace(principalID), strings.TrimSpace(flowID), limit)
	}
	if err != nil {
		return nil, fmt.Errorf("crm: list sessions: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]Session, 0)
	for rows.Next() {
		sess, scanErr := s.scanSessionRow(ctx, rows)
		if scanErr != nil {
			return nil, fmt.Errorf("crm: scan session: %w", scanErr)
		}
		out = append(out, sess)
	}
	return out, rows.Err()
}

// HasActiveHandoff reports whether (accountID, contactID) has an unresolved human handoff
// suppressing automated bot triggers until handoff_until (FR-319).
func (s *Store) HasActiveHandoff(ctx context.Context, accountID, contactID string, now time.Time) (bool, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return false, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	if now.IsZero() {
		now = s.now()
	}
	var count int
	err := s.db.SQL().QueryRowContext(ctx, `
SELECT COUNT(1)
FROM dm_sessions
WHERE account_id = ? AND contact_id = ? AND status = ? AND handoff_until > ?`,
		strings.TrimSpace(accountID), strings.TrimSpace(contactID), string(SessionHandedOff), formatTime(now),
	).Scan(&count)
	if err != nil {
		return false, fmt.Errorf("crm: check active handoff: %w", err)
	}
	return count > 0, nil
}

func (s *Store) scanSessionRow(ctx context.Context, sc rowScanner) (Session, error) {
	var (
		sess             Session
		statusStr        string
		lastInboundStr   string
		windowExpiresStr string
		varsCT           []byte
		handoffUntilStr  string
	)
	if err := sc.Scan(
		&sess.ID, &sess.PrincipalID, &sess.AccountID, &sess.FlowID, &sess.FlowVersion, &sess.ContactID, &sess.IGSID,
		&statusStr, &sess.CurrentNodeID, &sess.RetryCount, &sess.Version, &lastInboundStr, &windowExpiresStr,
		&varsCT, &handoffUntilStr, &sess.CreatedAt, &sess.UpdatedAt,
	); err != nil {
		return Session{}, err
	}
	sess.Status = SessionStatus(statusStr)
	sess.LastInboundAt = parseTime(lastInboundStr)
	sess.WindowExpiresAt = parseTime(windowExpiresStr)
	sess.HandoffUntil = parseTime(handoffUntilStr)
	sess.Vars = make(map[string]string)
	if len(varsCT) > 0 && s.env != nil {
		plain, err := s.env.Open(ctx, varsCT, sessionVarsAAD(sess.ID))
		if err != nil {
			return Session{}, fmt.Errorf("crm: decrypt session vars: %w", err)
		}
		if len(plain) > 0 {
			_ = json.Unmarshal(plain, &sess.Vars)
		}
	}
	return sess, nil
}

// EmailCapturePatch updates a contact's encrypted email and consent metadata atomically
// inside TransitionSessionCAS.
type EmailCapturePatch struct {
	Email         string
	ConsentAt     time.Time
	ConsentSource string
	ConsentFlowID string
}

// OutboxEnqueueInput describes one transactional webhook outbox insert performed inside
// TransitionSessionCAS.
type OutboxEnqueueInput struct {
	IdempotencyKey string
	URL            string
	Preset         string
	SecretVaultKey string
	PayloadPlain   []byte
	MaxAttempts    int
}

// HandoffInboxPatch inserts a needs_human inbox item atomically inside TransitionSessionCAS.
type HandoffInboxPatch struct {
	Reason   string
	Username string
}

// SessionTransition specifies an atomic optimistic-CAS state update on dm_sessions together
// with optional transactional contact tags, encrypted email capture, webhook outbox enqueue,
// and handoff inbox alert.
type SessionTransition struct {
	SessionID       string
	PrincipalID     string
	AccountID       string
	FlowID          string
	ContactID       string
	ExpectedVersion int

	NewStatus       SessionStatus
	NewNodeID       string
	NewRetryCount   int
	LastInboundAt   time.Time
	WindowExpiresAt time.Time
	Vars            map[string]string
	HandoffUntil    time.Time

	AddTags       []string
	RemoveTags    []string
	EmailPatch    *EmailCapturePatch
	OutboxItems   []OutboxEnqueueInput
	HandoffInbox  *HandoffInboxPatch
	MarkCompleted bool
}

// TransitionSessionCAS executes an atomic optimistic-CAS update:
//
//	UPDATE dm_sessions SET ..., version = version + 1 WHERE id = ? AND version = ?
//
// Returns store.ErrConflict when ExpectedVersion does not match. All side effects (tags,
// encrypted email, outbox rows, needs_human inbox alert, stats_completed) commit or roll
// back atomically with the CAS update (FR-319, FR-320).
func (s *Store) TransitionSessionCAS(ctx context.Context, tr SessionTransition) (Session, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return Session{}, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	now := s.now()
	nowStr := formatTime(now)

	var (
		varsCT []byte
		kekID  string
	)
	if len(tr.Vars) > 0 {
		env, err := s.requireEnvelope()
		if err != nil {
			return Session{}, err
		}
		rawVars, err := json.Marshal(tr.Vars)
		if err != nil {
			return Session{}, fmt.Errorf("crm: marshal session vars: %w", err)
		}
		varsCT, err = env.Seal(ctx, rawVars, sessionVarsAAD(tr.SessionID))
		if err != nil {
			return Session{}, err
		}
		kekID, _ = secrets.ExtractKEKID(varsCT)
	}

	// Pre-encrypt email and outbox payloads before opening the DB write transaction.
	var (
		emailCT    []byte
		emailKEKID string
		emailHMAC  string
	)
	if tr.EmailPatch != nil && strings.TrimSpace(tr.EmailPatch.Email) != "" {
		env, err := s.requireEnvelope()
		if err != nil {
			return Session{}, err
		}
		pepper, err := s.emailPepper(ctx)
		if err != nil {
			return Session{}, err
		}
		normEmail := strings.ToLower(strings.TrimSpace(tr.EmailPatch.Email))
		emailCT, err = env.Seal(ctx, []byte(normEmail), contactEmailAAD(tr.ContactID))
		if err != nil {
			return Session{}, err
		}
		emailKEKID, _ = secrets.ExtractKEKID(emailCT)
		emailHMAC = EmailHMAC(pepper, normEmail)
	}

	type sealedOutbox struct {
		id    string
		in    OutboxEnqueueInput
		ct    []byte
		kekID string
	}
	sealedOutboxes := make([]sealedOutbox, 0, len(tr.OutboxItems))
	if len(tr.OutboxItems) > 0 {
		env, err := s.requireEnvelope()
		if err != nil {
			return Session{}, err
		}
		for _, item := range tr.OutboxItems {
			id := s.ids.New("obx")
			ct, err := env.Seal(ctx, item.PayloadPlain, outboxPayloadAAD(id))
			if err != nil {
				return Session{}, err
			}
			kid, _ := secrets.ExtractKEKID(ct)
			sealedOutboxes = append(sealedOutboxes, sealedOutbox{
				id:    id,
				in:    item,
				ct:    ct,
				kekID: kid,
			})
		}
	}

	tx, err := s.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return Session{}, fmt.Errorf("crm: begin session CAS tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if err := s.db.SerializeWrite(ctx, tx, "crm_session:"+tr.SessionID); err != nil {
		return Session{}, err
	}

	res, err := tx.ExecContext(ctx, `
UPDATE dm_sessions
SET status = ?, current_node_id = ?, retry_count = ?,
    last_inbound_at = ?, window_expires_at = ?,
    vars_ct = ?, kek_id = ?, handoff_until = ?,
    updated_at = ?, version = version + 1
WHERE id = ? AND version = ?`,
		string(tr.NewStatus), tr.NewNodeID, tr.NewRetryCount,
		formatTime(tr.LastInboundAt), formatTime(tr.WindowExpiresAt),
		varsCT, kekID, formatTime(tr.HandoffUntil),
		nowStr, tr.SessionID, tr.ExpectedVersion,
	)
	if err != nil {
		return Session{}, fmt.Errorf("crm: update dm_session CAS: %w", err)
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return Session{}, store.ErrConflict
	}

	// Transactional tags upsert/remove.
	for _, rawTag := range tr.AddTags {
		tg := strings.TrimSpace(rawTag)
		if tg == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO crm_contact_tags (contact_id, principal_id, tag, created_at)
VALUES (?, ?, ?, ?)
ON CONFLICT(contact_id, tag) DO NOTHING`,
			tr.ContactID, tr.PrincipalID, tg, nowStr,
		); err != nil {
			return Session{}, fmt.Errorf("crm: add contact tag in CAS tx: %w", err)
		}
	}
	for _, rawTag := range tr.RemoveTags {
		tg := strings.TrimSpace(rawTag)
		if tg == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
DELETE FROM crm_contact_tags
WHERE contact_id = ? AND principal_id = ? AND tag = ?`,
			tr.ContactID, tr.PrincipalID, tg,
		); err != nil {
			return Session{}, fmt.Errorf("crm: remove contact tag in CAS tx: %w", err)
		}
	}

	// Transactional email + consent update.
	if tr.EmailPatch != nil && len(emailCT) > 0 {
		consentAt := tr.EmailPatch.ConsentAt
		if consentAt.IsZero() {
			consentAt = now
		}
		if _, err := tx.ExecContext(ctx, `
UPDATE crm_contacts
SET email_ct = ?, email_hmac = ?, kek_id = ?, consent_at = ?, consent_source = ?, consent_flow_id = ?, updated_at = ?
WHERE id = ? AND principal_id = ?`,
			emailCT, emailHMAC, emailKEKID, formatTime(consentAt),
			strings.TrimSpace(tr.EmailPatch.ConsentSource), strings.TrimSpace(tr.EmailPatch.ConsentFlowID),
			nowStr, tr.ContactID, tr.PrincipalID,
		); err != nil {
			return Session{}, fmt.Errorf("crm: update contact email in CAS tx: %w", err)
		}
	}

	// Transactional webhook outbox inserts.
	for _, ob := range sealedOutboxes {
		maxAttempts := ob.in.MaxAttempts
		if maxAttempts <= 0 {
			maxAttempts = DefaultOutboxMaxAttempts
		}
		preset, _ := NormalizePreset(ob.in.Preset)
		if _, err := tx.ExecContext(ctx, `
INSERT INTO crm_webhook_outbox (
	id, principal_id, account_id, contact_id, flow_id, session_id,
	idempotency_key, url, preset, secret_vault_key, payload_ct, kek_id,
	status, attempts, max_attempts, next_attempt_at, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?)
ON CONFLICT(idempotency_key) DO NOTHING`,
			ob.id, tr.PrincipalID, tr.AccountID, tr.ContactID, tr.FlowID, tr.SessionID,
			ob.in.IdempotencyKey, ob.in.URL, preset, ob.in.SecretVaultKey, ob.ct, ob.kekID,
			string(OutboxPending), maxAttempts, nowStr, nowStr, nowStr,
		); err != nil {
			return Session{}, fmt.Errorf("crm: insert outbox item in CAS tx: %w", err)
		}
	}

	// Transactional handoff inbox alert.
	if tr.HandoffInbox != nil {
		snippet := strings.TrimSpace(tr.HandoffInbox.Reason)
		if snippet == "" {
			snippet = "Human handoff requested by DM flow"
		}
		textJSON, err := inbox.EncodeTextJSON(snippet, tr.HandoffInbox.Username)
		if err != nil {
			return Session{}, err
		}
		refID := "handoff:" + tr.SessionID
		if _, err := tx.ExecContext(ctx, `
INSERT INTO inbox_items (id, account_id, kind, ref_id, at, seen, text_json, processed_at)
VALUES (?, ?, ?, ?, ?, 0, ?, ?)
ON CONFLICT(account_id, kind, ref_id) DO NOTHING`,
			s.ids.New("inb"), tr.AccountID, InboxKindNeedsHuman, refID, nowStr, textJSON, nowStr,
		); err != nil {
			return Session{}, fmt.Errorf("crm: insert handoff inbox_item: %w", err)
		}
		if s.auditLog != nil {
			if _, err := s.auditLog.AppendTx(ctx, tx, audit.Entry{
				At:          now,
				PrincipalID: tr.PrincipalID,
				Actor:       "crm_flow",
				Action:      ActHandoffHuman,
				Target:      tr.AccountID,
				Detail: map[string]any{
					"flow_id":    tr.FlowID,
					"session_id": tr.SessionID,
					"contact_id": tr.ContactID,
				},
			}); err != nil {
				return Session{}, fmt.Errorf("crm: audit handoff: %w", err)
			}
		}
	}

	if tr.MarkCompleted || tr.NewStatus == SessionCompleted {
		if _, err := tx.ExecContext(ctx, `
UPDATE dm_flows SET stats_completed = stats_completed + 1, updated_at = ?
WHERE id = ? AND principal_id = ?`, nowStr, tr.FlowID, tr.PrincipalID); err != nil {
			return Session{}, fmt.Errorf("crm: increment stats_completed: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return Session{}, fmt.Errorf("crm: commit session CAS tx: %w", err)
	}
	committed = true

	return s.GetSessionByID(ctx, tr.SessionID)
}

// CheckAndBumpPacing enforces both the per-account hourly automated send cap (1..700)
// and the mandatory >= 5-second inter-send pacing gap inside dm_account_pacing using
// db.SerializeWrite (PG17 advisory lock) / _txlock=immediate (SQLite WAL) (FR-320).
func (s *Store) CheckAndBumpPacing(ctx context.Context, principalID, accountID string, hourlyCap int, now time.Time) (PacingDecision, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return PacingDecision{}, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	acctID := strings.TrimSpace(accountID)
	pid := strings.TrimSpace(principalID)
	if acctID == "" || pid == "" {
		return PacingDecision{}, errs.InvalidArgument("account_id", "principal_id and account_id are required")
	}
	if hourlyCap <= 0 {
		hourlyCap = DefaultHourlyCap
	}
	if hourlyCap > MaxHourlyCap {
		hourlyCap = MaxHourlyCap
	}
	if now.IsZero() {
		now = s.now()
	}
	now = now.UTC()
	bucket := now.Truncate(time.Hour).Format(time.RFC3339)

	for attempt := 0; attempt < 5; attempt++ {
		dec, err := s.checkAndBumpPacingOnce(ctx, pid, acctID, hourlyCap, bucket, now)
		if err != nil && store.IsRetryable(err) {
			continue
		}
		return dec, err
	}
	return PacingDecision{}, store.ErrBusy
}

func (s *Store) checkAndBumpPacingOnce(ctx context.Context, pid, acctID string, hourlyCap int, bucket string, now time.Time) (PacingDecision, error) {
	tx, err := s.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return PacingDecision{}, fmt.Errorf("crm: begin pacing tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if err := s.db.SerializeWrite(ctx, tx, "crm_pacing:"+acctID); err != nil {
		return PacingDecision{}, err
	}

	var (
		storedBucket string
		hourCount    int
		lastSentStr  string
	)
	err = tx.QueryRowContext(ctx, `
SELECT hour_bucket, hour_count, last_sent_at
FROM dm_account_pacing
WHERE account_id = ?`, acctID).Scan(&storedBucket, &hourCount, &lastSentStr)
	exists := true
	if errors.Is(err, sql.ErrNoRows) {
		exists = false
		hourCount = 0
	} else if err != nil {
		return PacingDecision{}, fmt.Errorf("crm: query dm_account_pacing: %w", err)
	}

	if exists {
		if lastSent := parseTime(lastSentStr); !lastSent.IsZero() {
			elapsed := now.Sub(lastSent)
			if elapsed < MinSendGap {
				return PacingDecision{
					Allowed:    false,
					Reason:     "pacing_gap",
					RetryAfter: MinSendGap - elapsed,
					HourCount:  hourCount,
					HourlyCap:  hourlyCap,
				}, nil
			}
		}
		if storedBucket != bucket {
			hourCount = 0
		}
		if hourCount >= hourlyCap {
			nextHour := now.Truncate(time.Hour).Add(time.Hour)
			return PacingDecision{
				Allowed:    false,
				Reason:     "hourly_cap",
				RetryAfter: nextHour.Sub(now),
				HourCount:  hourCount,
				HourlyCap:  hourlyCap,
			}, nil
		}
	}

	newCount := hourCount + 1
	nowStr := formatTime(now)
	if _, err := tx.ExecContext(ctx, `
INSERT INTO dm_account_pacing (account_id, principal_id, hour_bucket, hour_count, last_sent_at)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT(account_id) DO UPDATE SET
	principal_id = excluded.principal_id,
	hour_bucket  = excluded.hour_bucket,
	hour_count   = excluded.hour_count,
	last_sent_at = excluded.last_sent_at`,
		acctID, pid, bucket, newCount, nowStr,
	); err != nil {
		return PacingDecision{}, fmt.Errorf("crm: upsert dm_account_pacing: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return PacingDecision{}, fmt.Errorf("crm: commit pacing tx: %w", err)
	}
	committed = true

	return PacingDecision{
		Allowed:   true,
		HourCount: newCount,
		HourlyCap: hourlyCap,
	}, nil
}

func isUniqueConstraintError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint") ||
		strings.Contains(msg, "duplicate key") ||
		strings.Contains(msg, "sqlstate 23505")
}

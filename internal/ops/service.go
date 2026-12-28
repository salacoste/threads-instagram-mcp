// Package ops implements the operation lifecycle service (Prepare, Approve, Cancel, Reject,
// ExpireDue), read/list queries with principal isolation, and tool_code confirmation wiring
// (STORY-05-02, STORY-05-07, STORY-05-08).
package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/idgen"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const (
	// PreparedTTL is the lifetime of a PREPARED operation before it expires (OQ-11).
	PreparedTTL = 15 * time.Minute

	// ActorAgent identifies events initiated by the MCP agent.
	ActorAgent = "agent"
	// ActorSystem identifies events initiated by server background/expiry logic.
	ActorSystem = "system"

	// NotificationKindResourceUpdated is emitted on every operation phase change (STORY-05-08).
	NotificationKindResourceUpdated = "resource_updated"
	// NotificationKindHumanCode is emitted to deliver a local tool_code to the human (STORY-05-07).
	NotificationKindHumanCode = "human_code"

	sortableTimeLayout = "2006-01-02T15:04:05.000000000Z"
)

// HumanActor formats a principal ID as the canonical "human:<principal>" event actor.
func HumanActor(principal string) string {
	if strings.HasPrefix(principal, "human:") {
		return principal
	}
	if principal == "" {
		return "human:local"
	}
	return "human:" + principal
}

// OperationResourceURI returns the MCP resource URI for opID (STORY-05-08).
func OperationResourceURI(opID string) string {
	return "threads-instagram-mcp://operations/" + opID
}

// EventDetail is the closed allowlist of structured fields permitted in operation_events.detail_json
// (architecture section 8.2, invariant I5).
type EventDetail struct {
	Channel     string `json:"channel,omitempty"`
	Reason      string `json:"reason,omitempty"`
	ErrorCode   string `json:"error_code,omitempty"`
	ContainerID string `json:"container_id,omitempty"`
	MediaID     string `json:"media_id,omitempty"`
	Attempt     int    `json:"attempt,omitempty"`
}

// Releaser is the quota release port called when an operation transitions to EXPIRED or CANCELLED (I4).
type Releaser interface {
	Release(ctx context.Context, opID string) error
}

// AuditEvent describes one operation lifecycle transition emitted to an optional AuditHook.
type AuditEvent struct {
	At          time.Time
	PrincipalID string
	Actor       string
	Action      string
	OpID        string
	FromPhase   domain.Phase
	ToPhase     domain.Phase
	Detail      EventDetail
}

// AuditHook receives lifecycle audit notifications from Service.
type AuditHook interface {
	RecordOpEvent(ctx context.Context, ev AuditEvent) error
}

// Option customizes a Service created by New.
type Option func(*Service)

// WithNotifier configures a domain.Notifier for phase-change and human-code notifications.
func WithNotifier(n domain.Notifier) Option {
	return func(s *Service) { s.notifier = n }
}

// WithAuditHook configures an AuditHook called on operation transitions.
func WithAuditHook(h AuditHook) Option {
	return func(s *Service) { s.auditHook = h }
}

// WithCodes configures the confirm.Codes store used by RequestCode and ConfirmWithCode.
func WithCodes(c *confirm.Codes) Option {
	return func(s *Service) { s.codes = c }
}

// PrepareInput holds the inputs to Service.Prepare.
type PrepareInput struct {
	Principal string
	AccountID string
	Intent    domain.Intent
	Preview   string
	Actor     string
}

// Service manages the operation lifecycle with CAS transitions, digest verification, and event logging.
type Service struct {
	db        *store.DB
	clk       clock.Clock
	ids       idgen.IDGen
	releaser  Releaser
	notifier  domain.Notifier
	auditHook AuditHook
	codes     *confirm.Codes
}

// New constructs a Service backed by db, clk, ids, and an optional quota Releaser.
func New(db *store.DB, clk clock.Clock, ids idgen.IDGen, releaser Releaser, opts ...Option) *Service {
	s := &Service{
		db:       db,
		clk:      clk,
		ids:      ids,
		releaser: releaser,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// Prepare creates a new operation in phase PREPARED with a 15-minute TTL, computes its canonical
// PayloadDigest, and appends the initial "" -> PREPARED event.
func (s *Service) Prepare(ctx context.Context, in PrepareInput) (domain.Operation, error) {
	if s == nil || s.db == nil || s.clk == nil || s.ids == nil {
		return domain.Operation{}, errs.New(errs.CodeInternal, "ops service is not initialized")
	}
	digest, err := domain.PayloadDigest(in.Intent)
	if err != nil {
		return domain.Operation{}, errs.InvalidArgument("intent", err.Error())
	}
	intentBytes, err := json.Marshal(in.Intent)
	if err != nil {
		return domain.Operation{}, fmt.Errorf("ops: marshal intent: %w", err)
	}

	now := s.clk.Now().UTC()
	actor := in.Actor
	if actor == "" {
		actor = ActorAgent
	}

	op := domain.Operation{
		ID:            s.ids.New("op"),
		PrincipalID:   in.Principal,
		AccountID:     in.AccountID,
		Kind:          string(in.Intent.Kind()),
		Phase:         domain.PREPARED,
		Version:       1,
		IntentJSON:    string(intentBytes),
		PayloadDigest: digest,
		PreviewText:   in.Preview,
		ExpiresAt:     now.Add(PreparedTTL),
		CreatedAt:     now,
		UpdatedAt:     now,
	}

	if err := s.db.Operations().Insert(ctx, op); err != nil {
		return domain.Operation{}, fmt.Errorf("ops: prepare insert %s: %w", op.ID, err)
	}
	if err := s.insertInitialEvent(ctx, op.ID, now, actor, EventDetail{}); err != nil {
		return domain.Operation{}, fmt.Errorf("ops: prepare event %s: %w", op.ID, err)
	}

	if err := s.emitAudit(ctx, AuditEvent{
		At:          now,
		PrincipalID: op.PrincipalID,
		Actor:       actor,
		Action:      "operation.prepare",
		OpID:        op.ID,
		FromPhase:   "",
		ToPhase:     domain.PREPARED,
	}); err != nil {
		return domain.Operation{}, err
	}
	s.notifyResourceUpdated(ctx, op.ID)
	return op, nil
}

// Approve validates approval (non-zero, digest match, principal match), checks expiry,
// and transitions the operation PREPARED -> APPROVED via CAS.
func (s *Service) Approve(ctx context.Context, approval confirm.Approval) (domain.Operation, error) {
	if s == nil || s.db == nil || s.clk == nil {
		return domain.Operation{}, errs.New(errs.CodeInternal, "ops service is not initialized")
	}
	if !approval.Valid() || approval.OpID() == "" || approval.Digest() == "" {
		return domain.Operation{}, errs.New(errs.CodeConfirmationMismatch, "approval is invalid or empty")
	}

	op, err := s.db.Operations().Get(ctx, approval.OpID())
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return domain.Operation{}, errs.New(errs.CodeConfirmationMismatch, "operation not found for approval")
		}
		return domain.Operation{}, fmt.Errorf("ops: load operation %s: %w", approval.OpID(), err)
	}

	// Invariant I2: verify payload digest and principal binding before any mutation.
	if op.PayloadDigest != approval.Digest() || op.PrincipalID != approval.Principal() {
		return domain.Operation{}, errs.New(errs.CodeConfirmationMismatch, "approval does not match operation digest or principal")
	}

	if op.Phase != domain.PREPARED {
		return domain.Operation{}, errs.New(
			errs.CodeConflict,
			fmt.Sprintf("operation %s is in phase %s and cannot be approved", op.ID, op.Phase),
			errs.WithDetails{"phase": string(op.Phase)},
		)
	}

	now := s.clk.Now().UTC()
	if !op.ExpiresAt.IsZero() && !now.Before(op.ExpiresAt.UTC()) {
		if expErr := s.expireSingle(ctx, op, now); expErr != nil {
			return domain.Operation{}, expErr
		}
		return domain.Operation{}, errs.New(
			errs.CodeConflict,
			fmt.Sprintf("operation %s has expired", op.ID),
			errs.WithDetails{"phase": string(domain.EXPIRED)},
		)
	}

	approvedAt := approval.ApprovedAt()
	if approvedAt.IsZero() {
		approvedAt = now
	}
	patch := store.OpPatch{
		ConfirmChannel: approval.Channel(),
		ApprovedBy:     approval.Principal(),
		ApprovedAt:     approvedAt.UTC(),
	}
	if err := s.db.Operations().Transition(ctx, op.ID, domain.PREPARED, domain.APPROVED, patch); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return domain.Operation{}, s.conflictWithCurrentPhase(ctx, op.ID, op.Phase)
		}
		return domain.Operation{}, fmt.Errorf("ops: approve transition %s: %w", op.ID, err)
	}

	actor := HumanActor(approval.Principal())
	detail := EventDetail{Channel: approval.Channel()}
	if err := s.updateLatestTransitionEvent(ctx, op.ID, domain.PREPARED, domain.APPROVED, actor, detail); err != nil {
		return domain.Operation{}, fmt.Errorf("ops: update approve event %s: %w", op.ID, err)
	}

	updated, err := s.db.Operations().Get(ctx, op.ID)
	if err != nil {
		return domain.Operation{}, fmt.Errorf("ops: reload approved operation %s: %w", op.ID, err)
	}

	if err := s.emitAudit(ctx, AuditEvent{
		At:          now,
		PrincipalID: updated.PrincipalID,
		Actor:       actor,
		Action:      "operation.approve",
		OpID:        updated.ID,
		FromPhase:   domain.PREPARED,
		ToPhase:     domain.APPROVED,
		Detail:      detail,
	}); err != nil {
		return domain.Operation{}, err
	}
	s.notifyResourceUpdated(ctx, updated.ID)
	return updated, nil
}

// Cancel transitions opID from PREPARED, APPROVED, or SCHEDULED to CANCELLED and calls Releaser.Release.
func (s *Service) Cancel(ctx context.Context, opID, actor, reason string) (domain.Operation, error) {
	return s.cancelInternal(ctx, "", false, opID, actor, reason)
}

// CancelForPrincipal cancels opID only if it belongs to principal; otherwise returns not_found.
func (s *Service) CancelForPrincipal(ctx context.Context, principal, opID, actor, reason string) (domain.Operation, error) {
	return s.cancelInternal(ctx, principal, true, opID, actor, reason)
}

// Reject cancels a PREPARED operation on behalf of a human rejecting confirmation.
func (s *Service) Reject(ctx context.Context, opID, principal string) (domain.Operation, error) {
	actor := HumanActor(principal)
	if principal != "" {
		return s.cancelInternal(ctx, principal, true, opID, actor, "rejected_by_human")
	}
	return s.cancelInternal(ctx, "", false, opID, actor, "rejected_by_human")
}

func (s *Service) cancelInternal(ctx context.Context, principal string, enforcePrincipal bool, opID, actor, reason string) (domain.Operation, error) {
	if s == nil || s.db == nil || s.clk == nil {
		return domain.Operation{}, errs.New(errs.CodeInternal, "ops service is not initialized")
	}
	if opID == "" {
		return domain.Operation{}, errs.InvalidArgument("op_id", "operation id is required")
	}

	op, err := s.db.Operations().Get(ctx, opID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return domain.Operation{}, errs.New(errs.CodeNotFound, fmt.Sprintf("operation %q not found", opID))
		}
		return domain.Operation{}, fmt.Errorf("ops: load operation %s: %w", opID, err)
	}
	if enforcePrincipal && op.PrincipalID != principal {
		return domain.Operation{}, errs.New(errs.CodeNotFound, fmt.Sprintf("operation %q not found", opID))
	}

	if !domain.CanTransitionFor(domain.Kind(op.Kind), op.Phase, domain.CANCELLED) {
		return domain.Operation{}, errs.New(
			errs.CodeConflict,
			fmt.Sprintf("cannot cancel operation %s in phase %s", op.ID, op.Phase),
			errs.WithDetails{"phase": string(op.Phase)},
		)
	}

	if err := s.db.Operations().Transition(ctx, op.ID, op.Phase, domain.CANCELLED, store.OpPatch{}); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return domain.Operation{}, s.conflictWithCurrentPhase(ctx, op.ID, op.Phase)
		}
		return domain.Operation{}, fmt.Errorf("ops: cancel transition %s: %w", op.ID, err)
	}

	if actor == "" {
		actor = ActorAgent
	}
	detail := EventDetail{Reason: reason}
	if err := s.updateLatestTransitionEvent(ctx, op.ID, op.Phase, domain.CANCELLED, actor, detail); err != nil {
		return domain.Operation{}, fmt.Errorf("ops: update cancel event %s: %w", op.ID, err)
	}

	if err := s.release(ctx, op.ID); err != nil {
		return domain.Operation{}, fmt.Errorf("ops: release quota for cancelled %s: %w", op.ID, err)
	}

	updated, err := s.db.Operations().Get(ctx, op.ID)
	if err != nil {
		return domain.Operation{}, fmt.Errorf("ops: reload cancelled operation %s: %w", op.ID, err)
	}

	if err := s.emitAudit(ctx, AuditEvent{
		At:          s.clk.Now().UTC(),
		PrincipalID: updated.PrincipalID,
		Actor:       actor,
		Action:      "operation.cancel",
		OpID:        updated.ID,
		FromPhase:   op.Phase,
		ToPhase:     domain.CANCELLED,
		Detail:      detail,
	}); err != nil {
		return domain.Operation{}, err
	}
	s.notifyResourceUpdated(ctx, updated.ID)
	return updated, nil
}

// ExpireDue transitions every PREPARED operation whose expires_at <= now to EXPIRED with actor "system"
// and invokes Releaser.Release once per transitioned operation.
func (s *Service) ExpireDue(ctx context.Context) (int, error) {
	if s == nil || s.db == nil || s.clk == nil {
		return 0, errs.New(errs.CodeInternal, "ops service is not initialized")
	}

	now := s.clk.Now().UTC()
	nowStr := now.Format(sortableTimeLayout)

	rows, err := s.db.SQL().QueryContext(ctx,
		`SELECT id, principal_id FROM operations WHERE phase = ? AND expires_at != '' AND expires_at <= ? ORDER BY id ASC`,
		string(domain.PREPARED), nowStr,
	)
	if err != nil {
		return 0, fmt.Errorf("ops: list due operations: %w", err)
	}

	type dueOp struct {
		id          string
		principalID string
	}
	var due []dueOp
	for rows.Next() {
		var d dueOp
		if scanErr := rows.Scan(&d.id, &d.principalID); scanErr != nil {
			_ = rows.Close()
			return 0, fmt.Errorf("ops: scan due operation: %w", scanErr)
		}
		due = append(due, d)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, fmt.Errorf("ops: iterate due operations: %w", err)
	}
	if err := rows.Close(); err != nil {
		return 0, fmt.Errorf("ops: close due operations rows: %w", err)
	}

	expired := 0
	for _, d := range due {
		transitioned, err := s.tryExpireSingle(ctx, d.id, d.principalID, now)
		if err != nil {
			return expired, err
		}
		if transitioned {
			expired++
		}
	}
	return expired, nil
}

func (s *Service) expireSingle(ctx context.Context, op domain.Operation, now time.Time) error {
	_, err := s.tryExpireSingle(ctx, op.ID, op.PrincipalID, now)
	return err
}

func (s *Service) tryExpireSingle(ctx context.Context, opID, principalID string, now time.Time) (bool, error) {
	err := s.db.Operations().Transition(ctx, opID, domain.PREPARED, domain.EXPIRED, store.OpPatch{})
	if err != nil {
		if errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		return false, fmt.Errorf("ops: expire transition %s: %w", opID, err)
	}

	detail := EventDetail{Reason: "expired"}
	if err := s.updateLatestTransitionEvent(ctx, opID, domain.PREPARED, domain.EXPIRED, ActorSystem, detail); err != nil {
		return true, fmt.Errorf("ops: update expire event %s: %w", opID, err)
	}
	if err := s.release(ctx, opID); err != nil {
		return true, fmt.Errorf("ops: release quota for expired %s: %w", opID, err)
	}
	if err := s.emitAudit(ctx, AuditEvent{
		At:          now,
		PrincipalID: principalID,
		Actor:       ActorSystem,
		Action:      "operation.expire",
		OpID:        opID,
		FromPhase:   domain.PREPARED,
		ToPhase:     domain.EXPIRED,
		Detail:      detail,
	}); err != nil {
		return true, err
	}
	s.notifyResourceUpdated(ctx, opID)
	return true, nil
}

func (s *Service) insertInitialEvent(ctx context.Context, opID string, at time.Time, actor string, detail EventDetail) error {
	detailJSON, err := encodeEventDetail(detail)
	if err != nil {
		return err
	}
	_, err = s.db.SQL().ExecContext(ctx,
		`INSERT INTO operation_events (op_id, at, from_phase, to_phase, actor, detail_json) VALUES (?, ?, '', ?, ?, ?)`,
		opID, at.UTC().Format(sortableTimeLayout), string(domain.PREPARED), actor, detailJSON,
	)
	return err
}

func (s *Service) updateLatestTransitionEvent(ctx context.Context, opID string, from, to domain.Phase, actor string, detail EventDetail) error {
	detailJSON, err := encodeEventDetail(detail)
	if err != nil {
		return err
	}
	_, err = s.db.SQL().ExecContext(ctx, `
UPDATE operation_events
SET actor = ?, detail_json = ?
WHERE id = (
	SELECT id FROM operation_events
	WHERE op_id = ? AND from_phase = ? AND to_phase = ?
	ORDER BY id DESC LIMIT 1
)`,
		actor, detailJSON, opID, string(from), string(to),
	)
	return err
}

func encodeEventDetail(detail EventDetail) (string, error) {
	b, err := json.Marshal(detail)
	if err != nil {
		return "", fmt.Errorf("ops: marshal event detail: %w", err)
	}
	return string(obs.RedactJSON(b)), nil
}

func (s *Service) conflictWithCurrentPhase(ctx context.Context, opID string, fallback domain.Phase) *errs.Error {
	phase := fallback
	if cur, err := s.db.Operations().Get(ctx, opID); err == nil {
		phase = cur.Phase
	}
	return errs.New(
		errs.CodeConflict,
		fmt.Sprintf("operation %s changed phase concurrently", opID),
		errs.WithDetails{"phase": string(phase)},
	)
}

func (s *Service) release(ctx context.Context, opID string) error {
	if s.releaser == nil {
		return nil
	}
	return s.releaser.Release(ctx, opID)
}

func (s *Service) emitAudit(ctx context.Context, ev AuditEvent) error {
	if s.auditHook == nil {
		return nil
	}
	return s.auditHook.RecordOpEvent(ctx, ev)
}

func (s *Service) notifyResourceUpdated(ctx context.Context, opID string) {
	if s.notifier == nil {
		return
	}
	_ = s.notifier.Notify(ctx, domain.Notification{
		Kind:    NotificationKindResourceUpdated,
		OpID:    opID,
		Message: OperationResourceURI(opID),
	})
}

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
)

// sortableTimeLayout is fixed-width UTC RFC3339 with nanosecond precision so SQLite
// string comparisons (<, >, ORDER BY) match chronological order exactly.
const sortableTimeLayout = "2006-01-02T15:04:05.000000000Z"

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(sortableTimeLayout)
}

func parseTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

type queryExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type opsRepo struct {
	db *DB
	tx *sql.Tx
}

func (r *opsRepo) qe() queryExecer {
	if r.tx != nil {
		return r.tx
	}
	return r.db.sqlDB
}

func (r *opsRepo) Insert(ctx context.Context, op domain.Operation) error {
	if op.CreatedAt.IsZero() {
		return fmt.Errorf("store: insert operation %s: created_at must not be zero", op.ID)
	}
	const q = `
INSERT INTO operations (
	id, principal_id, account_id, kind, phase, version,
	intent_json, payload_digest, preview_text,
	confirm_channel, approved_by, approved_at, expires_at, scheduled_at,
	container_ids_json, media_id, permalink, error_json, attempts,
	created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

	_, err := r.qe().ExecContext(ctx, q,
		op.ID, op.PrincipalID, op.AccountID, op.Kind, string(op.Phase), op.Version,
		op.IntentJSON, op.PayloadDigest, op.PreviewText,
		op.ConfirmChannel, op.ApprovedBy, formatTime(op.ApprovedAt), formatTime(op.ExpiresAt), formatTime(op.ScheduledAt),
		op.ContainerIDsJSON, op.MediaID, op.Permalink, redactJSONString(op.ErrorJSON), op.Attempts,
		formatTime(op.CreatedAt), formatTime(op.UpdatedAt),
	)
	if err != nil {
		return fmt.Errorf("store: insert operation %s: %w", op.ID, err)
	}
	return nil
}

const selectOperationCols = `
	id, principal_id, account_id, kind, phase, version,
	intent_json, payload_digest, preview_text,
	confirm_channel, approved_by, approved_at, expires_at, scheduled_at,
	container_ids_json, media_id, permalink, error_json, attempts,
	created_at, updated_at`

func scanOperation(scan func(dest ...any) error) (domain.Operation, error) {
	var (
		op          domain.Operation
		phase       string
		approvedAt  string
		expiresAt   string
		scheduledAt string
		createdAt   string
		updatedAt   string
	)
	err := scan(
		&op.ID, &op.PrincipalID, &op.AccountID, &op.Kind, &phase, &op.Version,
		&op.IntentJSON, &op.PayloadDigest, &op.PreviewText,
		&op.ConfirmChannel, &op.ApprovedBy, &approvedAt, &expiresAt, &scheduledAt,
		&op.ContainerIDsJSON, &op.MediaID, &op.Permalink, &op.ErrorJSON, &op.Attempts,
		&createdAt, &updatedAt,
	)
	if err != nil {
		return domain.Operation{}, err
	}
	op.Phase = domain.Phase(phase)

	if op.ApprovedAt, err = parseTime(approvedAt); err != nil {
		return domain.Operation{}, fmt.Errorf("store: parse approved_at: %w", err)
	}
	if op.ExpiresAt, err = parseTime(expiresAt); err != nil {
		return domain.Operation{}, fmt.Errorf("store: parse expires_at: %w", err)
	}
	if op.ScheduledAt, err = parseTime(scheduledAt); err != nil {
		return domain.Operation{}, fmt.Errorf("store: parse scheduled_at: %w", err)
	}
	if op.CreatedAt, err = parseTime(createdAt); err != nil {
		return domain.Operation{}, fmt.Errorf("store: parse created_at: %w", err)
	}
	if op.UpdatedAt, err = parseTime(updatedAt); err != nil {
		return domain.Operation{}, fmt.Errorf("store: parse updated_at: %w", err)
	}
	return op, nil
}

func (r *opsRepo) Get(ctx context.Context, id string) (domain.Operation, error) {
	const q = `SELECT` + selectOperationCols + ` FROM operations WHERE id = ?`
	row := r.qe().QueryRowContext(ctx, q, id)
	op, err := scanOperation(row.Scan)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.Operation{}, ErrNotFound
		}
		return domain.Operation{}, fmt.Errorf("store: get operation %s: %w", id, err)
	}
	return op, nil
}

func (r *opsRepo) Transition(ctx context.Context, id string, from, to domain.Phase, patch OpPatch) error {
	if r.tx == nil {
		return r.db.InTx(ctx, func(repos Repos) error {
			return repos.Operations.Transition(ctx, id, from, to, patch)
		})
	}

	var (
		curPhase   string
		curVersion int64
	)
	err := r.tx.QueryRowContext(ctx, `SELECT phase, version FROM operations WHERE id = ?`, id).Scan(&curPhase, &curVersion)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return fmt.Errorf("store: select operation %s for transition: %w", id, err)
	}
	if curPhase != string(from) {
		return ErrConflict
	}

	nowStr := formatTime(r.db.now())
	approvedAtStr := formatTime(patch.ApprovedAt)
	scheduledAtStr := formatTime(patch.ScheduledAt)

	const updateQ = `
UPDATE operations
SET phase              = ?,
    version            = version + 1,
    updated_at         = ?,
    confirm_channel    = CASE WHEN ? != '' THEN ? ELSE confirm_channel END,
    approved_by        = CASE WHEN ? != '' THEN ? ELSE approved_by END,
    approved_at        = CASE WHEN ? != '' THEN ? ELSE approved_at END,
    scheduled_at       = CASE WHEN ? != '' THEN ? ELSE scheduled_at END,
    container_ids_json = CASE WHEN ? != '' THEN ? ELSE container_ids_json END,
    media_id           = CASE WHEN ? != '' THEN ? ELSE media_id END,
    permalink          = CASE WHEN ? != '' THEN ? ELSE permalink END,
    error_json         = CASE WHEN ? != '' THEN ? ELSE error_json END,
    attempts           = CASE WHEN ? != 0  THEN ? ELSE attempts END
WHERE id = ? AND phase = ? AND version = ?`

	redactedErrJSON := redactJSONString(patch.ErrorJSON)

	res, err := r.tx.ExecContext(ctx, updateQ,
		string(to),
		nowStr,
		patch.ConfirmChannel, patch.ConfirmChannel,
		patch.ApprovedBy, patch.ApprovedBy,
		approvedAtStr, approvedAtStr,
		scheduledAtStr, scheduledAtStr,
		patch.ContainerIDsJSON, patch.ContainerIDsJSON,
		patch.MediaID, patch.MediaID,
		patch.Permalink, patch.Permalink,
		redactedErrJSON, redactedErrJSON,
		patch.Attempts, patch.Attempts,
		id, string(from), curVersion,
	)
	if err != nil {
		return fmt.Errorf("store: update operation %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: rows affected for operation %s: %w", id, err)
	}
	if n == 0 {
		return ErrConflict
	}

	eventDetail := "{}"
	if patch.ErrorJSON != "" {
		eventDetail = patch.ErrorJSON
	}
	if err := insertOperationEvent(ctx, r.tx, id, nowStr, string(from), string(to), patch.ApprovedBy, eventDetail); err != nil {
		return fmt.Errorf("store: insert operation_event for %s: %w", id, err)
	}
	return nil
}

func (r *opsRepo) ListStuck(ctx context.Context, phases []domain.Phase, olderThan time.Time) ([]domain.Operation, error) {
	if len(phases) == 0 {
		return nil, nil
	}

	placeholders := make([]string, len(phases))
	args := make([]any, 0, len(phases)+1)
	for i, p := range phases {
		placeholders[i] = "?"
		args = append(args, string(p))
	}
	args = append(args, formatTime(olderThan))

	//nolint:gosec // placeholders contains only literal "?" markers joined by commas.
	q := `SELECT` + selectOperationCols + ` FROM operations WHERE phase IN (` +
		strings.Join(placeholders, ",") +
		`) AND updated_at != '' AND updated_at < ? ORDER BY id ASC`

	rows, err := r.qe().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list stuck operations: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []domain.Operation
	for rows.Next() {
		op, err := scanOperation(rows.Scan)
		if err != nil {
			return nil, fmt.Errorf("store: scan stuck operation: %w", err)
		}
		out = append(out, op)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate stuck operations: %w", err)
	}
	return out, nil
}

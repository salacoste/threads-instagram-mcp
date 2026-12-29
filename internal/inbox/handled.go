package inbox

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

// MaxMarkHandledItems is the maximum number of inbox item IDs accepted by a single MarkHandled call.
const MaxMarkHandledItems = 100

// NormalizeItemIDs validates that itemIDs contains between 1 and MaxMarkHandledItems entries,
// rejects blank entries, trims whitespace, and returns deduplicated IDs preserving first-seen order.
func NormalizeItemIDs(itemIDs []string) ([]string, error) {
	if len(itemIDs) < 1 || len(itemIDs) > MaxMarkHandledItems {
		return nil, errs.InvalidArgument(
			"item_ids",
			fmt.Sprintf("item_ids must contain between 1 and %d items", MaxMarkHandledItems),
		)
	}
	seen := make(map[string]struct{}, len(itemIDs))
	deduped := make([]string, 0, len(itemIDs))
	for _, raw := range itemIDs {
		id := strings.TrimSpace(raw)
		if id == "" {
			return nil, errs.InvalidArgument("item_ids", "item_ids must not contain empty values")
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		deduped = append(deduped, id)
	}
	return deduped, nil
}

// MarkHandled idempotently records handled state for itemIDs under principalID.
// Returns the number of distinct item IDs upserted.
func MarkHandled(
	ctx context.Context,
	db *store.DB,
	principalID string,
	itemIDs []string,
	handled bool,
) (int, error) {
	if db == nil || db.SQL() == nil {
		return 0, errs.New(errs.CodeInternal, "inbox database is not initialized")
	}
	pid := strings.TrimSpace(principalID)
	if pid == "" {
		return 0, errs.InvalidArgument("principal_id", "principal_id is required")
	}
	deduped, err := NormalizeItemIDs(itemIDs)
	if err != nil {
		return 0, err
	}

	handledInt := 0
	if handled {
		handledInt = 1
	}
	nowStr := time.Now().UTC().Format(sortableTimeLayout)

	tx, err := db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("inbox: begin mark handled tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if err := db.SerializeWrite(ctx, tx, "inbox_handled:"+pid); err != nil {
		return 0, err
	}

	stmt, err := tx.PrepareContext(ctx, `
INSERT INTO inbox_handled (principal_id, item_id, handled, updated_at)
VALUES (?, ?, ?, ?)
ON CONFLICT(principal_id, item_id) DO UPDATE SET
    handled = excluded.handled,
    updated_at = excluded.updated_at`)
	if err != nil {
		return 0, fmt.Errorf("inbox: prepare mark handled: %w", err)
	}
	defer func() { _ = stmt.Close() }()

	for _, id := range deduped {
		if _, err := stmt.ExecContext(ctx, pid, id, handledInt, nowStr); err != nil {
			return 0, fmt.Errorf("inbox: upsert handled state for %q: %w", id, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("inbox: commit mark handled tx: %w", err)
	}
	committed = true
	return len(deduped), nil
}

// HandledMap returns the persisted handled status (true for handled=1, false for handled=0)
// for the requested itemIDs scoped to principalID. Missing items are omitted from the map.
func HandledMap(
	ctx context.Context,
	db *store.DB,
	principalID string,
	itemIDs []string,
) (map[string]bool, error) {
	if db == nil || db.SQL() == nil {
		return nil, errs.New(errs.CodeInternal, "inbox database is not initialized")
	}
	pid := strings.TrimSpace(principalID)
	if pid == "" {
		return nil, errs.InvalidArgument("principal_id", "principal_id is required")
	}

	seen := make(map[string]struct{}, len(itemIDs))
	deduped := make([]string, 0, len(itemIDs))
	for _, raw := range itemIDs {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		deduped = append(deduped, id)
	}
	if len(deduped) == 0 {
		return map[string]bool{}, nil
	}

	out := make(map[string]bool, len(deduped))
	const chunkSize = 200
	for start := 0; start < len(deduped); start += chunkSize {
		end := start + chunkSize
		if end > len(deduped) {
			end = len(deduped)
		}
		chunk := deduped[start:end]
		if err := queryHandledChunk(ctx, db.SQL(), pid, chunk, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func queryHandledChunk(
	ctx context.Context,
	sqlDB *sql.DB,
	principalID string,
	chunk []string,
	out map[string]bool,
) error {
	placeholders := make([]string, len(chunk))
	args := make([]any, 0, 1+len(chunk))
	args = append(args, principalID)
	for i, id := range chunk {
		placeholders[i] = "?"
		args = append(args, id)
	}

	query := "SELECT item_id, handled FROM inbox_handled WHERE principal_id = ? AND item_id IN (" +
		strings.Join(placeholders, ",") + ")" // #nosec G202 -- placeholders are static "?" markers, values are bound parameters
	rows, err := sqlDB.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("inbox: query handled map: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var (
			itemID     string
			handledInt int
		)
		if err := rows.Scan(&itemID, &handledInt); err != nil {
			return fmt.Errorf("inbox: scan handled row: %w", err)
		}
		out[itemID] = handledInt != 0
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("inbox: iterate handled rows: %w", err)
	}
	return nil
}

// AllHandledIDs returns a set of all item_ids marked handled=1 for principalID.
func AllHandledIDs(ctx context.Context, db *store.DB, principalID string) (map[string]bool, error) {
	if db == nil || db.SQL() == nil {
		return nil, errs.New(errs.CodeInternal, "inbox database is not initialized")
	}
	pid := strings.TrimSpace(principalID)
	if pid == "" {
		return nil, errs.InvalidArgument("principal_id", "principal_id is required")
	}

	rows, err := db.SQL().QueryContext(ctx, `
SELECT item_id
FROM inbox_handled
WHERE principal_id = ? AND handled = 1`, pid)
	if err != nil {
		return nil, fmt.Errorf("inbox: query handled ids: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make(map[string]bool)
	for rows.Next() {
		var itemID string
		if err := rows.Scan(&itemID); err != nil {
			return nil, fmt.Errorf("inbox: scan handled id: %w", err)
		}
		out[itemID] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("inbox: iterate handled ids: %w", err)
	}
	return out, nil
}

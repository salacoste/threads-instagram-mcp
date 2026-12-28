package accounts

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

type tokenRow struct {
	accountID string
	kind      string
	ct        []byte
}

type metaAppRow struct {
	id string
	ct []byte
}

type vaultRow struct {
	name string
	ct   []byte
}

// Rotate rewraps every sealed DEK across tokens, meta_apps, and vault_items from oldKEK to newKEK
// inside a single atomic SQLite transaction (STORY-03-03).
// Data ciphertexts remain unchanged; only the wrapped DEK and kek_id are updated.
// If any row is corrupt or the commit fails, no row is modified.
func Rotate(ctx context.Context, db *store.DB, oldKEK, newKEK secrets.KEKProvider) (RotateReport, error) {
	if db == nil {
		return RotateReport{}, errs.New(errs.CodeInternal, "rotate requires a database")
	}
	if oldKEK == nil || newKEK == nil {
		return RotateReport{}, errs.New(errs.CodeKEKUnavailable, "both old and new KEK providers are required")
	}

	oldID, oldKey, err := oldKEK.KEK(ctx)
	if err != nil {
		return RotateReport{}, err
	}
	defer clear(oldKey)

	newID, newKey, err := newKEK.KEK(ctx)
	if err != nil {
		return RotateReport{}, err
	}
	defer clear(newKey)

	if len(oldKey) != secrets.KEKSize || len(newKey) != secrets.KEKSize {
		return RotateReport{}, errs.New(errs.CodeKEKUnavailable, "KEK must be 32 bytes")
	}
	if oldID == "" {
		oldID = secrets.KEKID(oldKey)
	}
	if newID == "" {
		newID = secrets.KEKID(newKey)
	}

	// Honor store.DB beforeCommit hooks (e.g. testkit.DB.FailNextCommit) before writing.
	if err := db.InTx(ctx, func(_ store.Repos) error { return nil }); err != nil {
		return RotateReport{}, fmt.Errorf("accounts: rotate commit check: %w", err)
	}

	tx, err := db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return RotateReport{}, fmt.Errorf("accounts: rotate begin tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	byTable := map[string]int{
		"tokens":      0,
		"meta_apps":   0,
		"vault_items": 0,
	}

	// 1. Rewrap tokens.ct and update tokens.kek_id.
	tokRows, err := readAllTokens(ctx, tx)
	if err != nil {
		return RotateReport{}, err
	}
	for _, r := range tokRows {
		rewrapped, err := secrets.Rewrap(r.ct, TokenAAD(r.accountID, r.kind), oldKey, newID, newKey)
		if err != nil {
			return RotateReport{}, fmt.Errorf("accounts: rotate tokens (%s/%s): %w", r.accountID, r.kind, err)
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE tokens SET ct = ?, kek_id = ? WHERE account_id = ? AND kind = ?`,
			rewrapped, newID, r.accountID, r.kind,
		); err != nil {
			return RotateReport{}, fmt.Errorf("accounts: rotate update tokens (%s/%s): %w", r.accountID, r.kind, err)
		}
		byTable["tokens"]++
	}

	// 2. Rewrap meta_apps.client_secret_ct.
	appRows, err := readAllMetaApps(ctx, tx)
	if err != nil {
		return RotateReport{}, err
	}
	for _, r := range appRows {
		rewrapped, err := secrets.Rewrap(r.ct, nil, oldKey, newID, newKey)
		if err != nil {
			return RotateReport{}, fmt.Errorf("accounts: rotate meta_apps (%s): %w", r.id, err)
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE meta_apps SET client_secret_ct = ? WHERE id = ?`,
			rewrapped, r.id,
		); err != nil {
			return RotateReport{}, fmt.Errorf("accounts: rotate update meta_apps (%s): %w", r.id, err)
		}
		byTable["meta_apps"]++
	}

	// 3. Rewrap vault_items.ct and update vault_items.kek_id.
	vRows, err := readAllVaultItems(ctx, tx)
	if err != nil {
		return RotateReport{}, err
	}
	for _, r := range vRows {
		aad := []byte("vault:" + r.name)
		rewrapped, err := secrets.Rewrap(r.ct, aad, oldKey, newID, newKey)
		if err != nil {
			return RotateReport{}, fmt.Errorf("accounts: rotate vault_items (%s): %w", r.name, err)
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE vault_items SET ct = ?, kek_id = ? WHERE name = ?`,
			rewrapped, newID, r.name,
		); err != nil {
			return RotateReport{}, fmt.Errorf("accounts: rotate update vault_items (%s): %w", r.name, err)
		}
		byTable["vault_items"]++
	}

	if err := tx.Commit(); err != nil {
		return RotateReport{}, fmt.Errorf("accounts: rotate commit: %w", err)
	}
	committed = true

	total := byTable["tokens"] + byTable["meta_apps"] + byTable["vault_items"]
	return RotateReport{
		Rows:     total,
		ByTable:  byTable,
		OldKEKID: oldID,
		NewKEKID: newID,
	}, nil
}

func readAllTokens(ctx context.Context, tx *sql.Tx) ([]tokenRow, error) {
	rows, err := tx.QueryContext(ctx, `SELECT account_id, kind, ct FROM tokens ORDER BY account_id, kind`)
	if err != nil {
		return nil, fmt.Errorf("accounts: rotate query tokens: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []tokenRow
	for rows.Next() {
		var r tokenRow
		if err := rows.Scan(&r.accountID, &r.kind, &r.ct); err != nil {
			return nil, fmt.Errorf("accounts: rotate scan tokens: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("accounts: rotate tokens rows: %w", err)
	}
	return out, nil
}

func readAllMetaApps(ctx context.Context, tx *sql.Tx) ([]metaAppRow, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, client_secret_ct FROM meta_apps ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("accounts: rotate query meta_apps: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []metaAppRow
	for rows.Next() {
		var r metaAppRow
		if err := rows.Scan(&r.id, &r.ct); err != nil {
			return nil, fmt.Errorf("accounts: rotate scan meta_apps: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("accounts: rotate meta_apps rows: %w", err)
	}
	return out, nil
}

func readAllVaultItems(ctx context.Context, tx *sql.Tx) ([]vaultRow, error) {
	rows, err := tx.QueryContext(ctx, `SELECT name, ct FROM vault_items ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("accounts: rotate query vault_items: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []vaultRow
	for rows.Next() {
		var r vaultRow
		if err := rows.Scan(&r.name, &r.ct); err != nil {
			return nil, fmt.Errorf("accounts: rotate scan vault_items: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("accounts: rotate vault_items rows: %w", err)
	}
	return out, nil
}

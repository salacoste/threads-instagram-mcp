package secrets

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

// Vault stores named secrets sealed via an Envelope in the vault_items table.
type Vault struct {
	db  *store.DB
	env *Envelope
	clk clock.Clock
}

// NewVault returns a Vault backed by db, sealing items with env and timestamping with clk.
func NewVault(db *store.DB, env *Envelope, clk clock.Clock) *Vault {
	if clk == nil {
		clk = clock.Real{}
	}
	return &Vault{
		db:  db,
		env: env,
		clk: clk,
	}
}

func vaultAAD(name string) []byte {
	return []byte("vault:" + name)
}

// Put seals plain with AAD "vault:<name>" and upserts it into vault_items.
func (v *Vault) Put(ctx context.Context, name string, plain []byte) error {
	if name == "" {
		return errs.InvalidArgument("name", "vault secret name is required")
	}
	ct, err := v.env.Seal(ctx, plain, vaultAAD(name))
	if err != nil {
		return err
	}
	kekID, err := ExtractKEKID(ct)
	if err != nil {
		return fmt.Errorf("secrets: vault extract kek_id: %w", err)
	}
	updatedAt := v.clk.Now().UTC().Format(time.RFC3339Nano)

	_, err = v.db.SQL().ExecContext(ctx, `
		INSERT INTO vault_items (name, ct, kek_id, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET
			ct = excluded.ct,
			kek_id = excluded.kek_id,
			updated_at = excluded.updated_at
	`, name, ct, kekID, updatedAt)
	if err != nil {
		return fmt.Errorf("secrets: vault put %q: %w", name, err)
	}
	return nil
}

// Get retrieves and opens the named secret from vault_items.
// Returns ErrNotFound if no item with name exists.
func (v *Vault) Get(ctx context.Context, name string) ([]byte, error) {
	if name == "" {
		return nil, errs.InvalidArgument("name", "vault secret name is required")
	}
	var ct []byte
	err := v.db.SQL().QueryRowContext(ctx, `SELECT ct FROM vault_items WHERE name = ?`, name).Scan(&ct)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("secrets: vault get %q: %w", name, err)
	}
	return v.env.Open(ctx, ct, vaultAAD(name))
}

// Delete removes the named secret from vault_items. Deleting a non-existent name is a no-op.
func (v *Vault) Delete(ctx context.Context, name string) error {
	if name == "" {
		return errs.InvalidArgument("name", "vault secret name is required")
	}
	_, err := v.db.SQL().ExecContext(ctx, `DELETE FROM vault_items WHERE name = ?`, name)
	if err != nil {
		return fmt.Errorf("secrets: vault delete %q: %w", name, err)
	}
	return nil
}

// ListNames returns all stored vault item names in lexicographical order.
func (v *Vault) ListNames(ctx context.Context) ([]string, error) {
	rows, err := v.db.SQL().QueryContext(ctx, `SELECT name FROM vault_items ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("secrets: vault list: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("secrets: vault list scan: %w", err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("secrets: vault list rows: %w", err)
	}
	return names, nil
}

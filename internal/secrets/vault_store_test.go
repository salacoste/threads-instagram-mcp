package secrets_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-03-01-11
// FR-010 AC1
func TestVault_NamedSecretsSealed(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	key := testKey(0x55)
	env := secrets.NewEnvelope(secrets.StaticKEK("", key))
	vault := secrets.NewVault(db.DB, env, clk)

	markers := testkit.MarkerSecrets()
	items := map[string][]byte{
		"meta_app_secret:app_1": []byte(markers.AppSecret),
		"request_state_hmac":    []byte(markers.HMACKey),
		"approval_code_pepper":  []byte(markers.Pepper),
	}

	for name, val := range items {
		if err := vault.Put(ctx, name, val); err != nil {
			t.Fatalf("Vault.Put(%q) = %v", name, err)
		}
	}

	// Verify round-trip Get and raw vault_items rows.
	wantKEKID := secrets.KEKID(key)
	for name, wantVal := range items {
		got, err := vault.Get(ctx, name)
		if err != nil {
			t.Fatalf("Vault.Get(%q) = %v", name, err)
		}
		if !bytes.Equal(got, wantVal) {
			t.Errorf("Vault.Get(%q) = %q, want %q", name, got, wantVal)
		}

		var rawCT []byte
		var kekID string
		if err := db.SQL().QueryRowContext(ctx, `SELECT ct, kek_id FROM vault_items WHERE name = ?`, name).Scan(&rawCT, &kekID); err != nil {
			t.Fatalf("query raw vault_items(%q) = %v", name, err)
		}
		testkit.ScanForMarkers(t, "vault_items.ct:"+name, rawCT)
		if kekID != wantKEKID {
			t.Errorf("vault_items(%q).kek_id = %q, want %q", name, kekID, wantKEKID)
		}
	}

	// Scan persisted storage bytes for marker secrets.
	dbBytes := testkit.RawStorageBytes(t, db)
	testkit.ScanForMarkers(t, "db-storage", dbBytes)

	t.Run("list-and-delete", func(t *testing.T) {
		names, err := vault.ListNames(ctx)
		if err != nil {
			t.Fatalf("ListNames() = %v", err)
		}
		want := []string{"approval_code_pepper", "meta_app_secret:app_1", "request_state_hmac"}
		if !slices.Equal(names, want) {
			t.Errorf("ListNames() = %v, want %v", names, want)
		}

		if err := vault.Delete(ctx, "request_state_hmac"); err != nil {
			t.Fatalf("Delete() = %v", err)
		}
		if _, err := vault.Get(ctx, "request_state_hmac"); !errors.Is(err, secrets.ErrNotFound) {
			t.Errorf("Get(deleted) err = %v, want ErrNotFound", err)
		}
	})

	t.Run("migration-0002-tokens-source-check", func(t *testing.T) {
		// Verify 0002_vault.sql rejects invalid tokens.source values.
		_, err := db.SQL().ExecContext(ctx,
			`INSERT INTO tokens (account_id, kind, ct, kek_id, source) VALUES ('acc_x', 'long_lived', X'01', 'k1', 'manual')`)
		if err == nil {
			t.Fatal("INSERT INTO tokens with source='manual' succeeded, want CHECK constraint failure")
		}
	})
}

package confirm_test

import (
	"bytes"
	"context"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-05-05-7
// FR-035 AC2
func TestStateKey_PersistedSealedAndStable(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db1 := testkit.NewDB(t, store.WithClock(clk))
	kek := secrets.StaticKEK("test-kek", []byte("0123456789abcdef0123456789abcdef"))

	v1 := secrets.NewVault(db1.DB, secrets.NewEnvelope(kek), clk)
	k1, err := confirm.LoadOrCreateStateKey(ctx, v1)
	if err != nil {
		t.Fatalf("first LoadOrCreateStateKey: %v", err)
	}
	if len(k1) != 32 {
		t.Fatalf("key length = %d, want 32", len(k1))
	}

	// Second call on same vault returns the exact same key.
	k1Again, err := confirm.LoadOrCreateStateKey(ctx, v1)
	if err != nil {
		t.Fatalf("second LoadOrCreateStateKey: %v", err)
	}
	if !bytes.Equal(k1, k1Again) {
		t.Fatal("second call returned a different key")
	}

	// Simulate a second process opening the same database URL.
	db2, err := store.Open(ctx, db1.URL(), store.WithClock(clk))
	if err != nil {
		t.Fatalf("reopen db: %v", err)
	}
	defer func() { _ = db2.Close() }()

	v2 := secrets.NewVault(db2, secrets.NewEnvelope(kek), clk)
	k2, err := confirm.LoadOrCreateStateKey(ctx, v2)
	if err != nil {
		t.Fatalf("second-process LoadOrCreateStateKey: %v", err)
	}
	if !bytes.Equal(k1, k2) {
		t.Fatal("second process loaded a different state key")
	}

	// Verify the stored ciphertext row in vault_items is not plaintext.
	var storedCT []byte
	if err := db1.SQL().QueryRowContext(ctx,
		`SELECT ct FROM vault_items WHERE name = ?`, confirm.StateKeyVaultName,
	).Scan(&storedCT); err != nil {
		t.Fatalf("query vault_items: %v", err)
	}
	if bytes.Contains(storedCT, k1) {
		t.Fatal("vault_items.ct contains plaintext request_state_key")
	}
}

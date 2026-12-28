package accounts_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-03-01-8
// FR-010 AC1
func TestTokenStore_CiphertextAtRest(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	te := newTestEnv(t, clk)
	markers := testkit.MarkerSecrets()

	acct := seedAccountAndToken(
		t, te, "pr_1", "u_1", "alice", markers.MetaToken, accounts.TokenSourceOAuth,
		testkit.T0, testkit.T0.Add(60*24*time.Hour), testkit.T0.Add(90*24*time.Hour),
		[]string{accounts.ScopeThreadsBasic, accounts.ScopeThreadsContentPublish},
	)

	// Token must be registered into SecretRegistry on Put (STORY-03-02).
	if !slices.Contains(te.secReg.Values(), markers.MetaToken) {
		t.Fatalf("SecretRegistry missing token after Put")
	}

	// Verify raw tokens row does not contain marker and has kek_id set.
	var rawCT []byte
	var kekID string
	if err := te.db.SQL().QueryRowContext(ctx,
		`SELECT ct, kek_id FROM tokens WHERE account_id = ? AND kind = ?`,
		acct.ID, accounts.TokenKindLongLived,
	).Scan(&rawCT, &kekID); err != nil {
		t.Fatalf("query raw tokens row: %v", err)
	}
	testkit.ScanForMarkers(t, "tokens.ct", rawCT)
	wantKEKID := secrets.KEKID(testKey(0x42))
	if kekID != wantKEKID {
		t.Errorf("tokens.kek_id = %q, want %q", kekID, wantKEKID)
	}

	// Scan persisted storage bytes for marker secrets.
	dbBytes := testkit.RawStorageBytes(t, te.db)
	testkit.ScanForMarkers(t, "db-storage", dbBytes)

	// Open with a fresh SecretRegistry to prove Get also registers the opened token.
	freshReg := obs.NewSecretRegistry()
	ts2 := accounts.NewTokenStore(te.db.DB, te.env, clk, freshReg)
	got, err := ts2.Get(ctx, "pr_1", acct.ID, accounts.TokenKindLongLived)
	if err != nil {
		t.Fatalf("TokenStore.Get: %v", err)
	}
	if got.Value != markers.MetaToken {
		t.Errorf("Get.Value = %q, want %q", got.Value, markers.MetaToken)
	}
	if !slices.Contains(freshReg.Values(), markers.MetaToken) {
		t.Errorf("fresh SecretRegistry missing token after Get")
	}
}

// T-03-01-9
// FR-010 AC1
func TestTokenStore_SwappedRowsFailOpen(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	te := newTestEnv(t, clk)
	markers := testkit.MarkerSecrets()

	a1 := seedAccountAndToken(
		t, te, "pr_1", "u_1", "alice", markers.MetaToken, accounts.TokenSourceOAuth,
		testkit.T0, testkit.T0.Add(60*24*time.Hour), testkit.T0.Add(90*24*time.Hour),
		[]string{accounts.ScopeThreadsBasic},
	)
	a2 := seedAccountAndToken(
		t, te, "pr_1", "u_2", "bob", markers.MetaTokenB, accounts.TokenSourceOAuth,
		testkit.T0, testkit.T0.Add(60*24*time.Hour), testkit.T0.Add(90*24*time.Hour),
		[]string{accounts.ScopeThreadsBasic},
	)

	var ct1, ct2 []byte
	if err := te.db.SQL().QueryRowContext(ctx,
		`SELECT ct FROM tokens WHERE account_id = ? AND kind = ?`, a1.ID, accounts.TokenKindLongLived,
	).Scan(&ct1); err != nil {
		t.Fatalf("read ct1: %v", err)
	}
	if err := te.db.SQL().QueryRowContext(ctx,
		`SELECT ct FROM tokens WHERE account_id = ? AND kind = ?`, a2.ID, accounts.TokenKindLongLived,
	).Scan(&ct2); err != nil {
		t.Fatalf("read ct2: %v", err)
	}

	// Swap ciphertexts between accounts via raw SQL.
	if _, err := te.db.SQL().ExecContext(ctx,
		`UPDATE tokens SET ct = ? WHERE account_id = ? AND kind = ?`, ct2, a1.ID, accounts.TokenKindLongLived,
	); err != nil {
		t.Fatalf("swap ct1: %v", err)
	}
	if _, err := te.db.SQL().ExecContext(ctx,
		`UPDATE tokens SET ct = ? WHERE account_id = ? AND kind = ?`, ct1, a2.ID, accounts.TokenKindLongLived,
	); err != nil {
		t.Fatalf("swap ct2: %v", err)
	}

	if _, err := te.tokens.Get(ctx, "pr_1", a1.ID, accounts.TokenKindLongLived); !errors.Is(err, secrets.ErrDecrypt) {
		t.Errorf("Get(a1 after swap) err = %v, want secrets.ErrDecrypt", err)
	}
	if _, err := te.tokens.Get(ctx, "pr_1", a2.ID, accounts.TokenKindLongLived); !errors.Is(err, secrets.ErrDecrypt) {
		t.Errorf("Get(a2 after swap) err = %v, want secrets.ErrDecrypt", err)
	}
}

// T-03-01-10
// FR-010 AC3
func TestTokenStore_WrongOrMissingKEK(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	te := newTestEnv(t, clk)
	markers := testkit.MarkerSecrets()

	acct := seedAccountAndToken(
		t, te, "pr_1", "u_1", "alice", markers.MetaToken, accounts.TokenSourceOAuth,
		testkit.T0, testkit.T0.Add(60*24*time.Hour), testkit.T0.Add(90*24*time.Hour),
		[]string{accounts.ScopeThreadsBasic},
	)

	// Open with a different KEK B -> secrets.ErrDecrypt (never garbage bytes).
	wrongEnv := secrets.NewEnvelope(secrets.StaticKEK("", testKey(0x99)))
	tsWrong := accounts.NewTokenStore(te.db.DB, wrongEnv, clk, obs.NewSecretRegistry())
	got, err := tsWrong.Get(ctx, "pr_1", acct.ID, accounts.TokenKindLongLived)
	if !errors.Is(err, secrets.ErrDecrypt) {
		t.Fatalf("Get(wrong KEK) err = %v, want secrets.ErrDecrypt", err)
	}
	if got.Value != "" {
		t.Errorf("Get(wrong KEK) returned non-empty value")
	}

	// Open with an empty KEK chain -> errs.CodeKEKUnavailable.
	missingEnv := secrets.NewEnvelope(secrets.KEKChain())
	tsMissing := accounts.NewTokenStore(te.db.DB, missingEnv, clk, obs.NewSecretRegistry())
	_, err = tsMissing.Get(ctx, "pr_1", acct.ID, accounts.TokenKindLongLived)
	e, ok := errs.As(err)
	if !ok || e.Code != errs.CodeKEKUnavailable {
		t.Fatalf("Get(missing KEK) err = %v, want errs.CodeKEKUnavailable", err)
	}
}

// T-03-01-13
// FR-014 AC1
func TestTokenStore_SourceColumn(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	te := newTestEnv(t, clk)
	markers := testkit.MarkerSecrets()

	aOAuth := seedAccountAndToken(
		t, te, "pr_1", "u_1", "alice", markers.MetaToken, accounts.TokenSourceOAuth,
		testkit.T0, testkit.T0.Add(60*24*time.Hour), testkit.T0.Add(90*24*time.Hour),
		[]string{accounts.ScopeThreadsBasic},
	)
	aImported := seedAccountAndToken(
		t, te, "pr_1", "u_2", "bob", markers.MetaTokenB, accounts.TokenSourceImported,
		testkit.T0, testkit.T0.Add(60*24*time.Hour), testkit.T0.Add(90*24*time.Hour),
		[]string{accounts.ScopeThreadsBasic},
	)

	tokOAuth, err := te.tokens.Get(ctx, "pr_1", aOAuth.ID, accounts.TokenKindLongLived)
	if err != nil {
		t.Fatalf("Get(oauth): %v", err)
	}
	if tokOAuth.Source != accounts.TokenSourceOAuth {
		t.Errorf("oauth source = %q, want %q", tokOAuth.Source, accounts.TokenSourceOAuth)
	}

	tokImp, err := te.tokens.Get(ctx, "pr_1", aImported.ID, accounts.TokenKindLongLived)
	if err != nil {
		t.Fatalf("Get(imported): %v", err)
	}
	if tokImp.Source != accounts.TokenSourceImported {
		t.Errorf("imported source = %q, want %q", tokImp.Source, accounts.TokenSourceImported)
	}

	// Raw SQL insert with invalid source='manual' must fail on CHECK trigger.
	_, err = te.db.SQL().ExecContext(ctx,
		`INSERT INTO tokens (account_id, kind, ct, kek_id, source) VALUES ('acc_bad', 'long_lived', X'01', 'k1', 'manual')`)
	if err == nil {
		t.Fatal("raw INSERT with source='manual' succeeded, want CHECK constraint error")
	}
}

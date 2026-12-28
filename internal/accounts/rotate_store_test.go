package accounts_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

type rotateFixture struct {
	db      *testkit.DB
	clk     *testkit.Clock
	kekA    secrets.KEKProvider
	kekB    secrets.KEKProvider
	idA     string
	idB     string
	acct1   accounts.Account
	acct2   accounts.Account
	markers testkit.Markers
}

func seedRotateFixture(t *testing.T) *rotateFixture {
	t.Helper()
	ctx := context.Background()
	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	keyA := testKey(0x11)
	keyB := testKey(0x22)
	kekA := secrets.StaticKEK("", keyA)
	kekB := secrets.StaticKEK("", keyB)
	envA := secrets.NewEnvelope(kekA)
	markers := testkit.MarkerSecrets()

	// Seed 2 tokens under KEK A.
	tsA := accounts.NewTokenStore(db.DB, envA, clk, obs.NewSecretRegistry())
	reg := accounts.NewRegistry(db.DB, tsA, clk, testkit.SeqIDGen())

	a1, err := reg.UpsertAccount(ctx, accounts.UpsertAccountParams{
		PrincipalID: "pr_1", Platform: accounts.PlatformThreads, MetaUserID: "u_1", Handle: "alice",
	})
	if err != nil {
		t.Fatalf("upsert alice: %v", err)
	}
	a2, err := reg.UpsertAccount(ctx, accounts.UpsertAccountParams{
		PrincipalID: "pr_1", Platform: accounts.PlatformThreads, MetaUserID: "u_2", Handle: "bob",
	})
	if err != nil {
		t.Fatalf("upsert bob: %v", err)
	}
	if err := tsA.Put(ctx, accounts.Token{
		AccountID: a1.ID, Kind: accounts.TokenKindLongLived, Value: markers.MetaToken,
		ExpiresAt: testkit.T0.Add(60 * 24 * time.Hour), RefreshedAt: testkit.T0, Source: accounts.TokenSourceOAuth,
	}); err != nil {
		t.Fatalf("put tok1: %v", err)
	}
	if err := tsA.Put(ctx, accounts.Token{
		AccountID: a2.ID, Kind: accounts.TokenKindLongLived, Value: markers.MetaTokenB,
		ExpiresAt: testkit.T0.Add(60 * 24 * time.Hour), RefreshedAt: testkit.T0, Source: accounts.TokenSourceImported,
	}); err != nil {
		t.Fatalf("put tok2: %v", err)
	}

	// Seed 1 meta_apps row sealed under KEK A.
	appSecretCT, err := envA.Seal(ctx, []byte(markers.AppSecret), []byte("meta_app:app_1"))
	if err != nil {
		t.Fatalf("seal app secret: %v", err)
	}
	if _, err := db.SQL().ExecContext(ctx, `
		INSERT INTO meta_apps (id, platform, client_id, client_secret_ct, redirect_uri)
		VALUES ('app_1', 'threads', 'cid_1', ?, 'https://cb.example/oauth/meta/callback')
	`, appSecretCT); err != nil {
		t.Fatalf("insert meta_apps: %v", err)
	}

	// Seed 3 vault_items rows under KEK A.
	vaultA := secrets.NewVault(db.DB, envA, clk)
	for name, val := range map[string]string{
		"meta_app_secret:app_1": markers.AppSecret,
		"request_state_hmac":    markers.HMACKey,
		"approval_code_pepper":  markers.Pepper,
	} {
		if err := vaultA.Put(ctx, name, []byte(val)); err != nil {
			t.Fatalf("vault put %s: %v", name, err)
		}
	}

	return &rotateFixture{
		db:      db,
		clk:     clk,
		kekA:    kekA,
		kekB:    kekB,
		idA:     secrets.KEKID(keyA),
		idB:     secrets.KEKID(keyB),
		acct1:   a1,
		acct2:   a2,
		markers: markers,
	}
}

func assertAllOpenWith(t *testing.T, fx *rotateFixture, kek secrets.KEKProvider, wantKEKID string) {
	t.Helper()
	ctx := context.Background()
	env := secrets.NewEnvelope(kek)
	ts := accounts.NewTokenStore(fx.db.DB, env, fx.clk, obs.NewSecretRegistry())
	vault := secrets.NewVault(fx.db.DB, env, fx.clk)

	tok1, err := ts.Get(ctx, "pr_1", fx.acct1.ID, accounts.TokenKindLongLived)
	if err != nil || tok1.Value != fx.markers.MetaToken || tok1.KEKID != wantKEKID {
		t.Errorf("tok1 = (val=%q kek=%q err=%v), want val=%q kek=%q", tok1.Value, tok1.KEKID, err, fx.markers.MetaToken, wantKEKID)
	}
	tok2, err := ts.Get(ctx, "pr_1", fx.acct2.ID, accounts.TokenKindLongLived)
	if err != nil || tok2.Value != fx.markers.MetaTokenB || tok2.KEKID != wantKEKID {
		t.Errorf("tok2 = (val=%q kek=%q err=%v), want val=%q kek=%q", tok2.Value, tok2.KEKID, err, fx.markers.MetaTokenB, wantKEKID)
	}

	var appCT []byte
	if err := fx.db.SQL().QueryRowContext(ctx, `SELECT client_secret_ct FROM meta_apps WHERE id = 'app_1'`).Scan(&appCT); err != nil {
		t.Fatalf("query meta_apps: %v", err)
	}
	gotAppKEK, err := secrets.ExtractKEKID(appCT)
	if err != nil || gotAppKEK != wantKEKID {
		t.Errorf("meta_apps embedded kek_id = %q (err=%v), want %q", gotAppKEK, err, wantKEKID)
	}
	gotAppPlain, err := env.Open(ctx, appCT, []byte("meta_app:app_1"))
	if err != nil || !bytes.Equal(gotAppPlain, []byte(fx.markers.AppSecret)) {
		t.Errorf("meta_apps open = (%q, %v), want %q", gotAppPlain, err, fx.markers.AppSecret)
	}

	for name, wantVal := range map[string]string{
		"meta_app_secret:app_1": fx.markers.AppSecret,
		"request_state_hmac":    fx.markers.HMACKey,
		"approval_code_pepper":  fx.markers.Pepper,
	} {
		gotVal, err := vault.Get(ctx, name)
		if err != nil || string(gotVal) != wantVal {
			t.Errorf("vault.Get(%s) = (%q, %v), want %q", name, gotVal, err, wantVal)
		}
		var vKEK string
		if err := fx.db.SQL().QueryRowContext(ctx, `SELECT kek_id FROM vault_items WHERE name = ?`, name).Scan(&vKEK); err != nil {
			t.Fatalf("query vault_items(%s): %v", name, err)
		}
		if vKEK != wantKEKID {
			t.Errorf("vault_items(%s).kek_id = %q, want %q", name, vKEK, wantKEKID)
		}
	}
}

// T-03-03-1
// FR-012 AC1
func TestRotate_RewrapsAllSealedRows(t *testing.T) {
	ctx := context.Background()
	fx := seedRotateFixture(t)

	report, err := accounts.Rotate(ctx, fx.db.DB, fx.kekA, fx.kekB)
	if err != nil {
		t.Fatalf("Rotate(A, B) = %v", err)
	}
	if report.Rows != 6 {
		t.Errorf("report.Rows = %d, want 6", report.Rows)
	}
	if report.ByTable["tokens"] != 2 || report.ByTable["meta_apps"] != 1 || report.ByTable["vault_items"] != 3 {
		t.Errorf("report.ByTable = %+v, want tokens=2 meta_apps=1 vault_items=3", report.ByTable)
	}
	if report.OldKEKID != fx.idA || report.NewKEKID != fx.idB {
		t.Errorf("report KEK IDs = (%q -> %q), want (%q -> %q)", report.OldKEKID, report.NewKEKID, fx.idA, fx.idB)
	}

	assertAllOpenWith(t, fx, fx.kekB, fx.idB)
}

// T-03-03-2
// FR-012 AC1
func TestRotate_OldKEKNoLongerOpens(t *testing.T) {
	ctx := context.Background()
	fx := seedRotateFixture(t)

	if _, err := accounts.Rotate(ctx, fx.db.DB, fx.kekA, fx.kekB); err != nil {
		t.Fatalf("Rotate(A, B) = %v", err)
	}

	envA := secrets.NewEnvelope(fx.kekA)
	tsA := accounts.NewTokenStore(fx.db.DB, envA, fx.clk, obs.NewSecretRegistry())
	if _, err := tsA.Get(ctx, "pr_1", fx.acct1.ID, accounts.TokenKindLongLived); !errors.Is(err, secrets.ErrDecrypt) {
		t.Errorf("TokenStore.Get(old KEK) = %v, want secrets.ErrDecrypt", err)
	}

	vaultA := secrets.NewVault(fx.db.DB, envA, fx.clk)
	if _, err := vaultA.Get(ctx, "request_state_hmac"); !errors.Is(err, secrets.ErrDecrypt) {
		t.Errorf("Vault.Get(old KEK) = %v, want secrets.ErrDecrypt", err)
	}

	var appCT []byte
	if err := fx.db.SQL().QueryRowContext(ctx, `SELECT client_secret_ct FROM meta_apps WHERE id = 'app_1'`).Scan(&appCT); err != nil {
		t.Fatalf("query meta_apps: %v", err)
	}
	if _, err := envA.Open(ctx, appCT, []byte("meta_app:app_1")); !errors.Is(err, secrets.ErrDecrypt) {
		t.Errorf("meta_apps Open(old KEK) = %v, want secrets.ErrDecrypt", err)
	}
}

// T-03-03-3
// FR-012 AC2
func TestRotate_FailedCommit_NothingChanged(t *testing.T) {
	ctx := context.Background()
	fx := seedRotateFixture(t)

	fx.db.FailNextCommit()
	if _, err := accounts.Rotate(ctx, fx.db.DB, fx.kekA, fx.kekB); err == nil {
		t.Fatal("Rotate with FailNextCommit = nil, want error")
	}

	// Every row must still open with KEK A and retain kek_id = id(A).
	assertAllOpenWith(t, fx, fx.kekA, fx.idA)
}

// T-03-03-4
// FR-012 AC2
func TestRotate_CorruptRow_AbortsWithoutPartialRewrap(t *testing.T) {
	ctx := context.Background()
	fx := seedRotateFixture(t)

	// Corrupt the second token's ciphertext so the first token gets processed before hitting corruption.
	var ct []byte
	if err := fx.db.SQL().QueryRowContext(ctx,
		`SELECT ct FROM tokens WHERE account_id = ? AND kind = ?`, fx.acct2.ID, accounts.TokenKindLongLived,
	).Scan(&ct); err != nil {
		t.Fatalf("read ct2: %v", err)
	}
	ct[len(ct)-1] ^= 0xff
	if _, err := fx.db.SQL().ExecContext(ctx,
		`UPDATE tokens SET ct = ? WHERE account_id = ? AND kind = ?`, ct, fx.acct2.ID, accounts.TokenKindLongLived,
	); err != nil {
		t.Fatalf("corrupt ct2: %v", err)
	}

	_, err := accounts.Rotate(ctx, fx.db.DB, fx.kekA, fx.kekB)
	if err == nil {
		t.Fatal("Rotate with corrupt row = nil, want error")
	}
	errMsg := err.Error()
	if !strings.Contains(errMsg, "tokens") || !strings.Contains(errMsg, fx.acct2.ID) {
		t.Errorf("error %q must name table 'tokens' and row key %q", errMsg, fx.acct2.ID)
	}
	testkit.ScanForMarkers(t, "rotate-error", []byte(errMsg))

	// Verify NO other row (acct1, meta_apps, vault_items) was partially rewrapped.
	envA := secrets.NewEnvelope(fx.kekA)
	tsA := accounts.NewTokenStore(fx.db.DB, envA, fx.clk, obs.NewSecretRegistry())
	tok1, getErr := tsA.Get(ctx, "pr_1", fx.acct1.ID, accounts.TokenKindLongLived)
	if getErr != nil || tok1.Value != fx.markers.MetaToken || tok1.KEKID != fx.idA {
		t.Errorf("acct1 after aborted rotate: val=%q kek=%q err=%v, want unchanged under KEK A", tok1.Value, tok1.KEKID, getErr)
	}
	vaultA := secrets.NewVault(fx.db.DB, envA, fx.clk)
	if got, vErr := vaultA.Get(ctx, "request_state_hmac"); vErr != nil || string(got) != fx.markers.HMACKey {
		t.Errorf("vault after aborted rotate: val=%q err=%v, want unchanged under KEK A", got, vErr)
	}
}

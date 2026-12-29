package doctor_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/config"
	"github.com/salacoste/threads-instagram-mcp/internal/doctor"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

func testKEK(b byte) secrets.KEKProvider {
	key := make([]byte, secrets.KEKSize)
	for i := range key {
		key[i] = b
	}
	return secrets.StaticKEK("", key)
}

func findCheck(rep doctor.Report, code string) (doctor.Check, bool) {
	for _, c := range rep.Checks {
		if c.Code == code {
			return c, true
		}
	}
	return doctor.Check{}, false
}

// T-15-04-1
// FR-101 AC1
func TestReport_ExitCode(t *testing.T) {
	cases := []struct {
		name string
		rep  doctor.Report
		want int
	}{
		{
			name: "all_ok",
			rep: doctor.Report{
				OK: true,
				Checks: []doctor.Check{
					{Name: "config", Status: doctor.StatusOK, Code: doctor.CodeConfigOK},
					{Name: "kek", Status: doctor.StatusOK, Code: doctor.CodeKEKOK},
				},
			},
			want: 0,
		},
		{
			name: "ok_and_warn",
			rep: doctor.Report{
				OK:          true,
				HasWarnings: true,
				Checks: []doctor.Check{
					{Name: "config", Status: doctor.StatusOK, Code: doctor.CodeConfigOK},
					{Name: "accounts", Status: doctor.StatusWarn, Code: doctor.CodeAccountsNone},
				},
			},
			want: 0,
		},
		{
			name: "ok_and_skip",
			rep: doctor.Report{
				OK: true,
				Checks: []doctor.Check{
					{Name: "config", Status: doctor.StatusOK, Code: doctor.CodeConfigOK},
					{Name: "remote_security", Status: doctor.StatusSkip, Code: doctor.CodeRemoteSecuritySkipped},
				},
			},
			want: 0,
		},
		{
			name: "one_fail",
			rep: doctor.Report{
				OK: false,
				Checks: []doctor.Check{
					{Name: "config", Status: doctor.StatusOK, Code: doctor.CodeConfigOK},
					{Name: "kek", Status: doctor.StatusFail, Code: doctor.CodeKEKUnavailable},
				},
			},
			want: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.rep.ExitCode(); got != tc.want {
				t.Fatalf("ExitCode() = %d, want %d", got, tc.want)
			}
		})
	}
}

// T-15-04-2
// FR-101 AC1
func TestTokenExpiry_Classify(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	cases := []struct {
		name       string
		expiresAt  time.Time
		wantStatus doctor.Status
		wantCode   string
	}{
		{"valid_50d", t0.Add(50 * 24 * time.Hour), doctor.StatusOK, doctor.CodeTokensGrantOK},
		{"boundary_7d_exact", t0.Add(7 * 24 * time.Hour), doctor.StatusOK, doctor.CodeTokensGrantOK},
		{"expiring_5d", t0.Add(5 * 24 * time.Hour), doctor.StatusWarn, doctor.CodeTokenExpiring},
		{"expired_1h_ago", t0.Add(-time.Hour), doctor.StatusFail, doctor.CodeTokenExpired},
		{"expired_exact_now", t0, doctor.StatusFail, doctor.CodeTokenExpired},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := doctor.ClassifyTokenExpiry(t0, "alice", tc.expiresAt)
			if got.Status != tc.wantStatus || got.Code != tc.wantCode {
				t.Fatalf("got (%s, %s), want (%s, %s)", got.Status, got.Code, tc.wantStatus, tc.wantCode)
			}
		})
	}
}

// T-15-04-3
// FR-101 AC1
func TestGrant_Classify(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	cases := []struct {
		name       string
		expiresAt  time.Time
		wantStatus doctor.Status
		wantCode   string
	}{
		{"valid_80d", t0.Add(80 * 24 * time.Hour), doctor.StatusOK, doctor.CodeTokensGrantOK},
		{"boundary_14d_exact", t0.Add(14 * 24 * time.Hour), doctor.StatusOK, doctor.CodeTokensGrantOK},
		{"expiring_10d", t0.Add(10 * 24 * time.Hour), doctor.StatusWarn, doctor.CodeGrantExpiring},
		{"expired_1d_ago", t0.Add(-24 * time.Hour), doctor.StatusFail, doctor.CodeGrantExpired},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := doctor.ClassifyGrant(t0, "alice", tc.expiresAt)
			if got.Status != tc.wantStatus || got.Code != tc.wantCode {
				t.Fatalf("got (%s, %s), want (%s, %s)", got.Status, got.Code, tc.wantStatus, tc.wantCode)
			}
		})
	}
}

// T-15-04-4
// FR-101 AC1
func TestQuota_Classify(t *testing.T) {
	resetsAt := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)

	cases := []struct {
		name       string
		used       int
		limit      int
		wantStatus doctor.Status
		wantCode   string
		wantReset  bool
	}{
		{"healthy_10_of_250", 10, 250, doctor.StatusOK, doctor.CodeQuotaOK, false},
		{"below_90_pct_224_of_250", 224, 250, doctor.StatusOK, doctor.CodeQuotaOK, false},
		{"exact_90_pct_225_of_250", 225, 250, doctor.StatusWarn, doctor.CodeQuotaNearLimit, true},
		{"near_limit_230_of_250", 230, 250, doctor.StatusWarn, doctor.CodeQuotaNearLimit, true},
		{"exhausted_250_of_250", 250, 250, doctor.StatusFail, doctor.CodeQuotaExhausted, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := doctor.ClassifyQuota("alice", "posts", tc.used, tc.limit, resetsAt)
			if got.Status != tc.wantStatus || got.Code != tc.wantCode {
				t.Fatalf("got (%s, %s), want (%s, %s)", got.Status, got.Code, tc.wantStatus, tc.wantCode)
			}
			if tc.wantReset && !strings.Contains(got.Hint, "2026-12-01T03:00:00Z") {
				t.Fatalf("expected resets_at in hint, got %q", got.Hint)
			}
		})
	}
}

type fakeDoer struct {
	fn func(req *http.Request) (*http.Response, error)
}

func (f fakeDoer) Do(req *http.Request) (*http.Response, error) {
	return f.fn(req)
}

// T-15-04-5
// FR-101 AC1
func TestPublicURL_Check(t *testing.T) {
	okDoer := fakeDoer{fn: func(_ *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader("ok")),
		}, nil
	}}
	failDoer := fakeDoer{fn: func(_ *http.Request) (*http.Response, error) {
		return nil, errors.New("connection refused")
	}}

	cases := []struct {
		name       string
		mode       string
		publicURL  string
		doer       doctor.HTTPDoer
		wantStatus doctor.Status
		wantCode   string
	}{
		{"local_skip", "local", "", okDoer, doctor.StatusSkip, doctor.CodeRemoteSecuritySkipped},
		{"remote_missing", "remote", "", okDoer, doctor.StatusFail, doctor.CodePublicURLMissing},
		{"remote_http_non_loopback", "remote", "http://example.test", okDoer, doctor.StatusFail, doctor.CodePublicURLNotHTTPS},
		{"remote_http_loopback_ok", "remote", "http://127.0.0.1:8080", okDoer, doctor.StatusOK, doctor.CodeRemoteSecurityOK},
		{"remote_https_unreachable", "remote", "https://mcp.example.test", failDoer, doctor.StatusFail, doctor.CodePublicURLUnreachable},
		{"remote_https_ok", "remote", "https://mcp.example.test", okDoer, doctor.StatusOK, doctor.CodeRemoteSecurityOK},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := doctor.CheckPublicURL(context.Background(), tc.mode, tc.publicURL, false, tc.doer)
			if got.Status != tc.wantStatus || got.Code != tc.wantCode {
				t.Fatalf("got (%s, %s), want (%s, %s)", got.Status, got.Code, tc.wantStatus, tc.wantCode)
			}
		})
	}
}

// T-15-04-7
// FR-101 AC1
func TestRunner_HealthyState(t *testing.T) {
	ctx := context.Background()
	// After 2027-03-22 so rule_2027_public_18plus warning does not fire in the strictly-ok test.
	now := time.Date(2027, 4, 1, 0, 0, 0, 0, time.UTC)
	clk := testkit.FixedClock(now)
	tdb := testkit.NewDB(t, store.WithClock(clk))
	kek := testKEK(0x11)
	env := secrets.NewEnvelope(kek)
	reg := obs.NewSecretRegistry()
	tokStore := accounts.NewTokenStore(tdb.DB, env, clk, reg)
	acctReg := accounts.NewRegistry(tdb.DB, tokStore, clk, nil)

	acct, err := acctReg.UpsertAccount(ctx, accounts.UpsertAccountParams{
		PrincipalID:    "local",
		Platform:       accounts.PlatformThreads,
		MetaUserID:     "u-100",
		Handle:         "alice",
		Status:         accounts.StatusActive,
		GrantExpiresAt: now.Add(80 * 24 * time.Hour),
	})
	if err != nil {
		t.Fatalf("UpsertAccount: %v", err)
	}
	if err := tokStore.Put(ctx, accounts.Token{
		AccountID: acct.ID,
		Kind:      accounts.TokenKindLongLived,
		Value:     "valid-token-value",
		ExpiresAt: now.Add(50 * 24 * time.Hour),
		Scopes:    []string{accounts.ScopeThreadsBasic, accounts.ScopeThreadsContentPublish},
		Source:    accounts.TokenSourceOAuth,
	}); err != nil {
		t.Fatalf("Put token: %v", err)
	}

	auditLog := audit.NewLog(tdb.DB, audit.WithClock(clk), audit.WithRegistry(reg))
	if _, err := auditLog.Append(ctx, audit.Entry{
		PrincipalID: "local",
		Actor:       "test",
		Action:      audit.ActAccountConnect,
		Target:      acct.ID,
	}); err != nil {
		t.Fatalf("audit append: %v", err)
	}

	r := doctor.New(doctor.Deps{
		Clock:   clk,
		Config:  config.Config{Mode: "local", LogLevel: "info", Toolsets: []string{"threads.write"}},
		KEK:     kek,
		DB:      tdb.DB,
		Secrets: reg,
	})

	rep := r.Run(ctx, "all")
	if !rep.OK || rep.HasWarnings || rep.ExitCode() != 0 {
		t.Fatalf("expected healthy report with exit 0, got OK=%v HasWarnings=%v exit=%d checks=%+v",
			rep.OK, rep.HasWarnings, rep.ExitCode(), rep.Checks)
	}
	for _, wantCode := range []string{
		doctor.CodeConfigOK,
		doctor.CodeKEKOK,
		doctor.CodeStoreOK,
		doctor.CodeAccountsOK,
		doctor.CodeTokensGrantOK,
		doctor.CodeMediaOK,
		doctor.CodeQuotaOK,
		doctor.CodeAuditChainOK,
		doctor.CodeRemoteSecuritySkipped,
	} {
		if _, ok := findCheck(rep, wantCode); !ok {
			t.Errorf("missing expected check code %q in %+v", wantCode, rep.Checks)
		}
	}
}

// T-15-04-8
// FR-101 AC1
func TestRunner_ConfigInvalid(t *testing.T) {
	clk := testkit.FixedClock(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	r := doctor.New(doctor.Deps{
		Clock:      clk,
		ConfigErr:  errors.New("unknown_key: unknown configuration key"),
		ConfigFile: "/etc/mcp.yaml",
	})

	rep := r.Run(context.Background(), "all")
	if rep.OK || rep.ExitCode() != 1 {
		t.Fatalf("expected failed report exit 1, got OK=%v exit=%d", rep.OK, rep.ExitCode())
	}
	c, ok := findCheck(rep, doctor.CodeConfigInvalid)
	if !ok || c.Status != doctor.StatusFail {
		t.Fatalf("expected config_invalid fail check, got %+v", rep.Checks)
	}
	for _, ch := range rep.Checks[1:] {
		if ch.Status != doctor.StatusSkip {
			t.Errorf("expected subsequent check %s to be skip, got %s", ch.Name, ch.Status)
		}
	}
}

// T-15-04-9
// FR-101 AC1
func TestRunner_KEKMissingMismatchPermissions(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(time.Date(2027, 4, 1, 0, 0, 0, 0, time.UTC))
	tdb := testkit.NewDB(t, store.WithClock(clk))

	// 1. Missing KEK
	rMissing := doctor.New(doctor.Deps{
		Clock:  clk,
		Config: config.Config{Mode: "local", LogLevel: "info"},
		KEK:    nil,
		DB:     tdb.DB,
	})
	rep := rMissing.Run(ctx, "all")
	if rep.ExitCode() != 1 {
		t.Fatalf("missing KEK exit = %d, want 1", rep.ExitCode())
	}
	if _, ok := findCheck(rep, doctor.CodeKEKUnavailable); !ok {
		t.Fatalf("expected %s, got %+v", doctor.CodeKEKUnavailable, rep.Checks)
	}

	// 2. KEK file with insecure permissions 0644
	kekFile := filepath.Join(t.TempDir(), "kek.key")
	if err := os.WriteFile(kekFile, make([]byte, secrets.KEKSize), 0o600); err != nil {
		t.Fatalf("write kek file: %v", err)
	}
	if err := os.Chmod(kekFile, 0o644); err != nil {
		t.Fatalf("chmod kek file: %v", err)
	}
	rPerm := doctor.New(doctor.Deps{
		Clock:       clk,
		Config:      config.Config{Mode: "local", LogLevel: "info"},
		KEK:         secrets.FileKEK(kekFile),
		KEKFilePath: kekFile,
		DB:          tdb.DB,
	})
	repPerm := rPerm.Run(ctx, "kek")
	if repPerm.ExitCode() != 1 {
		t.Fatalf("bad KEK perms exit = %d, want 1", repPerm.ExitCode())
	}
	if _, ok := findCheck(repPerm, doctor.CodeKEKPermissions); !ok {
		t.Fatalf("expected %s, got %+v", doctor.CodeKEKPermissions, repPerm.Checks)
	}

	// 3. KEK mismatch with vault record
	kekA := testKEK(0xAA)
	kekB := testKEK(0xBB)
	vault := secrets.NewVault(tdb.DB, secrets.NewEnvelope(kekA), clk)
	if err := vault.Put(ctx, "test_secret", []byte("value")); err != nil {
		t.Fatalf("vault put: %v", err)
	}
	rMismatch := doctor.New(doctor.Deps{
		Clock:  clk,
		Config: config.Config{Mode: "local", LogLevel: "info"},
		KEK:    kekB,
		DB:     tdb.DB,
	})
	repMis := rMismatch.Run(ctx, "kek")
	if repMis.ExitCode() != 1 {
		t.Fatalf("mismatched KEK exit = %d, want 1", repMis.ExitCode())
	}
	if _, ok := findCheck(repMis, doctor.CodeKEKMismatch); !ok {
		t.Fatalf("expected %s, got %+v", doctor.CodeKEKMismatch, repMis.Checks)
	}
}

// T-15-04-10
// FR-101 AC1
func TestRunner_RemoteSecurity(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(time.Date(2027, 4, 1, 0, 0, 0, 0, time.UTC))
	kek := testKEK(0x22)

	// HTTP non-loopback fails
	rHTTP := doctor.New(doctor.Deps{
		Clock:  clk,
		Config: config.Config{Mode: "remote", LogLevel: "info", PublicURL: "http://example.com"},
		KEK:    kek,
	})
	rep := rHTTP.Run(ctx, "remote_security")
	if rep.ExitCode() != 1 {
		t.Fatalf("remote http exit = %d, want 1", rep.ExitCode())
	}
	if _, ok := findCheck(rep, doctor.CodePublicURLNotHTTPS); !ok {
		t.Fatalf("expected %s, got %+v", doctor.CodePublicURLNotHTTPS, rep.Checks)
	}

	// HTTPS without KEK fails with remote_kek_missing
	rNoKEK := doctor.New(doctor.Deps{
		Clock:  clk,
		Config: config.Config{Mode: "remote", LogLevel: "info", PublicURL: "https://mcp.example.com"},
		KEK:    nil,
	})
	repNoKEK := rNoKEK.Run(ctx, "remote_security")
	if repNoKEK.ExitCode() != 1 {
		t.Fatalf("remote no KEK exit = %d, want 1", repNoKEK.ExitCode())
	}
	if _, ok := findCheck(repNoKEK, doctor.CodeRemoteKEKMissing); !ok {
		t.Fatalf("expected %s, got %+v", doctor.CodeRemoteKEKMissing, repNoKEK.Checks)
	}

	// HTTPS + KEK succeeds
	rOK := doctor.New(doctor.Deps{
		Clock:  clk,
		Config: config.Config{Mode: "remote", LogLevel: "info", PublicURL: "https://mcp.example.com"},
		KEK:    kek,
	})
	repOK := rOK.Run(ctx, "remote_security")
	if repOK.ExitCode() != 0 {
		t.Fatalf("remote ok exit = %d, want 0 (%+v)", repOK.ExitCode(), repOK.Checks)
	}
	if _, ok := findCheck(repOK, doctor.CodeRemoteSecurityOK); !ok {
		t.Fatalf("expected %s, got %+v", doctor.CodeRemoteSecurityOK, repOK.Checks)
	}
}

// T-15-04-11
// FR-101 AC1
func TestRunner_AccountsReauthIneligibleMissingScopes(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2027, 4, 1, 0, 0, 0, 0, time.UTC)
	clk := testkit.FixedClock(now)
	tdb := testkit.NewDB(t, store.WithClock(clk))
	kek := testKEK(0x33)
	tokStore := accounts.NewTokenStore(tdb.DB, secrets.NewEnvelope(kek), clk, obs.NewSecretRegistry())
	acctReg := accounts.NewRegistry(tdb.DB, tokStore, clk, nil)

	a1, err := acctReg.UpsertAccount(ctx, accounts.UpsertAccountParams{
		PrincipalID: "local",
		MetaUserID:  "u1",
		Handle:      "alice",
		Status:      accounts.StatusReauthRequired,
	})
	if err != nil {
		t.Fatalf("upsert a1: %v", err)
	}
	_, err = acctReg.UpsertAccount(ctx, accounts.UpsertAccountParams{
		PrincipalID: "local",
		MetaUserID:  "u2",
		Handle:      "bob",
		Status:      accounts.StatusIneligible,
	})
	if err != nil {
		t.Fatalf("upsert a2: %v", err)
	}
	if err := tokStore.Put(ctx, accounts.Token{
		AccountID: a1.ID,
		Kind:      accounts.TokenKindLongLived,
		Value:     "tok-a1",
		ExpiresAt: now.Add(30 * 24 * time.Hour),
		Scopes:    []string{accounts.ScopeThreadsBasic},
		Source:    accounts.TokenSourceOAuth,
	}); err != nil {
		t.Fatalf("put token: %v", err)
	}

	r := doctor.New(doctor.Deps{
		Clock:  clk,
		Config: config.Config{Mode: "local", LogLevel: "info", Toolsets: []string{"threads.moderation"}},
		KEK:    kek,
		DB:     tdb.DB,
	})
	rep := r.Run(ctx, "accounts")
	if rep.ExitCode() != 1 {
		t.Fatalf("expected exit 1, got %d", rep.ExitCode())
	}
	for _, wantCode := range []string{
		doctor.CodeAccountReauthRequired,
		doctor.CodeAccountIneligible,
		doctor.CodeScopeMissing,
	} {
		if _, ok := findCheck(rep, wantCode); !ok {
			t.Errorf("expected code %q in %+v", wantCode, rep.Checks)
		}
	}
}

// T-15-04-12
// FR-101 AC1
func TestRunner_TokensGrantAndRule2027(t *testing.T) {
	ctx := context.Background()
	// Before 2027-03-22 -> rule_2027_public_18plus warning fires.
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	clk := testkit.FixedClock(now)
	tdb := testkit.NewDB(t, store.WithClock(clk))
	kek := testKEK(0x44)
	tokStore := accounts.NewTokenStore(tdb.DB, secrets.NewEnvelope(kek), clk, obs.NewSecretRegistry())
	acctReg := accounts.NewRegistry(tdb.DB, tokStore, clk, nil)

	acct, err := acctReg.UpsertAccount(ctx, accounts.UpsertAccountParams{
		PrincipalID:    "local",
		MetaUserID:     "u-2027",
		Handle:         "carol",
		Status:         accounts.StatusActive,
		GrantExpiresAt: now.Add(10 * 24 * time.Hour), // < 14d -> warn
	})
	if err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := tokStore.Put(ctx, accounts.Token{
		AccountID: acct.ID,
		Kind:      accounts.TokenKindLongLived,
		Value:     "tok-carol",
		ExpiresAt: now.Add(5 * 24 * time.Hour), // < 7d -> warn
		Scopes:    []string{accounts.ScopeThreadsBasic},
		Source:    accounts.TokenSourceOAuth,
	}); err != nil {
		t.Fatalf("put token: %v", err)
	}

	r := doctor.New(doctor.Deps{
		Clock:  clk,
		Config: config.Config{Mode: "local", LogLevel: "info"},
		KEK:    kek,
		DB:     tdb.DB,
	})
	rep := r.Run(ctx, "tokens_grant")
	if !rep.OK || !rep.HasWarnings || rep.ExitCode() != 0 {
		t.Fatalf("warn-only tokens_grant should exit 0 with HasWarnings=true, got OK=%v HasWarnings=%v exit=%d checks=%+v",
			rep.OK, rep.HasWarnings, rep.ExitCode(), rep.Checks)
	}
	for _, wantCode := range []string{
		doctor.CodeTokenExpiring,
		doctor.CodeGrantExpiring,
		doctor.CodeRule2027Public18,
	} {
		if _, ok := findCheck(rep, wantCode); !ok {
			t.Errorf("expected code %q in %+v", wantCode, rep.Checks)
		}
	}
}

// T-15-04-13
// FR-101 AC1
func TestRunner_QuotaAndTrippedBreaker(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2027, 4, 1, 12, 0, 0, 0, time.UTC)
	clk := testkit.FixedClock(now)
	tdb := testkit.NewDB(t, store.WithClock(clk))
	kek := testKEK(0x55)
	acctReg := accounts.NewRegistry(tdb.DB, nil, clk, nil)

	acct, err := acctReg.UpsertAccount(ctx, accounts.UpsertAccountParams{
		PrincipalID: "local",
		MetaUserID:  "u-q",
		Handle:      "dave",
		Status:      accounts.StatusActive,
	})
	if err != nil {
		t.Fatalf("upsert: %v", err)
	}

	// Reserve 3 writes with hourly breaker cap = 3 so the breaker is tripped!
	ledger := quota.NewLedger(tdb.DB, clk, nil, nil)
	for i := 0; i < 3; i++ {
		resID, err := ledger.Reserve(ctx, acct.ID, domain.BucketPosts, "")
		if err != nil {
			t.Fatalf("reserve %d: %v", i, err)
		}
		if err := ledger.Commit(ctx, resID); err != nil {
			t.Fatalf("commit %d: %v", i, err)
		}
	}

	r := doctor.New(doctor.Deps{
		Clock:         clk,
		Config:        config.Config{Mode: "local", LogLevel: "info"},
		KEK:           kek,
		DB:            tdb.DB,
		BreakerConfig: quota.BreakerConfig{MaxWritesPerHour: 3, DisableDaySoft: true},
	})
	rep := r.Run(ctx, "quota_breakers")
	if rep.ExitCode() != 1 {
		t.Fatalf("tripped breaker exit = %d, want 1", rep.ExitCode())
	}
	if _, ok := findCheck(rep, doctor.CodeBreakerOpen); !ok {
		t.Fatalf("expected %s, got %+v", doctor.CodeBreakerOpen, rep.Checks)
	}
}

// T-15-04-14
// FR-101 AC1
// FR-054 AC3
func TestRunner_MediaAndF25Recommendation(t *testing.T) {
	clk := testkit.FixedClock(time.Date(2027, 4, 1, 0, 0, 0, 0, time.UTC))
	probeFail := &media.DoctorReport{
		OK:             false,
		Host:           "s3",
		URLMode:        media.S3URLModePresigned,
		StageOK:        true,
		Probe:          media.ProbeResult{OK: false, Status: 403, Reason: "status"},
		Recommendation: media.RecommendationUsePublicS3,
	}

	r := doctor.New(doctor.Deps{
		Clock:       clk,
		Config:      config.Config{Mode: "local", LogLevel: "info"},
		MediaReport: probeFail,
	})
	rep := r.Run(context.Background(), "media")
	if rep.ExitCode() != 1 {
		t.Fatalf("media probe fail exit = %d, want 1", rep.ExitCode())
	}
	c, ok := findCheck(rep, doctor.CodeMediaProbeFailed)
	if !ok {
		t.Fatalf("expected %s, got %+v", doctor.CodeMediaProbeFailed, rep.Checks)
	}
	if !strings.Contains(c.Hint, "--media-url=public") {
		t.Fatalf("expected F25 --media-url=public recommendation in hint, got %q", c.Hint)
	}
}

// T-15-04-15
// FR-101 AC1
func TestRunner_AuditChainBroken(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(time.Date(2027, 4, 1, 0, 0, 0, 0, time.UTC))
	tdb := testkit.NewDB(t, store.WithClock(clk))
	log := audit.NewLog(tdb.DB, audit.WithClock(clk))

	for i := 0; i < 3; i++ {
		if _, err := log.Append(ctx, audit.Entry{
			PrincipalID: "local",
			Actor:       "test",
			Action:      audit.ActAccountConnect,
			Target:      "acc_1",
		}); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}

	// Tamper with seq 2
	if _, err := tdb.DB.SQL().ExecContext(ctx, `DROP TRIGGER IF EXISTS trg_audit_log_no_update`); err != nil {
		t.Fatalf("drop trigger: %v", err)
	}
	if _, err := tdb.DB.SQL().ExecContext(ctx, `UPDATE audit_log SET detail_json = '{"tampered":true}' WHERE seq = 2`); err != nil {
		t.Fatalf("tamper: %v", err)
	}

	r := doctor.New(doctor.Deps{
		Clock:  clk,
		Config: config.Config{Mode: "local", LogLevel: "info"},
		DB:     tdb.DB,
	})
	rep := r.Run(ctx, "audit_chain")
	if rep.ExitCode() != 1 {
		t.Fatalf("broken audit chain exit = %d, want 1", rep.ExitCode())
	}
	c, ok := findCheck(rep, doctor.CodeAuditChainBroken)
	if !ok {
		t.Fatalf("expected %s, got %+v", doctor.CodeAuditChainBroken, rep.Checks)
	}
	if gotSeq, _ := c.Details["first_bad_seq"].(float64); gotSeq != 2 {
		t.Fatalf("expected details.first_bad_seq=2, got %#v", c.Details["first_bad_seq"])
	}
}

// T-15-04-16
// FR-101 AC1
func TestRunner_MarkerSecretRedaction(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(time.Date(2027, 4, 1, 0, 0, 0, 0, time.UTC))
	markers := testkit.MarkerSecrets()
	reg := obs.NewSecretRegistry()
	for _, m := range markers.All() {
		reg.Register(m)
	}

	// Inject marker secrets into error messages (simulating a buggy provider or config error).
	r := doctor.New(doctor.Deps{
		Clock:      clk,
		ConfigErr:  errors.New("bad config containing " + markers.MetaToken + " and " + markers.AppSecret),
		ConfigFile: "/tmp/cfg.yaml?access_token=" + markers.MCPToken,
		Secrets:    reg,
	})

	rep := r.Run(ctx, "all")
	rawJSON, err := json.Marshal(rep)
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	testkit.ScanForMarkers(t, "doctor report JSON", rawJSON)

	textOut := strings.Join(rep.Lines(), "\n")
	testkit.ScanForMarkers(t, "doctor report text", []byte(textOut))
}

// T-15-04-17
// FR-101 AC1
func TestRunner_StoreMigrationsPending(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(time.Date(2027, 4, 1, 0, 0, 0, 0, time.UTC))
	dbPath := filepath.Join(t.TempDir(), "unmigrated.db")
	db, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	r := doctor.New(doctor.Deps{
		Clock:  clk,
		Config: config.Config{Mode: "local", LogLevel: "info"},
		DB:     db,
	})
	rep := r.Run(ctx, "store")
	if rep.ExitCode() != 1 {
		t.Fatalf("unmigrated store exit = %d, want 1", rep.ExitCode())
	}
	if _, ok := findCheck(rep, doctor.CodeStoreMigrationsPending); !ok {
		t.Fatalf("expected %s, got %+v", doctor.CodeStoreMigrationsPending, rep.Checks)
	}
}

func TestRunner_ConfigSurfacesDryRunAndDisabledActions(t *testing.T) {
	clk := testkit.FixedClock(time.Date(2027, 4, 1, 0, 0, 0, 0, time.UTC))

	t.Run("defaults", func(t *testing.T) {
		r := doctor.New(doctor.Deps{
			Clock:  clk,
			Config: config.Config{Mode: "local", LogLevel: "info"},
		})
		rep := r.Run(context.Background(), "config")
		c, ok := findCheck(rep, doctor.CodeConfigOK)
		if !ok {
			t.Fatalf("expected %s, got %+v", doctor.CodeConfigOK, rep.Checks)
		}
		if dryRun, ok := c.Details["dry_run"].(bool); !ok || dryRun {
			t.Errorf("details.dry_run = %#v, want false", c.Details["dry_run"])
		}
		if disabled, ok := c.Details["disabled_actions"].([]any); !ok || len(disabled) != 0 {
			t.Errorf("details.disabled_actions = %#v, want empty slice", c.Details["disabled_actions"])
		}
	})

	t.Run("dry_run_and_disabled_actions_active", func(t *testing.T) {
		r := doctor.New(doctor.Deps{
			Clock: clk,
			Config: config.Config{
				Mode:     "local",
				LogLevel: "info",
				DryRun:   true,
				Policy: config.PolicyConfig{
					DisabledActions: []string{"threads_delete_post", "ig_delete_media"},
				},
			},
		})
		rep := r.Run(context.Background(), "config")
		c, ok := findCheck(rep, doctor.CodeConfigOK)
		if !ok {
			t.Fatalf("expected %s, got %+v", doctor.CodeConfigOK, rep.Checks)
		}
		if !strings.Contains(c.Message, "dry_run=true") {
			t.Errorf("config message missing dry_run=true: %q", c.Message)
		}
		if !strings.Contains(c.Message, "disabled_actions=threads_delete_post,ig_delete_media") {
			t.Errorf("config message missing disabled_actions: %q", c.Message)
		}
		if dryRun, ok := c.Details["dry_run"].(bool); !ok || !dryRun {
			t.Errorf("details.dry_run = %#v, want true", c.Details["dry_run"])
		}
		rawDisabled, ok := c.Details["disabled_actions"].([]any)
		if !ok || len(rawDisabled) != 2 || rawDisabled[0] != "threads_delete_post" || rawDisabled[1] != "ig_delete_media" {
			t.Errorf("details.disabled_actions = %#v, want [threads_delete_post ig_delete_media]", c.Details["disabled_actions"])
		}
	})
}

// T-30-04-3: doctor --check=app-review readiness probe across Threads & Instagram feature families.
func TestRunner_AppReviewCheck(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2027, 4, 1, 0, 0, 0, 0, time.UTC)
	clk := testkit.FixedClock(now)

	t.Run("no_accounts_warns", func(t *testing.T) {
		tdb := testkit.NewDB(t, store.WithClock(clk))
		r := doctor.New(doctor.Deps{
			Clock:  clk,
			Config: config.Config{Mode: "local", LogLevel: "info"},
			DB:     tdb.DB,
		})
		rep := r.Run(ctx, "app-review")
		if !rep.OK || !rep.HasWarnings || rep.ExitCode() != 0 {
			t.Fatalf("expected warn-only exit 0, got OK=%v HasWarnings=%v exit=%d", rep.OK, rep.HasWarnings, rep.ExitCode())
		}
		if _, ok := findCheck(rep, doctor.CodeAppReviewScopeMissing); !ok {
			t.Fatalf("expected %s, got %+v", doctor.CodeAppReviewScopeMissing, rep.Checks)
		}
	})

	t.Run("pending_discovery_and_dm_warnings", func(t *testing.T) {
		tdb := testkit.NewDB(t, store.WithClock(clk))
		kek := testKEK(0x66)
		tokStore := accounts.NewTokenStore(tdb.DB, secrets.NewEnvelope(kek), clk, obs.NewSecretRegistry())
		acctReg := accounts.NewRegistry(tdb.DB, tokStore, clk, nil)

		thAcct, err := acctReg.UpsertAccount(ctx, accounts.UpsertAccountParams{
			PrincipalID: "local",
			Platform:    accounts.PlatformThreads,
			MetaUserID:  "th-1",
			Handle:      "threads_user",
			Status:      accounts.StatusActive,
		})
		if err != nil {
			t.Fatalf("upsert threads: %v", err)
		}
		if err := tokStore.Put(ctx, accounts.Token{
			AccountID: thAcct.ID,
			Kind:      accounts.TokenKindLongLived,
			Value:     "tok-th",
			ExpiresAt: now.Add(30 * 24 * time.Hour),
			Scopes:    []string{accounts.ScopeThreadsBasic},
			Source:    accounts.TokenSourceOAuth,
		}); err != nil {
			t.Fatalf("put threads token: %v", err)
		}

		igAcct, err := acctReg.UpsertAccount(ctx, accounts.UpsertAccountParams{
			PrincipalID: "local",
			Platform:    accounts.PlatformInstagram,
			MetaUserID:  "ig-1",
			Handle:      "ig_user",
			AuthProfile: string(domain.AuthIGLogin),
			Status:      accounts.StatusActive,
		})
		if err != nil {
			t.Fatalf("upsert ig: %v", err)
		}
		if err := tokStore.Put(ctx, accounts.Token{
			AccountID: igAcct.ID,
			Kind:      accounts.TokenKindLongLived,
			Value:     "tok-ig",
			ExpiresAt: now.Add(30 * 24 * time.Hour),
			Scopes:    []string{"instagram_business_basic", "instagram_business_content_publish"},
			Source:    accounts.TokenSourceOAuth,
		}); err != nil {
			t.Fatalf("put ig token: %v", err)
		}

		r := doctor.New(doctor.Deps{
			Clock:  clk,
			Config: config.Config{Mode: "local", LogLevel: "info"},
			DB:     tdb.DB,
		})
		rep := r.Run(ctx, "app-review")
		if !rep.OK || !rep.HasWarnings || rep.ExitCode() != 0 {
			t.Fatalf("expected warn-only exit 0, got OK=%v HasWarnings=%v exit=%d checks=%+v",
				rep.OK, rep.HasWarnings, rep.ExitCode(), rep.Checks)
		}
		for _, wantCode := range []string{
			doctor.CodeAppReviewScopeMissing,
			doctor.CodeAppReviewDiscoveryPending,
			doctor.CodeAppReviewDMPending,
		} {
			if _, ok := findCheck(rep, wantCode); !ok {
				t.Errorf("expected code %q in %+v", wantCode, rep.Checks)
			}
		}
	})

	t.Run("all_ready_with_debug_token_prober_and_check_filter", func(t *testing.T) {
		tdb := testkit.NewDB(t, store.WithClock(clk))
		kek := testKEK(0x77)
		tokStore := accounts.NewTokenStore(tdb.DB, secrets.NewEnvelope(kek), clk, obs.NewSecretRegistry())
		acctReg := accounts.NewRegistry(tdb.DB, tokStore, clk, nil)

		if _, err := acctReg.UpsertAccount(ctx, accounts.UpsertAccountParams{
			PrincipalID: "local",
			Platform:    accounts.PlatformThreads,
			MetaUserID:  "th-ok",
			Handle:      "threads_ready",
			Status:      accounts.StatusActive,
		}); err != nil {
			t.Fatalf("upsert threads: %v", err)
		}
		if _, err := acctReg.UpsertAccount(ctx, accounts.UpsertAccountParams{
			PrincipalID: "local",
			Platform:    accounts.PlatformInstagram,
			MetaUserID:  "ig-ok",
			Handle:      "ig_ready",
			AuthProfile: string(domain.AuthFBLoginPage),
			Status:      accounts.StatusActive,
		}); err != nil {
			t.Fatalf("upsert ig: %v", err)
		}

		prober := doctor.AppReviewScopeProbeFunc(func(_ context.Context, acct accounts.Account) ([]string, error) {
			if acct.Platform == accounts.PlatformInstagram {
				return []string{
					"instagram_basic",
					"instagram_content_publish",
					"pages_show_list",
					"instagram_manage_messages",
					"human_agent",
				}, nil
			}
			return []string{
				accounts.ScopeThreadsBasic,
				accounts.ScopeThreadsContentPublish,
				"threads_profile_discovery",
			}, nil
		})

		r := doctor.New(
			doctor.Deps{
				Clock: clk,
				Config: config.Config{
					Mode:     "local",
					LogLevel: "info",
					IGDM:     config.IGDM{Enabled: true, HumanAgentEnabled: true},
				},
				DB: tdb.DB,
			},
			doctor.WithCheckFilter("app-review"),
			doctor.WithAppReviewProber(prober),
		)

		// Passing empty filter honors WithCheckFilter("app-review").
		rep := r.Run(ctx, "")
		if !rep.OK || rep.HasWarnings || rep.ExitCode() != 0 {
			t.Fatalf("expected healthy app-review report, got OK=%v HasWarnings=%v checks=%+v",
				rep.OK, rep.HasWarnings, rep.Checks)
		}
		if len(rep.Checks) != 1 || rep.Checks[0].Code != doctor.CodeAppReviewOK {
			t.Fatalf("expected single %s check, got %+v", doctor.CodeAppReviewOK, rep.Checks)
		}
	})
}

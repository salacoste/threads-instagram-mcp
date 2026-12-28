package accounts_test

import (
	"context"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-16-03-3
// FR-110 AC1
func TestIGRegistry_AuthProfilePersisted(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	idg := testkit.SeqIDGen()
	reg := accounts.NewRegistry(db.DB, nil, clk, idg)

	// 1. Insert each valid auth_profile and verify persistence.
	valid := []struct {
		platform string
		profile  domain.AuthProfile
		userID   string
		handle   string
	}{
		{accounts.PlatformThreads, domain.AuthThreads, "th_1", "threads_user"},
		{accounts.PlatformInstagram, domain.AuthIGLogin, "ig_1", "ig_login_user"},
		{accounts.PlatformInstagram, domain.AuthFBLoginPage, "ig_2", "ig_fb_user"},
		{accounts.PlatformInstagram, domain.AuthUnified, "ig_3", "ig_unified_user"},
	}
	for _, tc := range valid {
		acct, err := reg.UpsertAccount(ctx, accounts.UpsertAccountParams{
			PrincipalID: "local",
			Platform:    tc.platform,
			MetaUserID:  tc.userID,
			Handle:      tc.handle,
			AuthProfile: string(tc.profile),
			Status:      accounts.StatusActive,
		})
		if err != nil {
			t.Fatalf("UpsertAccount(%s/%s): %v", tc.platform, tc.profile, err)
		}
		got, err := reg.Get(ctx, "local", acct.ID)
		if err != nil {
			t.Fatalf("Get(%s): %v", acct.ID, err)
		}
		if got.AuthProfile != string(tc.profile) {
			t.Errorf("AuthProfile = %q, want %q", got.AuthProfile, tc.profile)
		}
	}

	// 2. Invalid auth_profile "facebook" must be rejected by the SQLite CHECK constraint.
	_, err := db.SQL().ExecContext(ctx, `
		INSERT INTO accounts (id, principal_id, platform, meta_user_id, handle, auth_profile, is_default, status)
		VALUES ('acc_bad', 'local', 'instagram', 'ig_bad', 'bad', 'facebook', 0, 'active')
	`)
	if err == nil {
		t.Fatal("INSERT with auth_profile='facebook' succeeded, want CHECK constraint failure")
	}

	// 3. Legacy Threads insert omitting auth_profile defaults to 'threads'.
	if _, err := db.SQL().ExecContext(ctx, `
		INSERT INTO accounts (id, principal_id, platform, meta_user_id, handle, status)
		VALUES ('acc_legacy', 'local', 'threads', 'th_legacy', 'legacy_user', 'active')
	`); err != nil {
		t.Fatalf("legacy INSERT omitting auth_profile failed: %v", err)
	}
	var gotProfile string
	if err := db.SQL().QueryRowContext(ctx, `SELECT auth_profile FROM accounts WHERE id = 'acc_legacy'`).Scan(&gotProfile); err != nil {
		t.Fatalf("query legacy auth_profile: %v", err)
	}
	if gotProfile != string(domain.AuthThreads) {
		t.Errorf("legacy auth_profile = %q, want %q", gotProfile, domain.AuthThreads)
	}
}

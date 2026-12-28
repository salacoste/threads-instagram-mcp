package accounts_test

import (
	"context"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-03-09-7
// FR-018 AC1
func TestDefault_OnePerPrincipal(t *testing.T) {
	ctx := context.Background()
	te := newTestEnv(t, testkit.FixedClock(testkit.T0))

	alice := seedAccountAndToken(
		t, te, "pr_1", "u_1", "alice", "TOK_1", accounts.TokenSourceOAuth,
		testkit.T0, testkit.T0.Add(60*24*time.Hour), testkit.T0.Add(90*24*time.Hour),
		[]string{accounts.ScopeThreadsBasic},
	)
	bob := seedAccountAndToken(
		t, te, "pr_1", "u_2", "bob", "TOK_2", accounts.TokenSourceOAuth,
		testkit.T0, testkit.T0.Add(60*24*time.Hour), testkit.T0.Add(90*24*time.Hour),
		[]string{accounts.ScopeThreadsBasic},
	)

	if _, err := te.reg.SetDefault(ctx, "pr_1", alice.ID); err != nil {
		t.Fatalf("SetDefault(alice): %v", err)
	}
	if _, err := te.reg.SetDefault(ctx, "pr_1", bob.ID); err != nil {
		t.Fatalf("SetDefault(bob): %v", err)
	}

	var defCount int
	if err := te.db.SQL().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM accounts WHERE principal_id = 'pr_1' AND is_default = 1`,
	).Scan(&defCount); err != nil {
		t.Fatalf("count defaults: %v", err)
	}
	if defCount != 1 {
		t.Fatalf("default count = %d, want 1", defCount)
	}

	// Direct SQL insert of a second default for pr_1 must violate idx_accounts_default unique index.
	_, err := te.db.SQL().ExecContext(ctx, `
		INSERT INTO accounts (id, principal_id, platform, meta_user_id, handle, auth_profile, is_default, status)
		VALUES ('acc_dup_default', 'pr_1', 'threads', 'u_3', 'carol', 'threads_oauth', 1, 'active')
	`)
	if err == nil {
		t.Fatal("direct SQL insert of second default for pr_1 succeeded, want UNIQUE index violation")
	}
}

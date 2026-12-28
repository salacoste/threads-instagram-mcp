package accounts_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-03-09-1
// FR-018 AC2
func TestResolve_SingleAccountImplicit(t *testing.T) {
	ctx := context.Background()
	te := newTestEnv(t, testkit.FixedClock(testkit.T0))

	alice := seedAccountAndToken(
		t, te, "pr_1", "u_1", "alice", "TOK_1", accounts.TokenSourceOAuth,
		testkit.T0, testkit.T0.Add(60*24*time.Hour), testkit.T0.Add(90*24*time.Hour),
		[]string{accounts.ScopeThreadsBasic},
	)

	ref, err := te.reg.Resolve(ctx, "pr_1", "")
	if err != nil {
		t.Fatalf("Resolve(pr_1, ''): %v", err)
	}
	if ref.ID != alice.ID || ref.Handle != "alice" {
		t.Errorf("Resolve = %+v, want alice (%s)", ref, alice.ID)
	}
}

// T-03-09-2
// FR-018 AC1
func TestResolve_TwoAccountsNoDefault_AccountRequired(t *testing.T) {
	ctx := context.Background()
	te := newTestEnv(t, testkit.FixedClock(testkit.T0))

	seedAccountAndToken(
		t, te, "pr_1", "u_2", "bob", "TOK_2", accounts.TokenSourceOAuth,
		testkit.T0, testkit.T0.Add(60*24*time.Hour), testkit.T0.Add(90*24*time.Hour),
		[]string{accounts.ScopeThreadsBasic},
	)
	seedAccountAndToken(
		t, te, "pr_1", "u_1", "alice", "TOK_1", accounts.TokenSourceOAuth,
		testkit.T0, testkit.T0.Add(60*24*time.Hour), testkit.T0.Add(90*24*time.Hour),
		[]string{accounts.ScopeThreadsBasic},
	)

	_, err := te.reg.Resolve(ctx, "pr_1", "")
	e, ok := errs.As(err)
	if !ok || e.Code != errs.CodeAccountRequired {
		t.Fatalf("Resolve err = %v, want account_required", err)
	}
	if e.Category != errs.CategoryInvalidArgument {
		t.Errorf("category = %q, want %q", e.Category, errs.CategoryInvalidArgument)
	}
	handles, _ := e.Details["handles"].([]string)
	want := []string{"alice", "bob"}
	if !slices.Equal(handles, want) {
		t.Errorf("details.handles = %v, want %v", handles, want)
	}
	if !strings.Contains(e.Hint, "accounts_set_default") {
		t.Errorf("hint = %q, want accounts_set_default mention", e.Hint)
	}
}

// T-03-09-3
// FR-018 AC1
func TestResolve_DefaultAndExplicitForms(t *testing.T) {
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
	if _, err := te.reg.SetDefault(ctx, "pr_1", "bob"); err != nil {
		t.Fatalf("SetDefault(bob): %v", err)
	}

	cases := []struct {
		arg    string
		wantID string
	}{
		{"", bob.ID},
		{"@Alice", alice.ID},
		{"alice", alice.ID},
		{alice.ID, alice.ID},
	}
	for _, tc := range cases {
		ref, err := te.reg.Resolve(ctx, "pr_1", tc.arg)
		if err != nil {
			t.Errorf("Resolve(%q) = %v", tc.arg, err)
			continue
		}
		if ref.ID != tc.wantID {
			t.Errorf("Resolve(%q).ID = %q, want %q", tc.arg, ref.ID, tc.wantID)
		}
	}
}

// T-03-09-4
// FR-018 AC1
func TestResolve_NoActiveAccounts_HintConnect(t *testing.T) {
	ctx := context.Background()
	te := newTestEnv(t, testkit.FixedClock(testkit.T0))

	alice := seedAccountAndToken(
		t, te, "pr_1", "u_1", "alice", "TOK_1", accounts.TokenSourceOAuth,
		testkit.T0, testkit.T0.Add(60*24*time.Hour), testkit.T0.Add(90*24*time.Hour),
		[]string{accounts.ScopeThreadsBasic},
	)
	if _, err := te.reg.Disconnect(ctx, "pr_1", alice.ID); err != nil {
		t.Fatalf("Disconnect(alice): %v", err)
	}

	_, err := te.reg.Resolve(ctx, "pr_1", "")
	e, ok := errs.As(err)
	if !ok || e.Code != errs.CodeAccountRequired {
		t.Fatalf("Resolve(0 active) err = %v, want account_required", err)
	}
	handles, _ := e.Details["handles"].([]string)
	if len(handles) != 0 {
		t.Errorf("details.handles = %v, want empty", handles)
	}
	if !strings.Contains(e.Hint, "accounts_connect") {
		t.Errorf("hint = %q, want accounts_connect mention", e.Hint)
	}
}

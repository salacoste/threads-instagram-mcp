package accounts_test

import (
	"context"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-03-09-5
// FR-019 AC1
func TestIsolation_ForeignAccount_NotFound(t *testing.T) {
	ctx := context.Background()
	te := newTestEnv(t, testkit.FixedClock(testkit.T0))

	alice := seedAccountAndToken(
		t, te, "principal_P", "u_1", "alice", "TOK_ALICE", accounts.TokenSourceOAuth,
		testkit.T0, testkit.T0.Add(60*24*time.Hour), testkit.T0.Add(90*24*time.Hour),
		[]string{accounts.ScopeThreadsBasic},
	)
	seedAccountAndToken(
		t, te, "principal_Q", "u_2", "carol", "TOK_CAROL", accounts.TokenSourceOAuth,
		testkit.T0, testkit.T0.Add(60*24*time.Hour), testkit.T0.Add(90*24*time.Hour),
		[]string{accounts.ScopeThreadsBasic},
	)

	// Q resolving P's account by handle or ID must return not_found (NEVER permission).
	for _, arg := range []string{"alice", "@alice", alice.ID} {
		_, err := te.reg.Resolve(ctx, "principal_Q", arg)
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeNotFound {
			t.Errorf("Resolve(Q, %q) err = %v, want not_found", arg, err)
		}
	}

	// Q calling SetDefault on P's account must return not_found and leave P unchanged.
	if _, err := te.reg.SetDefault(ctx, "principal_Q", alice.ID); err == nil {
		t.Fatal("SetDefault(Q, alice) = nil, want not_found")
	} else if e, ok := errs.As(err); !ok || e.Code != errs.CodeNotFound {
		t.Errorf("SetDefault(Q, alice) err = %v, want not_found", err)
	}

	// Q calling Disconnect on P's account must return not_found and leave P active.
	if _, err := te.reg.Disconnect(ctx, "principal_Q", alice.ID); err == nil {
		t.Fatal("Disconnect(Q, alice) = nil, want not_found")
	} else if e, ok := errs.As(err); !ok || e.Code != errs.CodeNotFound {
		t.Errorf("Disconnect(Q, alice) err = %v, want not_found", err)
	}

	// Confirm P's alice is completely untouched.
	gotAlice, err := te.reg.Get(ctx, "principal_P", alice.ID)
	if err != nil || gotAlice.Status != accounts.StatusActive || gotAlice.IsDefault {
		t.Errorf("P's alice changed: %+v err=%v", gotAlice, err)
	}
}

// T-03-09-6
// FR-019 AC1
func TestIsolation_ListAndTokenStoreScopedToPrincipal(t *testing.T) {
	ctx := context.Background()
	te := newTestEnv(t, testkit.FixedClock(testkit.T0))
	markers := testkit.MarkerSecrets()

	alice := seedAccountAndToken(
		t, te, "principal_P", "u_1", "alice", markers.MetaToken, accounts.TokenSourceOAuth,
		testkit.T0, testkit.T0.Add(60*24*time.Hour), testkit.T0.Add(90*24*time.Hour),
		[]string{accounts.ScopeThreadsBasic},
	)
	carol := seedAccountAndToken(
		t, te, "principal_Q", "u_2", "carol", markers.MetaTokenB, accounts.TokenSourceOAuth,
		testkit.T0, testkit.T0.Add(60*24*time.Hour), testkit.T0.Add(90*24*time.Hour),
		[]string{accounts.ScopeThreadsBasic},
	)

	// Registry.List(Q) must contain only carol.
	listQ, err := te.reg.List(ctx, "principal_Q")
	if err != nil {
		t.Fatalf("List(Q): %v", err)
	}
	if len(listQ) != 1 || listQ[0].ID != carol.ID || listQ[0].Handle != "carol" {
		t.Fatalf("List(Q) = %+v, want only carol", listQ)
	}

	// TokenStore.Get(Q, alice.ID) must return not_found.
	if _, err := te.tokens.Get(ctx, "principal_Q", alice.ID, accounts.TokenKindLongLived); err == nil {
		t.Fatal("TokenStore.Get(Q, alice) = nil, want not_found")
	} else if e, ok := errs.As(err); !ok || e.Code != errs.CodeNotFound {
		t.Errorf("TokenStore.Get(Q, alice) err = %v, want not_found", err)
	}

	// TokenStore.Delete(Q, alice.ID) must NOT delete P's token.
	if err := te.tokens.Delete(ctx, "principal_Q", alice.ID, accounts.TokenKindLongLived); err != nil {
		t.Fatalf("TokenStore.Delete(Q, alice): %v", err)
	}
	tokP, err := te.tokens.Get(ctx, "principal_P", alice.ID, accounts.TokenKindLongLived)
	if err != nil || tokP.Value != markers.MetaToken {
		t.Errorf("P's token affected by Q's Delete: tok=%+v err=%v", tokP, err)
	}
}

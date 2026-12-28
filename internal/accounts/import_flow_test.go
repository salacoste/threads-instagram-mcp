package accounts_test

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

// stubDebugThreadsAPI wraps a ThreadsAPI to override DebugToken responses for
// invalid / short-lived token import cases (STORY-03-05 AC2..3).
type stubDebugThreadsAPI struct {
	threads.ThreadsAPI
	debugFn func(ctx context.Context, token, inputToken string) (threads.TokenDebug, error)
}

func (s *stubDebugThreadsAPI) DebugToken(ctx context.Context, token, inputToken string) (threads.TokenDebug, error) {
	if s.debugFn != nil {
		return s.debugFn(ctx, token, inputToken)
	}
	return s.ThreadsAPI.DebugToken(ctx, token, inputToken)
}

// T-03-05-1
// FR-014 AC1
func TestFlow_ImportToken_Valid_StoredAsImported(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)

	synctest.Test(t, func(t *testing.T) {
		clk := clock.Real{}
		mf := metafake.New(t)
		mf.Seed("one-account")
		te := newTestEnvWithDB(t, db, clk)
		api := newThreadsAPI(mf, clk, nil)
		imp := accounts.NewImporter(te.reg, te.tokens, api, clk, accounts.ImportConfig{
			RequiredToolsets: []string{"threads.write"},
		})

		res, err := imp.ImportToken(ctx, "pr_1", accounts.PlatformThreads, metafake.OneAccountToken, "")
		if err != nil {
			t.Fatalf("ImportToken: %v", err)
		}
		if res.Account.Handle != metafake.OneAccountHandle {
			t.Errorf("Handle = %q, want %q", res.Account.Handle, metafake.OneAccountHandle)
		}
		if res.Account.TokenSource != accounts.TokenSourceImported {
			t.Errorf("TokenSource = %q, want %q", res.Account.TokenSource, accounts.TokenSourceImported)
		}

		// Verify stored token has source='imported', scopes, and expires_at from debug_token.
		tok, err := te.tokens.Get(ctx, "pr_1", res.Account.ID, accounts.TokenKindLongLived)
		if err != nil {
			t.Fatalf("TokenStore.Get: %v", err)
		}
		if tok.Source != accounts.TokenSourceImported {
			t.Errorf("stored source = %q, want %q", tok.Source, accounts.TokenSourceImported)
		}
		if tok.Value != metafake.OneAccountToken {
			t.Errorf("stored token value mismatch")
		}
		if len(tok.Scopes) == 0 {
			t.Errorf("stored scopes empty, want scopes from debug_token")
		}
		if tok.ExpiresAt.IsZero() {
			t.Errorf("stored expires_at is zero")
		}

		// Verify metafake recorded 1 debug_token call and 1 me call.
		calls := mf.Inspect().Calls()
		var debugCalls, meCalls int
		for _, c := range calls {
			switch c.Endpoint {
			case "debug_token":
				debugCalls++
			case "me":
				meCalls++
			}
		}
		if debugCalls != 1 || meCalls != 1 {
			t.Errorf("metafake calls: debug_token=%d me=%d, want 1 and 1", debugCalls, meCalls)
		}
	})
}

// T-03-05-2
// FR-014 AC1
func TestFlow_ImportToken_Invalid_NothingStored(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	te := newTestEnv(t, clk)
	mf := metafake.New(t)
	mf.Seed("one-account")
	markers := testkit.MarkerSecrets()

	api := &stubDebugThreadsAPI{
		ThreadsAPI: newThreadsAPI(mf, clk, nil),
		debugFn: func(_ context.Context, _, _ string) (threads.TokenDebug, error) {
			return threads.TokenDebug{
				AppID:   "app_1",
				IsValid: false,
			}, nil
		},
	}
	imp := accounts.NewImporter(te.reg, te.tokens, api, clk, accounts.ImportConfig{})

	_, err := imp.ImportToken(ctx, "pr_1", accounts.PlatformThreads, markers.MetaToken, "")
	e, ok := errs.As(err)
	if !ok || e.Code != errs.CodeInvalidArgument {
		t.Fatalf("ImportToken(invalid) err = %v, want invalid_argument", err)
	}
	if !strings.Contains(e.Hint, "debug_token") {
		t.Errorf("Hint = %q, want hint mentioning debug_token", e.Hint)
	}
	if strings.Contains(err.Error(), markers.MetaToken) || strings.Contains(e.Hint, markers.MetaToken) {
		t.Errorf("error leaked raw token value")
	}

	// Verify no account or token row exists.
	var acctCount, tokCount int
	_ = te.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts`).Scan(&acctCount)
	_ = te.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM tokens`).Scan(&tokCount)
	if acctCount != 0 || tokCount != 0 {
		t.Errorf("rows stored after invalid import: accounts=%d tokens=%d, want 0 and 0", acctCount, tokCount)
	}
}

// T-03-05-3
// FR-014 AC1
func TestFlow_ImportToken_ShortLived_Rejected(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	te := newTestEnv(t, clk)
	mf := metafake.New(t)
	mf.Seed("one-account")

	api := &stubDebugThreadsAPI{
		ThreadsAPI: newThreadsAPI(mf, clk, nil),
		debugFn: func(_ context.Context, _, _ string) (threads.TokenDebug, error) {
			return threads.TokenDebug{
				AppID:     "app_1",
				IsValid:   true,
				UserID:    metafake.OneAccountID,
				ExpiresAt: testkit.T0.Add(1 * time.Hour).Unix(),
				Scopes:    []string{accounts.ScopeThreadsBasic},
			}, nil
		},
	}
	imp := accounts.NewImporter(te.reg, te.tokens, api, clk, accounts.ImportConfig{})

	_, err := imp.ImportToken(ctx, "pr_1", accounts.PlatformThreads, "SHORT_LIVED_TOK_1", "")
	e, ok := errs.As(err)
	if !ok || e.Code != errs.CodeInvalidArgument {
		t.Fatalf("ImportToken(short-lived) err = %v, want invalid_argument", err)
	}
	if !strings.Contains(e.Hint, "long-lived token required") {
		t.Errorf("Hint = %q, want 'long-lived token required'", e.Hint)
	}

	var acctCount, tokCount int
	_ = te.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts`).Scan(&acctCount)
	_ = te.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM tokens`).Scan(&tokCount)
	if acctCount != 0 || tokCount != 0 {
		t.Errorf("rows stored after short-lived import: accounts=%d tokens=%d, want 0 and 0", acctCount, tokCount)
	}
}

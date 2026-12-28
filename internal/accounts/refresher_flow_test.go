package accounts_test

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/graph"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

func countRefreshCalls(mf *metafake.Fake) int {
	n := 0
	for _, c := range mf.Inspect().Calls() {
		if c.Endpoint == "refresh_access_token" {
			n++
		}
	}
	return n
}

func runRefresherFlow(t *testing.T, source string) {
	t.Helper()
	db := testkit.NewDB(t)

	synctest.Test(t, func(t *testing.T) {
		clk := clock.Real{}
		start := clk.Now().UTC()
		mf := metafake.New(t)
		mf.Seed("one-account")
		te := newTestEnvWithDB(t, db, clk)

		acct := seedAccountAndToken(
			t, te, "pr_1", metafake.OneAccountID, metafake.OneAccountHandle,
			metafake.OneAccountToken, source,
			start, start.Add(60*24*time.Hour), start.Add(90*24*time.Hour),
			[]string{accounts.ScopeThreadsBasic},
		)

		api := newThreadsAPI(mf, clk, nil)
		ref := accounts.NewRefresher(te.reg, te.tokens, api, clk,
			accounts.DefaultRefreshThreshold, accounts.DefaultRefreshCheckInterval, nil)

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- ref.Run(ctx) }()

		// Advance 52d23h (strictly before T0+53d): zero refreshes must occur.
		time.Sleep(52*24*time.Hour + 23*time.Hour)
		synctest.Wait()
		if got := countRefreshCalls(mf); got != 0 {
			t.Fatalf("refresh calls before T0+53d = %d, want 0", got)
		}

		// Advance 2h (to T0+53d+1h): exactly one refresh must occur.
		time.Sleep(2 * time.Hour)
		synctest.Wait()
		if got := countRefreshCalls(mf); got != 1 {
			t.Fatalf("refresh calls at T0+53d+1h = %d, want 1", got)
		}

		cancel()
		<-done

		tok, err := te.tokens.Get(context.Background(), "pr_1", acct.ID, accounts.TokenKindLongLived)
		if err != nil {
			t.Fatalf("TokenStore.Get after refresh: %v", err)
		}
		if tok.Source != source {
			t.Errorf("source after refresh = %q, want %q", tok.Source, source)
		}
		wantRefreshedAt := start.Add(53 * 24 * time.Hour)
		if tok.RefreshedAt.Before(wantRefreshedAt) || tok.RefreshedAt.After(wantRefreshedAt.Add(time.Hour)) {
			t.Errorf("refreshed_at = %v, want within [%v, %v]", tok.RefreshedAt, wantRefreshedAt, wantRefreshedAt.Add(time.Hour))
		}
		// Meta's refresh_access_token fixture returns expires_in=5183944 (~60d).
		wantExp := tok.RefreshedAt.Add(5183944 * time.Second)
		if !tok.ExpiresAt.Equal(wantExp) {
			t.Errorf("expires_at = %v, want %v (refreshed_at + expires_in)", tok.ExpiresAt, wantExp)
		}
	})
}

// T-03-06-2
// FR-015 AC1
func TestFlow_Refresher_RefreshesBeforeExpiry_None(t *testing.T) {
	runRefresherFlow(t, accounts.TokenSourceOAuth)
}

// T-03-06-3
// FR-015 AC1
func TestFlow_Refresher_ImportedToken_None(t *testing.T) {
	runRefresherFlow(t, accounts.TokenSourceImported)
}

// T-03-06-4
// FR-015 AC2
func TestFlow_Refresher_TokenExpired(t *testing.T) {
	db := testkit.NewDB(t)

	synctest.Test(t, func(t *testing.T) {
		clk := clock.Real{}
		start := clk.Now().UTC()
		mf := metafake.New(t)
		mf.Seed("one-account")
		mf.Faults().Add(metafake.Fault{
			Kind:     metafake.TokenExpired,
			Endpoint: "refresh_access_token",
			Times:    1,
		})
		te := newTestEnvWithDB(t, db, clk)

		acct := seedAccountAndToken(
			t, te, "pr_1", metafake.OneAccountID, metafake.OneAccountHandle,
			metafake.OneAccountToken, accounts.TokenSourceOAuth,
			start, start.Add(60*24*time.Hour), start.Add(90*24*time.Hour),
			[]string{accounts.ScopeThreadsBasic},
		)

		api := newThreadsAPI(mf, clk, nil)
		ref := accounts.NewRefresher(te.reg, te.tokens, api, clk,
			accounts.DefaultRefreshThreshold, accounts.DefaultRefreshCheckInterval, nil)

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- ref.Run(ctx) }()

		time.Sleep(53*24*time.Hour + time.Hour)
		synctest.Wait()

		cancel()
		<-done

		gotAcct, err := te.reg.Get(context.Background(), "pr_1", acct.ID)
		if err != nil {
			t.Fatalf("Registry.Get: %v", err)
		}
		if gotAcct.Status != accounts.StatusReauthRequired {
			t.Errorf("account status = %q, want %q", gotAcct.Status, accounts.StatusReauthRequired)
		}

		// Stored token must remain unchanged.
		tok, err := te.tokens.Get(context.Background(), "pr_1", acct.ID, accounts.TokenKindLongLived)
		if err != nil {
			t.Fatalf("TokenStore.Get: %v", err)
		}
		if tok.Value != metafake.OneAccountToken || !tok.RefreshedAt.Equal(start) {
			t.Errorf("stored token changed after TokenExpired: refreshed_at=%v want %v", tok.RefreshedAt, start)
		}
	})
}

// T-03-06-5
// FR-015 AC1
func TestFlow_Refresher_Status5xx(t *testing.T) {
	db := testkit.NewDB(t)

	synctest.Test(t, func(t *testing.T) {
		clk := clock.Real{}
		start := clk.Now().UTC()
		mf := metafake.New(t)
		mf.Seed("one-account")
		mf.Faults().Add(metafake.Fault{
			Kind:     metafake.Status5xx,
			Endpoint: "refresh_access_token",
			Times:    1,
		})
		te := newTestEnvWithDB(t, db, clk)

		acct := seedAccountAndToken(
			t, te, "pr_1", metafake.OneAccountID, metafake.OneAccountHandle,
			metafake.OneAccountToken, accounts.TokenSourceOAuth,
			start, start.Add(60*24*time.Hour), start.Add(90*24*time.Hour),
			[]string{accounts.ScopeThreadsBasic},
		)

		// Single-attempt HTTP policy so the 1x 5xx fault fails the first tick and tests Refresher's next-tick retry.
		api := newThreadsAPI(mf, clk, &graph.RetryPolicy{MaxAttempts: 1})
		ref := accounts.NewRefresher(te.reg, te.tokens, api, clk,
			accounts.DefaultRefreshThreshold, accounts.DefaultRefreshCheckInterval, nil)

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- ref.Run(ctx) }()

		// At exactly T0+53d, tick hits 5xx fault: status must stay active.
		time.Sleep(53 * 24 * time.Hour)
		synctest.Wait()
		if got := countRefreshCalls(mf); got != 1 {
			t.Fatalf("refresh calls after first due tick = %d, want 1", got)
		}
		gotAcct, err := te.reg.Get(context.Background(), "pr_1", acct.ID)
		if err != nil {
			t.Fatalf("Registry.Get after 5xx: %v", err)
		}
		if gotAcct.Status != accounts.StatusActive {
			t.Errorf("status after transient 5xx = %q, want %q", gotAcct.Status, accounts.StatusActive)
		}

		// Next tick (+1h) must succeed.
		time.Sleep(time.Hour)
		synctest.Wait()
		if got := countRefreshCalls(mf); got != 2 {
			t.Fatalf("refresh calls after second tick = %d, want 2", got)
		}

		cancel()
		<-done

		tok, err := te.tokens.Get(context.Background(), "pr_1", acct.ID, accounts.TokenKindLongLived)
		if err != nil {
			t.Fatalf("TokenStore.Get after retry: %v", err)
		}
		wantRefreshed := start.Add(53*24*time.Hour + time.Hour)
		if !tok.RefreshedAt.Equal(wantRefreshed) {
			t.Errorf("refreshed_at = %v, want %v", tok.RefreshedAt, wantRefreshed)
		}
	})
}

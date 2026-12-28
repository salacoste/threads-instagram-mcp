package accounts_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-03-08-4
// FR-017 AC3
func TestDisconnect_PurgesTokensAndAccountData(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	notif := &testkit.RecordingNotifier{}
	te := newTestEnv(t, clk, accounts.WithNotifier(notif))
	markers := testkit.MarkerSecrets()

	alice := seedAccountAndToken(
		t, te, "pr_1", "u_1", "alice", markers.MetaToken, accounts.TokenSourceOAuth,
		testkit.T0, testkit.T0.Add(60*24*time.Hour), testkit.T0.Add(90*24*time.Hour),
		[]string{accounts.ScopeThreadsBasic},
	)
	bob := seedAccountAndToken(
		t, te, "pr_1", "u_2", "bob", markers.MetaTokenB, accounts.TokenSourceOAuth,
		testkit.T0, testkit.T0.Add(60*24*time.Hour), testkit.T0.Add(90*24*time.Hour),
		[]string{accounts.ScopeThreadsBasic},
	)
	if _, err := te.reg.SetDefault(ctx, "pr_1", "alice"); err != nil {
		t.Fatalf("SetDefault(alice): %v", err)
	}

	// Seed 2 inbox_items and 1 quota_snapshot for alice, plus 1 each for bob.
	ts := testkit.T0.Format(time.RFC3339Nano)
	for _, stmt := range []struct {
		q    string
		args []any
	}{
		{`INSERT INTO inbox_items (id, account_id, kind, ref_id, at, seen) VALUES ('in_1', ?, 'mention', 'p1', ?, 0)`, []any{alice.ID, ts}},
		{`INSERT INTO inbox_items (id, account_id, kind, ref_id, at, seen) VALUES ('in_2', ?, 'reply', 'p2', ?, 0)`, []any{alice.ID, ts}},
		{`INSERT INTO inbox_items (id, account_id, kind, ref_id, at, seen) VALUES ('in_3', ?, 'mention', 'p3', ?, 0)`, []any{bob.ID, ts}},
		{`INSERT INTO quota_snapshots (account_id, at, quota_usage, config_json) VALUES (?, ?, 5, '{}')`, []any{alice.ID, ts}},
		{`INSERT INTO quota_snapshots (account_id, at, quota_usage, config_json) VALUES (?, ?, 3, '{}')`, []any{bob.ID, ts}},
	} {
		if _, err := te.db.SQL().ExecContext(ctx, stmt.q, stmt.args...); err != nil {
			t.Fatalf("seed aux row: %v", err)
		}
	}

	disc, err := te.reg.Disconnect(ctx, "pr_1", alice.ID)
	if err != nil {
		t.Fatalf("Disconnect(alice): %v", err)
	}
	if disc.Status != accounts.StatusDisconnected || disc.IsDefault {
		t.Errorf("disconnected alice = %+v, want status=disconnected is_default=false", disc)
	}

	// Alice's row is kept in accounts for audit trail, with status=disconnected and is_default=0.
	var status string
	var isDef int
	if err := te.db.SQL().QueryRowContext(ctx, `SELECT status, is_default FROM accounts WHERE id = ?`, alice.ID).Scan(&status, &isDef); err != nil {
		t.Fatalf("alice row missing after disconnect: %v", err)
	}
	if status != accounts.StatusDisconnected || isDef != 0 {
		t.Errorf("alice DB row = (status=%q is_default=%d), want disconnected/0", status, isDef)
	}

	// Alice's tokens, inbox_items, and quota_snapshots must be purged; bob's untouched.
	assertCount := func(table, acctID string, want int) {
		t.Helper()
		var n int
		if err := te.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table+` WHERE account_id = ?`, acctID).Scan(&n); err != nil {
			t.Fatalf("count %s(%s): %v", table, acctID, err)
		}
		if n != want {
			t.Errorf("%s count for %s = %d, want %d", table, acctID, n, want)
		}
	}
	assertCount("tokens", alice.ID, 0)
	assertCount("inbox_items", alice.ID, 0)
	assertCount("quota_snapshots", alice.ID, 0)
	assertCount("tokens", bob.ID, 1)
	assertCount("inbox_items", bob.ID, 1)
	assertCount("quota_snapshots", bob.ID, 1)

	// Registry.List hides disconnected alice and shows only bob.
	list, err := te.reg.List(ctx, "pr_1")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 1 || list[0].ID != bob.ID {
		t.Errorf("List after disconnect = %+v, want only bob (%s)", list, bob.ID)
	}

	// Verify serialized List output never leaks tokens or kek_id.
	rawJSON, err := json.Marshal(list)
	if err != nil {
		t.Fatalf("marshal list: %v", err)
	}
	testkit.ScanForMarkers(t, "accounts-list-json", rawJSON)
}

// T-03-08-2
// FR-017 AC2
func TestRegistry_SetDefault_NotifiesAndUnknownNotFound(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	notif := &testkit.RecordingNotifier{}
	te := newTestEnv(t, clk, accounts.WithNotifier(notif))

	seedAccountAndToken(
		t, te, "pr_1", "u_1", "alice", "TOK_A", accounts.TokenSourceOAuth,
		testkit.T0, testkit.T0.Add(60*24*time.Hour), testkit.T0.Add(90*24*time.Hour),
		[]string{accounts.ScopeThreadsBasic},
	)
	seedAccountAndToken(
		t, te, "pr_1", "u_2", "bob", "TOK_B", accounts.TokenSourceOAuth,
		testkit.T0, testkit.T0.Add(60*24*time.Hour), testkit.T0.Add(90*24*time.Hour),
		[]string{accounts.ScopeThreadsBasic},
	)

	if _, err := te.reg.SetDefault(ctx, "pr_1", "alice"); err != nil {
		t.Fatalf("SetDefault(alice): %v", err)
	}
	updated, err := te.reg.SetDefault(ctx, "pr_1", "bob")
	if err != nil {
		t.Fatalf("SetDefault(bob): %v", err)
	}
	if !updated.IsDefault || updated.Handle != "bob" {
		t.Errorf("updated = %+v, want bob is_default=true", updated)
	}

	list, err := te.reg.List(ctx, "pr_1")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	for _, a := range list {
		wantDef := a.Handle == "bob"
		if a.IsDefault != wantDef {
			t.Errorf("account %s is_default=%v, want %v", a.Handle, a.IsDefault, wantDef)
		}
	}

	// Notifier must have received resources/updated for threads-instagram-mcp://accounts.
	events := notif.Notifications()
	if len(events) != 2 || events[1].Kind != "resources/updated" || events[1].Message != accounts.AccountsResourceURI {
		t.Errorf("notifications = %+v, want 2 resources/updated for %s", events, accounts.AccountsResourceURI)
	}

	// Unknown account returns not_found and leaves bob as default.
	if _, err := te.reg.SetDefault(ctx, "pr_1", "nobody"); err == nil {
		t.Fatal("SetDefault(nobody) = nil, want not_found")
	} else if e, ok := errs.As(err); !ok || e.Code != errs.CodeNotFound {
		t.Errorf("SetDefault(nobody) err = %v, want not_found", err)
	}
	ref, err := te.reg.Resolve(ctx, "pr_1", "")
	if err != nil || ref.Handle != "bob" {
		t.Errorf("Resolve after failed SetDefault = (%+v, %v), want bob", ref, err)
	}
}

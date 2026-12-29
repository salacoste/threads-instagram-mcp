package intel_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/intel"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

func TestStore_WatchlistCRUD_Cap_Isolation_AndCascade(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	st := intel.NewStore(db.DB, intel.WithClock(clk))

	const (
		principalA = "pr_alpha"
		principalB = "pr_beta"
	)

	// Invalid usernames rejected.
	for _, bad := range []string{"", "@", "has space", "bad-dash", "way_too_long_username_over_thirty_chars"} {
		if _, err := st.AddWatchlist(ctx, intel.Watchlist{
			PrincipalID:    principalA,
			AccountID:      "acc_1",
			Platform:       intel.PlatformInstagram,
			TargetUsername: bad,
		}); err == nil {
			t.Fatalf("expected error for invalid username %q", bad)
		}
	}

	// Leading '@' stripped and lowercased.
	wl, err := st.AddWatchlist(ctx, intel.Watchlist{
		PrincipalID:    principalA,
		AccountID:      "acc_1",
		Platform:       intel.PlatformInstagram,
		TargetUsername: "@Competitor.One_1",
	})
	if err != nil {
		t.Fatalf("AddWatchlist: %v", err)
	}
	if wl.TargetUsername != "competitor.one_1" {
		t.Fatalf("TargetUsername = %q, want competitor.one_1", wl.TargetUsername)
	}
	if wl.CadenceHours != intel.DefaultCadenceHours {
		t.Fatalf("CadenceHours = %d, want %d", wl.CadenceHours, intel.DefaultCadenceHours)
	}

	// Duplicate for same principal rejected with CodeConflict.
	if _, err := st.AddWatchlist(ctx, intel.Watchlist{
		PrincipalID:    principalA,
		AccountID:      "acc_1",
		Platform:       intel.PlatformInstagram,
		TargetUsername: "competitor.one_1",
	}); err == nil {
		t.Fatal("expected duplicate watchlist error")
	} else if e, ok := errs.As(err); !ok || e.Code != errs.CodeConflict {
		t.Fatalf("expected CodeConflict, got %v", err)
	}

	// Cross-principal isolation: Principal B cannot read, pause, or remove Principal A's watchlist.
	if _, err := st.GetWatchlist(ctx, principalB, wl.ID); err == nil {
		t.Fatal("principalB should not read principalA watchlist")
	}
	if _, err := st.PauseWatchlist(ctx, principalB, wl.ID); err == nil {
		t.Fatal("principalB should not pause principalA watchlist")
	}
	removed, err := st.RemoveWatchlist(ctx, principalB, wl.ID)
	if err != nil {
		t.Fatalf("RemoveWatchlist(principalB): %v", err)
	}
	if removed {
		t.Fatal("principalB must not remove principalA watchlist")
	}

	// Principal B can independently watch the same username.
	wlB, err := st.AddWatchlist(ctx, intel.Watchlist{
		PrincipalID:    principalB,
		AccountID:      "acc_b",
		Platform:       intel.PlatformInstagram,
		TargetUsername: "competitor.one_1",
	})
	if err != nil {
		t.Fatalf("principalB AddWatchlist: %v", err)
	}
	if wlB.ID == wl.ID {
		t.Fatal("distinct principals got identical watchlist ID")
	}

	// Insert snapshot and verify atomic cascade delete on RemoveWatchlist.
	snap, err := st.InsertSnapshot(ctx, intel.Snapshot{
		WatchlistID:    wl.ID,
		PrincipalID:    principalA,
		CapturedAt:     testkit.T0,
		FollowersCount: 12000,
		MediaCount:     210,
		ProfileText:    intel.ProfileText{Biography: "rival bio"},
	})
	if err != nil {
		t.Fatalf("InsertSnapshot: %v", err)
	}
	if snap.ID == "" {
		t.Fatal("expected generated snapshot ID")
	}

	// Pause & Resume lifecycle.
	paused, err := st.PauseWatchlist(ctx, principalA, wl.ID)
	if err != nil || paused.Status != intel.StatusPaused {
		t.Fatalf("PauseWatchlist: %+v, err=%v", paused, err)
	}
	resumed, err := st.ResumeWatchlist(ctx, principalA, wl.ID)
	if err != nil || resumed.Status != intel.StatusActive {
		t.Fatalf("ResumeWatchlist: %+v, err=%v", resumed, err)
	}

	// PauseByAccount pauses all active watchlists for acc_1.
	nPaused, err := st.PauseByAccount(ctx, "acc_1")
	if err != nil || nPaused != 1 {
		t.Fatalf("PauseByAccount = (%d, %v), want (1, nil)", nPaused, err)
	}
	afterDisconnect, err := st.GetWatchlist(ctx, principalA, wl.ID)
	if err != nil || afterDisconnect.Status != intel.StatusPaused {
		t.Fatalf("after PauseByAccount status = %q, err=%v", afterDisconnect.Status, err)
	}

	// RemoveWatchlist cascades deletion of snapshots.
	removed, err = st.RemoveWatchlist(ctx, principalA, wl.ID)
	if err != nil || !removed {
		t.Fatalf("RemoveWatchlist = (%v, %v), want (true, nil)", removed, err)
	}
	snapsAfter, err := st.ListSnapshots(ctx, principalA, wl.ID, time.Time{}, time.Time{})
	if err != nil {
		t.Fatalf("ListSnapshots after remove: %v", err)
	}
	if len(snapsAfter) != 0 {
		t.Fatalf("expected 0 snapshots after cascade delete, got %d", len(snapsAfter))
	}

	// Enforce max 25 active watchlists per principal.
	for i := 0; i < intel.MaxActiveWatchlistsPerPrincipal; i++ {
		if _, err := st.AddWatchlist(ctx, intel.Watchlist{
			PrincipalID:    principalA,
			AccountID:      "acc_1",
			Platform:       intel.PlatformThreads,
			TargetUsername: fmt.Sprintf("rival_%02d", i),
		}); err != nil {
			t.Fatalf("AddWatchlist %d: %v", i, err)
		}
	}
	_, err = st.AddWatchlist(ctx, intel.Watchlist{
		PrincipalID:    principalA,
		AccountID:      "acc_1",
		Platform:       intel.PlatformThreads,
		TargetUsername: "rival_26",
	})
	if err == nil {
		t.Fatal("expected 26th active watchlist to be rejected")
	}
	if e, ok := errs.As(err); !ok || e.Code != errs.CodePolicyViolation {
		t.Fatalf("expected CodePolicyViolation on 26th watchlist, got %v", err)
	}
}

func TestStore_InspirationCRUD_AndIsolation(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	st := intel.NewStore(db.DB, intel.WithClock(clk))

	it1, err := st.SaveInspiration(ctx, intel.InspirationItem{
		PrincipalID:    "pr_a",
		Platform:       intel.PlatformInstagram,
		URL:            "https://example.test/reel/1",
		AuthorUsername: "creator_a",
		Title:          "Hook example",
		Notes:          "Strong opening 2s",
		Tags:           []string{"Hooks", "Reels"},
		OEmbedEnriched: false,
	})
	if err != nil {
		t.Fatalf("SaveInspiration: %v", err)
	}
	if len(it1.Tags) != 2 || it1.Tags[0] != "hooks" {
		t.Fatalf("expected normalized lowercase tags, got %v", it1.Tags)
	}

	// Cross-principal read blocked.
	if _, err := st.GetInspiration(ctx, "pr_b", it1.ID); err == nil {
		t.Fatal("pr_b should not read pr_a inspiration item")
	}

	// Tag + pin update.
	pin := true
	note := "Updated creative note"
	updated, err := st.TagInspiration(ctx, "pr_a", it1.ID, []string{"hooks", "carousel"}, &note, &pin)
	if err != nil {
		t.Fatalf("TagInspiration: %v", err)
	}
	if !updated.Pinned || updated.Notes != note || len(updated.Tags) != 2 {
		t.Fatalf("unexpected updated item: %+v", updated)
	}

	// List with tag filter.
	page, err := st.ListInspirations(ctx, intel.ListInspirationsQuery{
		PrincipalID: "pr_a",
		Tag:         "carousel",
		Pinned:      &pin,
	})
	if err != nil {
		t.Fatalf("ListInspirations: %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].ID != it1.ID {
		t.Fatalf("unexpected list result: %+v", page.Items)
	}

	// Delete idempotently.
	deleted, err := st.DeleteInspiration(ctx, "pr_a", it1.ID)
	if err != nil || !deleted {
		t.Fatalf("DeleteInspiration = (%v, %v), want (true, nil)", deleted, err)
	}
	deletedAgain, err := st.DeleteInspiration(ctx, "pr_a", it1.ID)
	if err != nil || deletedAgain {
		t.Fatalf("second DeleteInspiration = (%v, %v), want (false, nil)", deletedAgain, err)
	}
}

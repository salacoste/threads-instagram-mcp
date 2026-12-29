package intel_test

import (
	"context"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/intel"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

func TestPruneRetention_Day30Scrub_Day90Delete_AndPinnedSurvival(t *testing.T) {
	ctx := context.Background()
	base := testkit.T0
	clk := testkit.FixedClock(base)
	db := testkit.NewDB(t, store.WithClock(clk))
	st := intel.NewStore(db.DB, intel.WithClock(clk))

	wl, err := st.AddWatchlist(ctx, intel.Watchlist{
		PrincipalID:    "pr_1",
		AccountID:      "acc_1",
		Platform:       intel.PlatformInstagram,
		TargetUsername: "rival_ret",
	})
	if err != nil {
		t.Fatalf("AddWatchlist: %v", err)
	}

	// Snapshot 1: day 0 (will be 91d old at day 91 -> hard-deleted; 31d old at day 31 -> scrubbed).
	snapOld, err := st.InsertSnapshot(ctx, intel.Snapshot{
		WatchlistID:    wl.ID,
		PrincipalID:    "pr_1",
		CapturedAt:     base,
		FollowersCount: 42000,
		MediaCount:     300,
		Metrics:        intel.SnapshotMetrics{AvgLikes: 850, AvgComments: 40},
		ProfileText:    intel.ProfileText{Username: "rival_ret", Biography: "sensitive bio text"},
		RecentPosts:    []intel.RecentPost{{ID: "p1", Caption: "caption to scrub"}},
	})
	if err != nil {
		t.Fatalf("InsertSnapshot(old): %v", err)
	}

	// Snapshot 2: day 20 (only 11d old at day 31 -> untouched at day 31; 71d old at day 91 -> scrubbed at day 91).
	snapMid, err := st.InsertSnapshot(ctx, intel.Snapshot{
		WatchlistID:    wl.ID,
		PrincipalID:    "pr_1",
		CapturedAt:     base.Add(20 * 24 * time.Hour),
		FollowersCount: 45000,
		MediaCount:     310,
		ProfileText:    intel.ProfileText{Biography: "mid bio"},
		RecentPosts:    []intel.RecentPost{{ID: "p2", Caption: "mid caption"}},
	})
	if err != nil {
		t.Fatalf("InsertSnapshot(mid): %v", err)
	}

	// Inspiration items: one expired non-pinned, one expired pinned.
	expiredUnpinned, err := st.SaveInspiration(ctx, intel.InspirationItem{
		PrincipalID: "pr_1",
		Platform:    intel.PlatformInstagram,
		Title:       "Ephemeral idea",
		Pinned:      false,
		ExpiresAt:   base.Add(10 * 24 * time.Hour),
	})
	if err != nil {
		t.Fatalf("SaveInspiration(unpinned): %v", err)
	}
	expiredPinned, err := st.SaveInspiration(ctx, intel.InspirationItem{
		PrincipalID: "pr_1",
		Platform:    intel.PlatformInstagram,
		Title:       "Evergreen pinned idea",
		Pinned:      true,
		ExpiresAt:   base.Add(10 * 24 * time.Hour),
	})
	if err != nil {
		t.Fatalf("SaveInspiration(pinned): %v", err)
	}

	// Run retention at day 31:
	// - snapOld text scrubbed (profile_text_json='{}', recent_posts_json='[]', text_scrubbed_at set), numeric metrics preserved!
	// - snapMid untouched.
	// - expiredUnpinned deleted; expiredPinned survives!
	day31 := base.Add(31 * 24 * time.Hour)
	stats31, err := intel.PruneRetention(ctx, db.DB, day31)
	if err != nil {
		t.Fatalf("PruneRetention(day31): %v", err)
	}
	if stats31.SnapshotsScrubbed != 1 || stats31.SnapshotsDeleted != 0 || stats31.InspirationsDeleted != 1 {
		t.Fatalf("day31 stats = %+v, want {Scrubbed:1 Deleted:0 InspirationsDeleted:1}", stats31)
	}

	snaps31, err := st.ListSnapshots(ctx, "pr_1", wl.ID, time.Time{}, time.Time{})
	if err != nil || len(snaps31) != 2 {
		t.Fatalf("expected 2 snapshots at day31, got %d (err=%v)", len(snaps31), err)
	}
	if snaps31[0].ID != snapOld.ID {
		t.Fatalf("unexpected first snapshot: %+v", snaps31[0])
	}
	if snaps31[0].FollowersCount != 42000 || snaps31[0].Metrics.AvgLikes != 850 {
		t.Fatalf("numeric metrics must be preserved after day-30 scrub: %+v", snaps31[0])
	}
	if snaps31[0].ProfileText.Biography != "" || len(snaps31[0].RecentPosts) != 0 || snaps31[0].TextScrubbedAt.IsZero() {
		t.Fatalf("expected text scrubbed and text_scrubbed_at set, got %+v", snaps31[0])
	}
	if snaps31[1].ID != snapMid.ID || snaps31[1].ProfileText.Biography != "mid bio" {
		t.Fatalf("snapMid should remain unscrubbed at day31: %+v", snaps31[1])
	}

	if _, err := st.GetInspiration(ctx, "pr_1", expiredUnpinned.ID); err == nil {
		t.Fatal("expired non-pinned inspiration should have been deleted")
	}
	if _, err := st.GetInspiration(ctx, "pr_1", expiredPinned.ID); err != nil {
		t.Fatalf("pinned inspiration must survive retention pruning: %v", err)
	}

	// Run retention at day 91:
	// - snapOld (>90d) hard-deleted.
	// - snapMid (71d) scrubbed.
	day91 := base.Add(91 * 24 * time.Hour)
	stats91, err := intel.PruneRetention(ctx, db.DB, day91)
	if err != nil {
		t.Fatalf("PruneRetention(day91): %v", err)
	}
	if stats91.SnapshotsDeleted != 1 || stats91.SnapshotsScrubbed != 1 {
		t.Fatalf("day91 stats = %+v, want {Scrubbed:1 Deleted:1}", stats91)
	}

	snaps91, err := st.ListSnapshots(ctx, "pr_1", wl.ID, time.Time{}, time.Time{})
	if err != nil || len(snaps91) != 1 || snaps91[0].ID != snapMid.ID {
		t.Fatalf("expected only snapMid remaining at day91, got %+v (err=%v)", snaps91, err)
	}
}

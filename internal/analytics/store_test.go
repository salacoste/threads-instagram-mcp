package analytics_test

import (
	"context"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/analytics"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

func TestStore_InsertQueryAndPrincipalIsolation(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	st := analytics.NewStore(db.DB, clk, nil)

	const (
		principalA = "pr_alpha"
		principalB = "pr_beta"
		accountID  = "acc_1"
	)

	// Empty queries return nil / empty without error.
	latest, err := st.Latest(ctx, principalA, accountID, analytics.PlatformThreads)
	if err != nil {
		t.Fatalf("Latest(empty) = %v", err)
	}
	if latest != nil {
		t.Fatalf("Latest(empty) = %+v, want nil", latest)
	}

	t1 := testkit.T0
	t2 := testkit.T0.Add(24 * time.Hour)
	t3 := testkit.T0.Add(48 * time.Hour)

	snaps := []analytics.Snapshot{
		{
			ID:             "snap_a_1",
			PrincipalID:    principalA,
			AccountID:      accountID,
			Platform:       analytics.PlatformThreads,
			CapturedAt:     t1,
			FollowersCount: 1000,
			MediaCount:     20,
			PeriodMetrics:  map[string]int{"views": 5000, "likes": 300},
			MediaMetrics: []analytics.MediaMetric{
				{ID: "p1", Platform: analytics.PlatformThreads, MediaType: "TEXT", Views: 1000, Likes: 100, TotalInteractions: 100},
			},
		},
		{
			ID:             "snap_a_2",
			PrincipalID:    principalA,
			AccountID:      accountID,
			Platform:       analytics.PlatformThreads,
			CapturedAt:     t2,
			FollowersCount: 1120,
			MediaCount:     22,
			PeriodMetrics:  map[string]int{"views": 6400, "likes": 410},
			MediaMetrics: []analytics.MediaMetric{
				{ID: "p2", Platform: analytics.PlatformThreads, MediaType: "IMAGE", Views: 2000, Likes: 150, TotalInteractions: 150},
			},
		},
		{
			ID:             "snap_a_3",
			PrincipalID:    principalA,
			AccountID:      accountID,
			Platform:       analytics.PlatformThreads,
			CapturedAt:     t3,
			FollowersCount: 1250,
			MediaCount:     25,
			PeriodMetrics:  map[string]int{"views": 8000, "likes": 520},
		},
		// Same account_id & platform owned by a different principal — MUST be isolated.
		{
			ID:             "snap_b_1",
			PrincipalID:    principalB,
			AccountID:      accountID,
			Platform:       analytics.PlatformThreads,
			CapturedAt:     t3.Add(time.Hour),
			FollowersCount: 99999,
			MediaCount:     500,
			PeriodMetrics:  map[string]int{"views": 999999},
		},
		// Same principal & account_id on a different platform — MUST be isolated.
		{
			ID:             "snap_a_ig",
			PrincipalID:    principalA,
			AccountID:      accountID,
			Platform:       analytics.PlatformInstagram,
			CapturedAt:     t3.Add(2 * time.Hour),
			FollowersCount: 5555,
			MediaCount:     80,
		},
	}

	for _, sn := range snaps {
		if err := st.Insert(ctx, sn); err != nil {
			t.Fatalf("Insert(%s) = %v", sn.ID, err)
		}
	}

	// Latest returns t3 for principalA (never principalB's or Instagram's newer snapshot).
	gotLatest, err := st.Latest(ctx, principalA, accountID, analytics.PlatformThreads)
	if err != nil {
		t.Fatalf("Latest(A) = %v", err)
	}
	if gotLatest == nil || gotLatest.ID != "snap_a_3" || gotLatest.FollowersCount != 1250 {
		t.Fatalf("Latest(A) = %+v, want snap_a_3 with followers=1250", gotLatest)
	}

	// LatestBefore(t2 + 1h) returns snap_a_2 with hydrated PeriodMetrics and MediaMetrics.
	gotBefore, err := st.LatestBefore(ctx, principalA, accountID, analytics.PlatformThreads, t2.Add(time.Hour))
	if err != nil {
		t.Fatalf("LatestBefore = %v", err)
	}
	if gotBefore == nil || gotBefore.ID != "snap_a_2" {
		t.Fatalf("LatestBefore = %+v, want snap_a_2", gotBefore)
	}
	if gotBefore.PeriodMetrics["views"] != 6400 || len(gotBefore.MediaMetrics) != 1 || gotBefore.MediaMetrics[0].ID != "p2" {
		t.Fatalf("LatestBefore hydrated metrics mismatch: period=%+v media=%+v", gotBefore.PeriodMetrics, gotBefore.MediaMetrics)
	}

	// LatestBefore before earliest returns nil.
	gotNone, err := st.LatestBefore(ctx, principalA, accountID, analytics.PlatformThreads, t1.Add(-time.Second))
	if err != nil {
		t.Fatalf("LatestBefore(early) = %v", err)
	}
	if gotNone != nil {
		t.Fatalf("LatestBefore(early) = %+v, want nil", gotNone)
	}

	// ListRange returns ordered snapshots strictly inside [t1, t2] for principalA.
	gotRange, err := st.ListRange(ctx, principalA, accountID, analytics.PlatformThreads, t1, t2)
	if err != nil {
		t.Fatalf("ListRange = %v", err)
	}
	if len(gotRange) != 2 || gotRange[0].ID != "snap_a_1" || gotRange[1].ID != "snap_a_2" {
		t.Fatalf("ListRange = %+v, want [snap_a_1, snap_a_2]", gotRange)
	}

	// PrincipalB only sees its own snapshot.
	gotB, err := st.ListRange(ctx, principalB, accountID, analytics.PlatformThreads, time.Time{}, time.Time{})
	if err != nil {
		t.Fatalf("ListRange(B) = %v", err)
	}
	if len(gotB) != 1 || gotB[0].ID != "snap_b_1" || gotB[0].FollowersCount != 99999 {
		t.Fatalf("ListRange(B) = %+v, want [snap_b_1]", gotB)
	}
}

func TestStore_ValidationErrors(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)
	st := analytics.NewStore(db.DB, nil, nil)

	cases := []struct {
		name string
		snap analytics.Snapshot
	}{
		{name: "missing principal", snap: analytics.Snapshot{AccountID: "a1", Platform: analytics.PlatformThreads}},
		{name: "missing account", snap: analytics.Snapshot{PrincipalID: "p1", Platform: analytics.PlatformThreads}},
		{name: "invalid platform", snap: analytics.Snapshot{PrincipalID: "p1", AccountID: "a1", Platform: "tiktok"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := st.Insert(ctx, tc.snap)
			e, ok := errs.As(err)
			if !ok || e.Code != errs.CodeInvalidArgument {
				t.Fatalf("Insert(%s) err = %v, want invalid_argument", tc.name, err)
			}
		})
	}
}

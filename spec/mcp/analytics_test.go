package mcp_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/analytics"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

func TestMCP_Both_Analytics_SnapshotGrowthBestTimeMediaKitAndReadOnly(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era+"/snapshot-growth-besttime-mediakit", func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("post-with-thread"),
				withToolsets("ops", "insights", "threads.read", "ig.read", "ig.insights"),
			)
			thAcct := ts.seedAccount(
				"local",
				metafake.OneAccountID,
				metafake.OneAccountHandle,
				metafake.OneAccountToken,
				testkit.T0.Add(60*24*time.Hour),
				allThreadsScopes(),
			)

			// Seed an IG account with < 100 followers (privacy floor test for media kit).
			const smallIGID = "17841400000099999"
			const smallIGTok = "ig_tok_small_acct"
			ts.mf.SeedIGAccount(metafake.IGAccount{
				IGUserID:       smallIGID,
				Username:       "small_creator_ig",
				Name:           "Small Creator",
				AccountType:    "BUSINESS",
				Profile:        metafake.IGProfileUnified,
				Token:          smallIGTok,
				Scopes:         fullIGBusinessScopes(),
				FollowersCount: 42,
				Media:          2,
				MediaItems: []metafake.IGMedia{
					{
						ID:               "igm_small_1",
						MediaType:        "IMAGE",
						MediaProductType: "FEED",
						Caption:          "Small IG post",
						PublishedAt:      testkit.T0.Add(-48 * time.Hour).UTC(),
					},
				},
			})
			seedIGAccountDirect(t, ts,
				smallIGID,
				"small_creator_ig",
				domain.AuthUnified,
				smallIGTok,
				fullIGBusinessScopes(),
			)

			c := connect(t, ts, era, tpStdio)

			// 1. analytics_snapshot captures and persists a Threads snapshot.
			snapRes := c.call("analytics_snapshot", map[string]any{
				"platform":             "threads",
				"include_recent_media": 5,
			})
			if snapRes.IsError {
				t.Fatalf("analytics_snapshot isError: %+v", snapRes.StructuredContent)
			}
			snapBody := structured(t, snapRes)
			if snapBody["snapshot_id"] == "" || snapBody["platform"] != "threads" {
				t.Fatalf("analytics_snapshot body = %+v", snapBody)
			}

			// 2. Seed deterministic prior-window & current-window snapshots for growth_report (10% vs 2% engagement rate + period deltas).
			st := analytics.NewStore(ts.db.DB, ts.clk, ts.idg)
			ctx := context.Background()
			prevAt := testkit.T0.Add(-10 * 24 * time.Hour).UTC()
			startAt := testkit.T0.Add(-7 * 24 * time.Hour).UTC()
			endAt := testkit.T0.Add(-1 * time.Hour).UTC()

			if err := st.Insert(ctx, analytics.Snapshot{
				ID:             "snap_prev_1",
				PrincipalID:    "local",
				AccountID:      thAcct.ID,
				Platform:       "threads",
				CapturedAt:     prevAt,
				FollowersCount: 900,
				MediaCount:     8,
				PeriodMetrics:  map[string]int{"views": 1500, "likes": 30, "replies": 10},
			}); err != nil {
				t.Fatalf("Insert prev snapshot: %v", err)
			}
			if err := st.Insert(ctx, analytics.Snapshot{
				ID:             "snap_start_1",
				PrincipalID:    "local",
				AccountID:      thAcct.ID,
				Platform:       "threads",
				CapturedAt:     startAt,
				FollowersCount: 1000,
				MediaCount:     10,
				PeriodMetrics:  map[string]int{"views": 2000, "likes": 40, "replies": 10},
			}); err != nil {
				t.Fatalf("Insert start snapshot: %v", err)
			}
			if err := st.Insert(ctx, analytics.Snapshot{
				ID:             "snap_end_1",
				PrincipalID:    "local",
				AccountID:      thAcct.ID,
				Platform:       "threads",
				CapturedAt:     endAt,
				FollowersCount: 1250,
				MediaCount:     12,
				PeriodMetrics:  map[string]int{"views": 5000, "likes": 150, "replies": 50},
				MediaMetrics: []analytics.MediaMetric{
					{
						ID:        "post_low_2pct",
						Platform:  "threads",
						MediaType: "TEXT",
						Caption:   "Low engagement post",
						Timestamp: testkit.T0.Add(-4 * 24 * time.Hour).UTC(),
						Views:     1000,
						Likes:     15,
						Replies:   5, // 20 / 1000 = 2%
					},
					{
						ID:        "post_high_10pct",
						Platform:  "threads",
						MediaType: "IMAGE",
						Caption:   "High engagement post",
						Timestamp: testkit.T0.Add(-2 * 24 * time.Hour).UTC(),
						Views:     1000,
						Likes:     80,
						Replies:   20, // 100 / 1000 = 10%
					},
				},
			}); err != nil {
				t.Fatalf("Insert end snapshot: %v", err)
			}

			growthRes := c.call("analytics_growth_report", map[string]any{
				"platform":         "threads",
				"since":            startAt.Add(-time.Hour).Format(time.RFC3339),
				"until":            endAt.Add(time.Minute).Format(time.RFC3339),
				"include_markdown": true,
			})
			if growthRes.IsError {
				t.Fatalf("analytics_growth_report isError: %+v", growthRes.StructuredContent)
			}
			gBody := structured(t, growthRes)
			if gBody["snapshot_coverage"] != "full" {
				t.Errorf("snapshot_coverage = %v, want full", gBody["snapshot_coverage"])
			}
			if gBody["followers_delta"] != float64(350) {
				t.Errorf("followers_delta = %v, want 350", gBody["followers_delta"])
			}
			topPosts, _ := gBody["top_posts"].([]any)
			if len(topPosts) < 2 {
				t.Fatalf("top_posts len = %d, want >= 2", len(topPosts))
			}
			if topPosts[0].(map[string]any)["id"] != "post_high_10pct" {
				t.Errorf("top_posts[0].id = %v, want post_high_10pct (10%% vs 2%% ranking)", topPosts[0].(map[string]any)["id"])
			}

			// 3. analytics_best_time: IANA timezone + low confidence when n < 10.
			btRes := c.call("analytics_best_time", map[string]any{
				"platform": "threads",
				"timezone": "America/New_York",
			})
			if btRes.IsError {
				t.Fatalf("analytics_best_time isError: %+v", btRes.StructuredContent)
			}
			btBody := structured(t, btRes)
			if btBody["timezone"] != "America/New_York" {
				t.Errorf("timezone = %v, want America/New_York", btBody["timezone"])
			}
			slots, _ := btBody["slots"].([]any)
			if len(slots) == 0 {
				t.Fatalf("analytics_best_time returned 0 slots")
			}
			if slots[0].(map[string]any)["confidence"] != "low" {
				t.Errorf("slots[0].confidence = %v, want low when n < 10", slots[0].(map[string]any)["confidence"])
			}

			// 4. analytics_media_kit: combined Threads + IG, <100 follower privacy floor handled gracefully.
			mkRes := c.call("analytics_media_kit", map[string]any{
				"creator_name":         "Test Creator",
				"include_markdown":     true,
				"include_demographics": true,
			})
			if mkRes.IsError {
				t.Fatalf("analytics_media_kit isError: %+v", mkRes.StructuredContent)
			}
			mkBody := structured(t, mkRes)
			acctsOut, _ := mkBody["accounts"].([]any)
			if len(acctsOut) != 2 {
				t.Fatalf("media_kit accounts len = %d, want 2 (Threads + IG)", len(acctsOut))
			}
			sawIGPrivacyNote := false
			for _, raw := range acctsOut {
				a, _ := raw.(map[string]any)
				if a["platform"] == "instagram" {
					demo, _ := a["demographics"].(map[string]any)
					if note, _ := demo["privacy_floor_note"].(string); strings.TrimSpace(note) != "" {
						sawIGPrivacyNote = true
					}
				}
			}
			if !sawIGPrivacyNote {
				t.Errorf("expected non-empty demographics.privacy_floor_note for <100 follower IG account: %+v", acctsOut)
			}
			if md, _ := mkBody["markdown"].(string); !strings.Contains(md, "Test Creator") {
				t.Errorf("media_kit markdown missing creator_name: %q", md)
			}
		})

		t.Run(era+"/all-4-analytics-tools-work-under-readonly", func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withReadonly(),
				withMetafakeSeed("post-with-thread"),
				withToolsets("ops", "insights"),
			)
			ts.seedAccount(
				"local",
				metafake.OneAccountID,
				metafake.OneAccountHandle,
				metafake.OneAccountToken,
				testkit.T0.Add(60*24*time.Hour),
				allThreadsScopes(),
			)
			c := connect(t, ts, era, tpStdio)

			names := c.listNames()
			has := make(map[string]bool, len(names))
			for _, n := range names {
				has[n] = true
			}
			for _, toolName := range []string{
				"analytics_snapshot",
				"analytics_growth_report",
				"analytics_best_time",
				"analytics_media_kit",
			} {
				if !has[toolName] {
					t.Errorf("%s missing from tools/list under --readonly", toolName)
				}
			}

			for _, callSpec := range []struct {
				name string
				args map[string]any
			}{
				{"analytics_snapshot", map[string]any{"platform": "threads", "include_recent_media": 5}},
				{"analytics_growth_report", map[string]any{"platform": "threads"}},
				{"analytics_best_time", map[string]any{"platform": "threads", "timezone": "UTC"}},
				{"analytics_media_kit", map[string]any{"include_markdown": true}},
			} {
				res := c.call(callSpec.name, callSpec.args)
				if res.IsError {
					t.Errorf("%s under --readonly returned isError: %+v", callSpec.name, res.StructuredContent)
				}
			}
		})
	}
}

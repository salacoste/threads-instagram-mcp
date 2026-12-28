package mcp_test

import (
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

// T-17-04-3
// FR-114 AC1
func TestMCP_Both_IgGetInsights_Golden(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era+"/media-and-account-and-invalid", func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("ig-business-with-comments"),
				withToolsets("ops", "ig.insights"),
			)
			seedIGAccountDirect(t, ts,
				metafake.IGBusinessAccountID,
				metafake.IGUnifiedUsername,
				domain.AuthUnified,
				metafake.IGUnifiedToken,
				fullIGBusinessScopes(),
			)

			c := connect(t, ts, era, tpStdio)

			// 1. Media default insights.
			resMedia := c.call("ig_get_insights", map[string]any{"media_id": metafake.IGBusinessMediaID})
			if resMedia.IsError {
				t.Fatalf("ig_get_insights(media) isError: %+v", resMedia.StructuredContent)
			}
			assertGolden(t, "testdata/ig_get_insights/media_default.golden.json", normalize(t, resMedia.StructuredContent))

			insightsCalls := 0
			for _, call := range ts.mf.Inspect().Calls() {
				if call.Endpoint == metafake.EndpointIGInsights {
					insightsCalls++
				}
			}
			if insightsCalls != 1 {
				t.Errorf("ig_insights calls after media default = %d, want 1", insightsCalls)
			}

			// 2. Account weekly daily series (2026-11-24..2026-11-30).
			resAcct := c.call("ig_get_insights", map[string]any{
				"since": "2026-11-24",
				"until": "2026-11-30",
			})
			if resAcct.IsError {
				t.Fatalf("ig_get_insights(account) isError: %+v", resAcct.StructuredContent)
			}
			assertGolden(t, "testdata/ig_get_insights/account_week.golden.json", normalize(t, resAcct.StructuredContent))

			// 3. Retired metric impressions -> invalid_argument with zero additional Meta calls.
			callsBefore := len(ts.mf.Inspect().Calls())
			resBad := c.call("ig_get_insights", map[string]any{
				"media_id": metafake.IGBusinessMediaID,
				"metrics":  []string{"impressions"},
			})
			if !resBad.IsError {
				t.Fatalf("expected isError for retired metric impressions")
			}
			assertGolden(t, "testdata/ig_get_insights/invalid_metric.golden.json", normalize(t, resBad.StructuredContent))
			if callsAfter := len(ts.mf.Inspect().Calls()); callsAfter != callsBefore {
				t.Errorf("metafake calls grew from %d to %d on invalid metric, want 0 new calls", callsBefore, callsAfter)
			}
		})

		t.Run(era+"/missing-scope", func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("ig-business-no-insights-scope"),
				withToolsets("ops", "ig.insights"),
			)
			seedIGAccountDirect(t, ts,
				metafake.IGBusinessAccountID,
				metafake.IGUnifiedUsername,
				domain.AuthUnified,
				metafake.IGUnifiedToken,
				[]string{"instagram_basic", "instagram_content_publish", "instagram_manage_comments"},
			)

			c := connect(t, ts, era, tpStdio)
			res := c.call("ig_get_insights", map[string]any{"media_id": metafake.IGBusinessMediaID})
			if !res.IsError {
				t.Fatalf("expected isError for missing insights scope")
			}
			assertGolden(t, "testdata/ig_get_insights/missing_scope.golden.json", normalize(t, res.StructuredContent))
		})
	}
}

// T-17-04-4
// FR-114 AC1
func TestMCP_Both_IgGetInsights_ToolsetOff(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("ig-business-with-comments"),
				withToolsets("ops", "ig.read"),
			)
			c := connect(t, ts, era, tpStdio)

			for _, name := range c.listNames() {
				if name == "ig_get_insights" {
					t.Errorf("ig_get_insights present in tools/list when ig.insights is disabled")
				}
			}

			res := c.call("ig_get_insights", map[string]any{"media_id": metafake.IGBusinessMediaID})
			if !res.IsError {
				t.Fatalf("expected isError when ig.insights toolset is off")
			}
			errObj, _ := structured(t, res)["error"].(map[string]any)
			if errObj["kind"] != "tool_disabled" {
				t.Errorf("error.kind = %v, want tool_disabled", errObj["kind"])
			}
		})
	}
}

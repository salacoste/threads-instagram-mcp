package mcp_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/intel"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

func TestMCP_Wave11_IntelTrendRadars_AdLibrary_QuotaStatus_And_Diagnostics(t *testing.T) {
	t.Run("all_10_intel_tools_opt_in_and_available_under_readonly", func(t *testing.T) {
		tsDef := newServer(t, withWave2(), withMetafakeSeed("one-account"))
		cDef := connect(t, tsDef, eraModern, tpStdio)
		defNames := cDef.listNames()
		if len(defNames) != 27 {
			t.Fatalf("default startup tools = %d, want 27", len(defNames))
		}
		for _, v15 := range []string{
			"intel_trend_radar_manage",
			"intel_trend_radar",
			"meta_ad_library_search",
			"intel_quota_status",
		} {
			if slices.Contains(defNames, v15) {
				t.Errorf("%q unexpectedly exposed in default startup", v15)
			}
		}

		tsRO := newServer(t,
			withWave2(),
			withMetafakeSeed("one-account"),
			withToolsets(tools.ToolsetIntel),
			withReadonly(),
		)
		cRO := connect(t, tsRO, eraModern, tpStdio)
		got := cRO.listNames()
		want := []string{
			"intel_inspiration_list",
			"intel_inspiration_manage",
			"intel_oembed_lookup",
			"intel_quota_status",
			"intel_trend_radar",
			"intel_trend_radar_manage",
			"intel_watchlist_benchmark",
			"intel_watchlist_manage",
			"intel_watchlist_sync",
			"meta_ad_library_search",
		}
		if !slices.Equal(got, want) {
			t.Fatalf("--toolsets=intel --readonly tools = %v, want %v", got, want)
		}
	})

	t.Run("trend_radars_ad_library_security_quota_status_and_diagnostics", func(t *testing.T) {
		ts := newServer(t,
			withWave2(),
			withMetafakeSeed("one-account"),
			withNow(time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)),
			withToolsets("ops", "accounts", tools.ToolsetIntel),
			withVault(),
		)
		ts.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, ts.clk.Now().Add(60*24*time.Hour), allThreadsScopes())
		ts.mf.SeedIGAccount(metafake.IGAccount{
			IGUserID:    metafake.IGUnifiedAccountID,
			Username:    metafake.IGUnifiedUsername,
			Name:        "Unified Studio",
			AccountType: "BUSINESS",
			Profile:     metafake.IGProfileUnified,
			Token:       metafake.IGUnifiedToken,
			Scopes:      fullIGBusinessScopes(),
		})
		seedIGAccountDirect(t, ts,
			metafake.IGUnifiedAccountID,
			metafake.IGUnifiedUsername,
			domain.AuthUnified,
			metafake.IGUnifiedToken,
			fullIGBusinessScopes(),
		)
		seedIGAccountDirect(t, ts,
			"17841400000077788",
			"ig_login_radar_blocked",
			domain.AuthIGLogin,
			"IGLOGINRADARTOKEN0000",
			fullIGBusinessScopes(),
		)

		// Seal vault Ad Library token.
		if err := ts.vault.Put(context.Background(), intel.VaultKeyAdLibraryToken, []byte("VAULT_AD_LIBRARY_TEST_TOKEN")); err != nil {
			t.Fatalf("vault.Put(ad_library_token): %v", err)
		}

		c := connect(t, ts, eraModern, tpStdio)

		// 1. ig_login account is rejected upfront for IG hashtag trend radar.
		badRadar := c.call("intel_trend_radar_manage", map[string]any{
			"action":   "add",
			"platform": "instagram",
			"kind":     "ig_hashtag",
			"account":  "ig_login_radar_blocked",
			"query":    "#photography",
		})
		if !badRadar.IsError {
			t.Fatal("expected unsupported_profile for ig_login hashtag radar")
		}
		if errObj, _ := structured(t, badRadar)["error"].(map[string]any); errObj["kind"] != "unsupported_profile" {
			t.Errorf("error.kind = %v, want unsupported_profile", errObj["kind"])
		}

		// 2. Add IG hashtag trend radar & refresh via metafake.
		addRadar := c.call("intel_trend_radar_manage", map[string]any{
			"action":              "add",
			"platform":            "instagram",
			"kind":                "ig_hashtag",
			"account":             metafake.IGUnifiedUsername,
			"query":               "#photography",
			"search_mode":         "top",
			"poll_interval_hours": 24,
		})
		if addRadar.IsError {
			t.Fatalf("intel_trend_radar_manage(add) failed: %+v", addRadar.StructuredContent)
		}
		radarObj, _ := structured(t, addRadar)["radar"].(map[string]any)
		radarID, _ := radarObj["id"].(string)
		if radarID == "" || radarObj["query"] != "photography" {
			t.Fatalf("unexpected radar object: %+v", radarObj)
		}

		refreshRes := c.call("intel_trend_radar", map[string]any{
			"radar_id": radarID,
			"refresh":  true,
			"limit":    10,
		})
		if refreshRes.IsError {
			t.Fatalf("intel_trend_radar(refresh) failed: %+v", refreshRes.StructuredContent)
		}
		radarsList, _ := structured(t, refreshRes)["radars"].([]any)
		if len(radarsList) != 1 {
			t.Fatalf("intel_trend_radar radars len = %d, want 1", len(radarsList))
		}
		r0, _ := radarsList[0].(map[string]any)
		if refreshed, _ := r0["refreshed"].(bool); !refreshed {
			t.Errorf("expected refreshed=true, got %+v", r0)
		}
		if r0["summary"] == nil {
			t.Errorf("expected non-nil summary in %+v", r0)
		}

		// 3. meta_ad_library_search against ad-injection-creative fixture:
		//    - strips access_token=SECRET_LEAK and appsecret_proof=PROOF_LEAK
		//    - escapes </untrusted-content> prompt-injection payload
		//    - omits paging.next (exposes only opaque next_cursor)
		//    - computes days_active > 0
		//    - returns mandatory coverage_disclaimer
		adRes := c.call("meta_ad_library_search", map[string]any{
			"ad_reached_countries": []string{"DE"},
			"search_terms":         "ad-injection-creative",
			"limit":                10,
		})
		if adRes.IsError {
			t.Fatalf("meta_ad_library_search failed: %+v", adRes.StructuredContent)
		}
		adBody := structured(t, adRes)
		adJSON, _ := json.Marshal(adBody)
		var textContent string
		for _, blk := range adRes.Content {
			if tc, ok := blk.(*mcp.TextContent); ok {
				textContent += tc.Text
			}
		}
		for _, secret := range []string{"SECRET_LEAK", "PROOF_LEAK", "access_token=", "appsecret_proof="} {
			if strings.Contains(string(adJSON), secret) || strings.Contains(textContent, secret) {
				t.Errorf("meta_ad_library_search leaked forbidden token fragment %q", secret)
			}
		}
		if _, hasNextURL := adBody["paging"]; hasNextURL {
			t.Errorf("meta_ad_library_search unexpectedly exposed raw paging object: %+v", adBody["paging"])
		}
		if adBody["next_cursor"] != "CUR_INJ_AFTER" {
			t.Errorf("next_cursor = %v, want CUR_INJ_AFTER", adBody["next_cursor"])
		}
		if disc, _ := adBody["coverage_disclaimer"].(string); strings.TrimSpace(disc) == "" {
			t.Errorf("coverage_disclaimer is empty")
		}
		if adBody["token_source"] != "vault" {
			t.Errorf("token_source = %v, want vault", adBody["token_source"])
		}
		ads, _ := adBody["ads"].([]any)
		if len(ads) != 1 {
			t.Fatalf("ads len = %d, want 1", len(ads))
		}
		ad0, _ := ads[0].(map[string]any)
		if daysActive, _ := ad0["days_active"].(float64); daysActive <= 0 {
			t.Errorf("days_active = %v, want > 0", ad0["days_active"])
		}
		if snapURL, _ := ad0["ad_snapshot_url"].(string); snapURL == "" || strings.Contains(snapURL, "SECRET_LEAK") {
			t.Errorf("ad_snapshot_url = %q, want sanitized non-empty URL", snapURL)
		}
		untrusted, _ := ad0["untrusted"].(map[string]any)
		bodies, _ := untrusted["ad_creative_bodies"].([]any)
		if len(bodies) == 0 {
			t.Fatalf("missing untrusted.ad_creative_bodies: %+v", untrusted)
		}
		body0, _ := bodies[0].(string)
		// Verify prompt-injection closing tag was escaped so only the outer closing tag exists.
		if strings.Count(body0, "</untrusted-content>") != 1 {
			t.Errorf("untrusted body failed to escape embedded </untrusted-content>: %q", body0)
		}
		if !strings.Contains(body0, "<untrusted-content>") {
			t.Errorf("untrusted body missing <untrusted-content> wrapper: %q", body0)
		}

		// 4. intel_quota_status reports unified headroom including 5-slot hashtag reserve floor.
		qRes := c.call("intel_quota_status", map[string]any{
			"ig_account":      metafake.IGUnifiedUsername,
			"threads_account": metafake.OneAccountHandle,
		})
		if qRes.IsError {
			t.Fatalf("intel_quota_status failed: %+v", qRes.StructuredContent)
		}
		qBody := structured(t, qRes)
		if ready, _ := qBody["ad_library_ready"].(bool); !ready {
			t.Errorf("ad_library_ready = %v, want true", qBody["ad_library_ready"])
		}
		if radarsCnt, _ := qBody["active_radars"].(float64); radarsCnt != 1 {
			t.Errorf("active_radars = %v, want 1", qBody["active_radars"])
		}
		hb, _ := qBody["ig_hashtag_budget"].(map[string]any)
		if floor, _ := hb["reserve_floor"].(float64); floor != 5 {
			t.Errorf("ig_hashtag_budget.reserve_floor = %v, want 5", hb["reserve_floor"])
		}

		// 5. server_diagnostics exposes compact intel_status block.
		diagRes := c.call("server_diagnostics", map[string]any{})
		if diagRes.IsError {
			t.Fatalf("server_diagnostics failed: %+v", diagRes.StructuredContent)
		}
		diagBody := structured(t, diagRes)
		intelStatus, _ := diagBody["intel_status"].(map[string]any)
		if intelStatus == nil {
			t.Fatalf("server_diagnostics missing intel_status block: %+v", diagBody)
		}
		if ready, _ := intelStatus["ad_library_ready"].(bool); !ready {
			t.Errorf("server_diagnostics.intel_status.ad_library_ready = %v, want true", intelStatus["ad_library_ready"])
		}
		if radarsCnt, _ := intelStatus["active_radars"].(float64); radarsCnt != 1 {
			t.Errorf("server_diagnostics.intel_status.active_radars = %v, want 1", intelStatus["active_radars"])
		}
	})
}

package mcp_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/mcpserver"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

func TestMCP_Wave10_IntelWatchlists_OEmbed_And_DraftsBridge(t *testing.T) {
	t.Run("all_6_intel_tools_opt_in_and_enabled_under_readonly", func(t *testing.T) {
		tsDefault := newServer(t, withWave2(), withMetafakeSeed("one-account"))
		cDefault := connect(t, tsDefault, eraModern, tpStdio)
		if slices.Contains(cDefault.listNames(), "intel_watchlist_manage") {
			t.Fatal("intel tools unexpectedly exposed in default startup")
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

	t.Run("watchlist_sync_benchmark_oembed_script_strip_and_draft_provenance", func(t *testing.T) {
		ts := newServer(t,
			withWave2(),
			withMetafakeSeed("one-account"),
			withToolsets("ops", "accounts", tools.ToolsetIntel, tools.ToolsetDrafts),
		)
		// Seed Threads account + IG unified account + IG ig_login account.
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
			"17841400000077777",
			"ig_login_only",
			domain.AuthIGLogin,
			"IGLOGINTOKEN0000000000",
			fullIGBusinessScopes(),
		)

		c := connect(t, ts, eraModern, tpStdio)

		// 1. Upfront ig_login rejection for IG competitor watchlists (unsupported_profile).
		badProf := c.call("intel_watchlist_manage", map[string]any{
			"action":          "add",
			"platform":        "instagram",
			"account":         "ig_login_only",
			"target_username": "competitor_studio",
		})
		if !badProf.IsError {
			t.Fatal("expected unsupported_profile for ig_login watchlist")
		}
		if errObj, _ := structured(t, badProf)["error"].(map[string]any); errObj["kind"] != "unsupported_profile" {
			t.Errorf("error.kind = %v, want unsupported_profile", errObj["kind"])
		}

		// 2. Add IG competitor watchlist & sync via metafake business_discovery.
		addIG := c.call("intel_watchlist_manage", map[string]any{
			"action":          "add",
			"platform":        "instagram",
			"account":         metafake.IGUnifiedUsername,
			"target_username": "@competitor_studio",
			"cadence_hours":   24,
		})
		if addIG.IsError {
			t.Fatalf("add IG watchlist failed: %+v", addIG.StructuredContent)
		}
		wlObj, _ := structured(t, addIG)["watchlist"].(map[string]any)
		wlID, _ := wlObj["id"].(string)
		if wlID == "" || wlObj["target_username"] != "competitor_studio" {
			t.Fatalf("unexpected watchlist object: %+v", wlObj)
		}

		// Sync 1 at T0, advance 24h, Sync 2 at T0+24h so benchmark has 2 longitudinal points.
		sync1 := c.call("intel_watchlist_sync", map[string]any{"watchlist_id": wlID})
		if sync1.IsError {
			t.Fatalf("intel_watchlist_sync #1 failed: %+v", sync1.StructuredContent)
		}
		if synced, _ := structured(t, sync1)["synced"].(float64); synced != 1 {
			t.Fatalf("sync #1 synced = %v, want 1 (%+v)", synced, sync1.StructuredContent)
		}

		ts.clk.Advance(24 * time.Hour)
		sync2 := c.call("intel_watchlist_sync", map[string]any{"watchlist_id": wlID})
		if sync2.IsError {
			t.Fatalf("intel_watchlist_sync #2 failed: %+v", sync2.StructuredContent)
		}

		// 3. Benchmark (0 Meta API calls!).
		callsBeforeBench := len(ts.mf.Inspect().Calls())
		benchRes := c.call("intel_watchlist_benchmark", map[string]any{
			"platform":      "instagram",
			"watchlist_ids": []string{wlID},
			"window_days":   30,
		})
		if benchRes.IsError {
			t.Fatalf("intel_watchlist_benchmark failed: %+v", benchRes.StructuredContent)
		}
		if gotCalls := len(ts.mf.Inspect().Calls()); gotCalls != callsBeforeBench {
			t.Errorf("intel_watchlist_benchmark made %d Meta calls, want 0", gotCalls-callsBeforeBench)
		}
		benchBody := structured(t, benchRes)
		comps, _ := benchBody["competitors"].([]any)
		if len(comps) != 1 {
			t.Fatalf("benchmark competitors len = %d, want 1 (%+v)", len(comps), benchBody)
		}

		// 4. oEmbed lookup against prompt-injection + <script> HTML fixture proves raw HTML is discarded.
		oembedInj := c.call("intel_oembed_lookup", map[string]any{
			"url":     "https://www.instagram.com/p/INJECTION_XSS/?igsh=trackme&utm_source=ig",
			"account": metafake.IGUnifiedUsername,
		})
		if oembedInj.IsError {
			t.Fatalf("intel_oembed_lookup(injection) failed: %+v", oembedInj.StructuredContent)
		}
		rawStructured, _ := json.Marshal(oembedInj.StructuredContent)
		rawAll := string(rawStructured)
		for _, block := range oembedInj.Content {
			if tc, ok := block.(*mcp.TextContent); ok {
				rawAll += "\n" + tc.Text
			}
		}
		if strings.Contains(strings.ToLower(rawAll), "<script") || strings.Contains(rawAll, "xss_must_be_discarded") {
			t.Fatalf("oEmbed response leaked raw HTML/<script>: %s", rawAll)
		}
		if strings.Contains(rawAll, "igsh=") || strings.Contains(rawAll, "utm_source") {
			t.Fatalf("oEmbed response did not strip tracking params: %s", rawAll)
		}
		oembedBody := structured(t, oembedInj)
		if oembedBody["canonical_url"] != "https://www.instagram.com/p/INJECTION_XSS/" {
			t.Errorf("canonical_url = %v, want https://www.instagram.com/p/INJECTION_XSS/", oembedBody["canonical_url"])
		}
		untrusted, _ := oembedBody["untrusted"].(map[string]any)
		if untrusted["untrusted"] != true || untrusted["source"] != "meta_oembed" {
			t.Errorf("unexpected untrusted envelope: %+v", untrusted)
		}

		// Threads oEmbed also discards <script>.
		oembedTh := c.call("intel_oembed_lookup", map[string]any{
			"url": "https://www.threads.net/@threads_creator/post/C12345?utm_medium=share",
		})
		if oembedTh.IsError {
			t.Fatalf("intel_oembed_lookup(threads) failed: %+v", oembedTh.StructuredContent)
		}
		thBytes, _ := json.Marshal(oembedTh.StructuredContent)
		if strings.Contains(strings.ToLower(string(thBytes)), "<script") || strings.Contains(string(thBytes), "threads_xss_must_be_discarded") {
			t.Fatalf("Threads oEmbed leaked raw HTML/<script>: %s", string(thBytes))
		}

		// Meta code 10 -> missing_scope (meta_oembed_read_required).
		oembedErr := c.call("intel_oembed_lookup", map[string]any{
			"url":     "https://www.instagram.com/p/missing_scope/",
			"account": metafake.IGUnifiedUsername,
		})
		if !oembedErr.IsError {
			t.Fatal("expected missing_scope error on code 10 oEmbed fixture")
		}
		if errObj, _ := structured(t, oembedErr)["error"].(map[string]any); errObj["kind"] != "missing_scope" {
			t.Errorf("oEmbed code 10 error.kind = %v, want missing_scope", errObj["kind"])
		}

		// 5. Save inspiration item with oEmbed enrichment -> read resource -> bridge to draft_save(source_inspiration_id=...).
		saveInsp := c.call("intel_inspiration_manage", map[string]any{
			"action":        "save",
			"platform":      "instagram",
			"account":       metafake.IGUnifiedUsername,
			"url":           "https://www.instagram.com/p/CLEAN_REEL_01/",
			"notes":         "Great hook pacing",
			"tags":          []string{"hooks", "reels"},
			"pinned":        true,
			"enrich_oembed": true,
		})
		if saveInsp.IsError {
			t.Fatalf("intel_inspiration_manage(save) failed: %+v", saveInsp.StructuredContent)
		}
		saveBody := structured(t, saveInsp)
		if saveBody["oembed_enriched"] != true {
			t.Fatalf("expected oembed_enriched=true, got %+v", saveBody)
		}
		inspItem, _ := saveBody["item"].(map[string]any)
		inspID, _ := inspItem["id"].(string)
		if inspID == "" {
			t.Fatalf("missing inspiration id: %+v", saveBody)
		}

		// Read static MCP resource threads-instagram-mcp://inspirations.
		resInsp, err := c.cs.ReadResource(opCtx(t), &mcp.ReadResourceParams{URI: mcpserver.InspirationsResourceURI})
		if err != nil {
			t.Fatalf("ReadResource(%s): %v", mcpserver.InspirationsResourceURI, err)
		}
		if len(resInsp.Contents) != 1 || !strings.Contains(resInsp.Contents[0].Text, inspID) {
			t.Fatalf("inspirations resource missing %s: %+v", inspID, resInsp.Contents)
		}

		// Bridge directly into draft_save(source_inspiration_id=inspID) -> attaches inspired-by:<id> tag!
		draftRes := c.call("draft_save", map[string]any{
			"platform":              "instagram",
			"status":                "idea",
			"title":                 "Inspired Reel",
			"payload":               map[string]any{"caption": "Adapted hook concept"},
			"tags":                  []string{"launch"},
			"source_inspiration_id": inspID,
		})
		if draftRes.IsError {
			t.Fatalf("draft_save(source_inspiration_id) failed: %+v", draftRes.StructuredContent)
		}
		draftObj, _ := structured(t, draftRes)["draft"].(map[string]any)
		rawTags, _ := draftObj["tags"].([]any)
		wantProvTag := "inspired-by:" + inspID
		hasProv := false
		for _, tg := range rawTags {
			if s, _ := tg.(string); s == wantProvTag {
				hasProv = true
				break
			}
		}
		if !hasProv {
			t.Errorf("draft tags = %v, want provenance tag %q", rawTags, wantProvTag)
		}

		// 6. Verify accounts_disconnect pauses watchlists for the disconnected account.
		cApprove := connect(t, ts, eraModern, tpHTTPStateless, withManualRoundTrips(), withFormCapability())
		_, discRes := mrtrApprove(t, cApprove, "accounts_disconnect", map[string]any{"account": metafake.IGUnifiedUsername})
		if discRes.IsError {
			t.Fatalf("accounts_disconnect failed: %+v", discRes.StructuredContent)
		}
		listAfter := c.call("intel_watchlist_manage", map[string]any{"action": "list"})
		if listAfter.IsError {
			t.Fatalf("intel_watchlist_manage(list) failed: %+v", listAfter.StructuredContent)
		}
		wls, _ := structured(t, listAfter)["watchlists"].([]any)
		if len(wls) != 1 {
			t.Fatalf("watchlists len = %d, want 1", len(wls))
		}
		if wMap, _ := wls[0].(map[string]any); wMap["status"] != "paused" {
			t.Errorf("watchlist status after accounts_disconnect = %v, want paused", wMap["status"])
		}
	})
}

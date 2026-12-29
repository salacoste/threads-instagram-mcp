package mcp_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/mcpserver"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

func TestMCP_Wave9_IGDMSetProfile_And_RichDMSend(t *testing.T) {
	t.Run("ig_dm_set_profile_disabled_without_flag", func(t *testing.T) {
		ts := newServer(t,
			withWave2(),
			withMetafakeSeed("ig-dm-user-wrote-1h-ago"),
			withToolsets("ops", "ig.read", "ig.write"),
		)
		seedIGAccountDirect(t, ts,
			metafake.IGBusinessAccountID,
			metafake.IGUnifiedUsername,
			domain.AuthUnified,
			metafake.IGUnifiedToken,
			fullIGMessagingScopes(),
		)

		c := connect(t, ts, eraModern, tpStdio)
		if slices.Contains(c.listNames(), "ig_dm_set_profile") {
			t.Fatal("ig_dm_set_profile unexpectedly listed without --enable-ig-dm")
		}
		res := c.call("ig_dm_set_profile", map[string]any{
			"ice_breakers": []map[string]any{
				{"question": "Pricing?", "payload": "PRICING"},
			},
		})
		if !res.IsError {
			t.Fatal("ig_dm_set_profile succeeded without --enable-ig-dm")
		}
		errObj, _ := structured(t, res)["error"].(map[string]any)
		if errObj["kind"] != "tool_disabled" {
			t.Errorf("error.kind = %v, want tool_disabled", errObj["kind"])
		}
	})

	t.Run("ig_dm_set_profile_limits_dry_run_mrtr_and_elicitation_clear", func(t *testing.T) {
		ts := newServer(t,
			withWave2(),
			withMetafakeSeed("ig-dm-user-wrote-1h-ago"),
			withToolsets("ops"),
			withEnableIGDM(),
		)
		seedIGAccountDirect(t, ts,
			metafake.IGBusinessAccountID,
			metafake.IGUnifiedUsername,
			domain.AuthUnified,
			metafake.IGUnifiedToken,
			fullIGMessagingScopes(),
		)

		c := connect(t, ts, eraModern, tpHTTPStateless, withManualRoundTrips(), withFormCapability())
		if !slices.Contains(c.listNames(), "ig_dm_set_profile") {
			t.Fatal("ig_dm_set_profile missing from tools/list with --enable-ig-dm")
		}

		// 1. Limit validation: 5 ice breakers rejected before confirmation with 0 Meta calls.
		badRes := c.call("ig_dm_set_profile", map[string]any{
			"ice_breakers": []map[string]any{
				{"question": "Q1", "payload": "P1"},
				{"question": "Q2", "payload": "P2"},
				{"question": "Q3", "payload": "P3"},
				{"question": "Q4", "payload": "P4"},
				{"question": "Q5", "payload": "P5"},
			},
		})
		if !badRes.IsError {
			t.Fatal("expected invalid_argument for 5 ice_breakers")
		}
		if errObj, _ := structured(t, badRes)["error"].(map[string]any); errObj["kind"] != "invalid_argument" {
			t.Errorf("error.kind = %v, want invalid_argument", errObj["kind"])
		}
		if calls := ts.mf.Inspect().Calls(); len(calls) != 0 {
			t.Fatalf("metafake saw %d calls on limit validation error, want 0", len(calls))
		}

		// 2. dry_run returns DRY_RUN with planned messenger_profile call and 0 Meta calls.
		dryRes := c.call("ig_dm_set_profile", map[string]any{
			"ice_breakers": []map[string]any{
				{"question": "Hours?", "payload": "HOURS"},
			},
			"persistent_menu": []map[string]any{
				{"type": "postback", "title": "Support", "payload": "SUPPORT"},
				{"type": "web_url", "title": "Website", "url": "https://example.com"},
			},
			"dry_run": true,
		})
		if dryRes.IsError {
			t.Fatalf("dry_run failed: %+v", dryRes.StructuredContent)
		}
		dryBody := structured(t, dryRes)
		if dryBody["phase"] != "DRY_RUN" {
			t.Errorf("dry_run phase = %v, want DRY_RUN", dryBody["phase"])
		}
		if calls := ts.mf.Inspect().Calls(); len(calls) != 0 {
			t.Fatalf("metafake saw %d calls on dry_run, want 0", len(calls))
		}

		// 3. MRTR reject -> CANCELLED, 0 Meta calls.
		_, rejRes := mrtrReject(t, c, "ig_dm_set_profile", map[string]any{
			"ice_breakers": []map[string]any{{"question": "Reject me?", "payload": "NO"}},
		})
		if rejRes.IsError || structured(t, rejRes)["phase"] != "CANCELLED" {
			t.Fatalf("reject result = isError:%v body:%+v, want CANCELLED", rejRes.IsError, rejRes.StructuredContent)
		}
		if calls := ts.mf.Inspect().Calls(); len(calls) != 0 {
			t.Fatalf("metafake saw %d calls after reject, want 0", len(calls))
		}

		// 4. MRTR approve -> PUBLISHED and persists ice_breakers + persistent_menu in metafake.
		_, appRes := mrtrApprove(t, c, "ig_dm_set_profile", map[string]any{
			"ice_breakers": []map[string]any{
				{"question": "Hours?", "payload": "HOURS"},
				{"question": "Pricing?", "payload": "PRICING"},
			},
			"persistent_menu": []map[string]any{
				{"type": "postback", "title": "Support", "payload": "SUPPORT"},
				{"type": "web_url", "title": "Docs", "url": "https://docs.example.com"},
			},
		})
		if appRes.IsError {
			t.Fatalf("mrtrApprove(ig_dm_set_profile) failed: %+v", appRes.StructuredContent)
		}
		appBody := structured(t, appRes)
		if appBody["phase"] != "PUBLISHED" || appBody["confirm_channel"] != "mrtr" {
			t.Fatalf("unexpected approve body: %+v", appBody)
		}
		prof := ts.mf.Inspect().IGMessengerProfile(metafake.IGBusinessAccountID)
		if len(prof.IceBreakers) != 2 || len(prof.PersistentMenu) != 2 {
			t.Fatalf("persisted messenger_profile = %+v, want 2 ice_breakers and 2 menu items", prof)
		}

		// 5. Legacy elicitation approve with clear=["ice_breakers"] deletes ice_breakers only.
		legacyConn := connect(t, ts, eraLegacy, tpHTTPStateful, elicitationApproveOpt())
		clearRes := legacyConn.call("ig_dm_set_profile", map[string]any{
			"clear": []string{"ice_breakers"},
		})
		if clearRes.IsError {
			t.Fatalf("legacy elicitation clear failed: %+v", clearRes.StructuredContent)
		}
		if structured(t, clearRes)["phase"] != "PUBLISHED" || structured(t, clearRes)["confirm_channel"] != "elicitation" {
			t.Fatalf("unexpected clear body: %+v", clearRes.StructuredContent)
		}
		profAfter := ts.mf.Inspect().IGMessengerProfile(metafake.IGBusinessAccountID)
		if len(profAfter.IceBreakers) != 0 || len(profAfter.PersistentMenu) != 2 {
			t.Fatalf("messenger_profile after clear = %+v, want 0 ice_breakers and 2 menu items", profAfter)
		}
	})

	t.Run("rich_ig_dm_send_quick_replies_and_ssrf_block_before_confirmation", func(t *testing.T) {
		ts := newServer(t,
			withWave2(),
			withMetafakeSeed("ig-dm-user-wrote-1h-ago"),
			withToolsets("ops"),
			withEnableIGDM(),
		)
		seedIGAccountDirect(t, ts,
			metafake.IGBusinessAccountID,
			metafake.IGUnifiedUsername,
			domain.AuthUnified,
			metafake.IGUnifiedToken,
			fullIGMessagingScopes(),
		)

		c := connect(t, ts, eraModern, tpHTTPStateless, withManualRoundTrips(), withFormCapability())

		// 1. SSRF guard blocks private/loopback/metadata IPs BEFORE confirmation (0 prompts, 0 Meta calls).
		for _, blockedURL := range []string{
			"https://127.0.0.1/internal.jpg",
			"https://169.254.169.254/latest/meta-data/",
			"https://10.0.0.5/private.png",
		} {
			ssrfRes := c.call("ig_dm_send", map[string]any{
				"recipient_igsid": metafake.IGDMUserID,
				"media_attachment": map[string]any{
					"type": "image",
					"url":  blockedURL,
				},
			})
			if !ssrfRes.IsError {
				t.Fatalf("expected SSRF block for %q, got success: %+v", blockedURL, ssrfRes.StructuredContent)
			}
			errObj, _ := structured(t, ssrfRes)["error"].(map[string]any)
			if errObj["kind"] != "policy_violation" {
				t.Errorf("SSRF(%s) error.kind = %v, want policy_violation", blockedURL, errObj["kind"])
			}
			if details, _ := errObj["details"].(map[string]any); details["reason"] != "ssrf_blocked" {
				t.Errorf("SSRF(%s) details.reason = %v, want ssrf_blocked", blockedURL, details["reason"])
			}
		}
		if calls := ts.mf.Inspect().Calls(); len(calls) != 0 {
			t.Fatalf("metafake saw %d calls on SSRF-blocked DM, want 0", len(calls))
		}

		// 2. Rich DM with quick_replies + reply_to_mid succeeds via MRTR confirmation.
		formReq, sendRes := mrtrApprove(t, c, "ig_dm_send", map[string]any{
			"recipient_igsid": metafake.IGDMUserID,
			"text":            "Choose an option:",
			"reply_to_mid":    "mid_seed_0001",
			"quick_replies": []map[string]any{
				{"title": "Pricing", "payload": "QR_PRICING"},
				{"title": "Book Demo", "payload": "QR_DEMO"},
			},
		})
		if sendRes.IsError {
			t.Fatalf("rich ig_dm_send failed: %+v", sendRes.StructuredContent)
		}
		if !strings.Contains(formReq.Message, "QR_PRICING") || !strings.Contains(formReq.Message, "mid_seed_0001") {
			t.Errorf("rich DM preview missing quick_replies or reply_to_mid:\n%s", formReq.Message)
		}
		body := structured(t, sendRes)
		if body["phase"] != "PUBLISHED" {
			t.Fatalf("rich ig_dm_send phase = %v, want PUBLISHED", body["phase"])
		}
		if msgID, _ := body["message_id"].(string); msgID == "" {
			t.Errorf("rich ig_dm_send returned empty message_id")
		}
	})
}

func TestMCP_Wave9_IGAutoDM_DoubleOptIn(t *testing.T) {
	t.Run("hidden_unless_both_flags_set", func(t *testing.T) {
		cases := []struct {
			name string
			opts []serverOpt
		}{
			{
				name: "neither_flag",
				opts: []serverOpt{withWave2(), withToolsets("ops", "ig.read", "ig.write")},
			},
			{
				name: "only_enable_ig_dm",
				opts: []serverOpt{withWave2(), withToolsets("ops"), withEnableIGDM()},
			},
			{
				name: "only_enable_ig_autodm",
				opts: []serverOpt{withWave2(), withToolsets("ops"), withEnableIGAutoDM()},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				ts := newServer(t, tc.opts...)
				c := connect(t, ts, eraModern, tpStdio)
				names := c.listNames()
				for _, hidden := range []string{"ig_autodm_rule_set", "ig_autodm_rule_list"} {
					if slices.Contains(names, hidden) {
						t.Errorf("%s: tools/list unexpectedly includes %q", tc.name, hidden)
					}
					res := c.call(hidden, map[string]any{})
					if !res.IsError {
						t.Errorf("%s: calling %q succeeded, want tool_disabled", tc.name, hidden)
					}
					errObj, _ := structured(t, res)["error"].(map[string]any)
					if errObj["kind"] != "tool_disabled" {
						t.Errorf("%s: %s error.kind = %v, want tool_disabled", tc.name, hidden, errObj["kind"])
					}
				}
				if tc.name == "only_enable_ig_autodm" {
					if !strings.Contains(ts.stderr.String(), "--enable-ig-dm") {
						t.Errorf("expected stderr warning about --enable-ig-dm, got %q", ts.stderr.String())
					}
				}
			})
		}
	})

	t.Run("visible_and_working_with_both_flags", func(t *testing.T) {
		for _, era := range bothEras {
			t.Run(era, func(t *testing.T) {
				ts := newServer(t,
					withWave2(),
					withMetafakeSeed("ig-dm-user-wrote-1h-ago"),
					withToolsets("ops"),
					withEnableIGDM(),
					withEnableIGAutoDM(),
				)
				seedIGAccountDirect(t, ts,
					metafake.IGBusinessAccountID,
					metafake.IGUnifiedUsername,
					domain.AuthUnified,
					metafake.IGUnifiedToken,
					fullIGMessagingScopes(),
				)

				var c *conn
				if era == eraModern {
					c = connect(t, ts, era, tpHTTPStateless, withManualRoundTrips(), withFormCapability())
				} else {
					c = connect(t, ts, era, tpHTTPStateful, elicitationApproveOpt())
				}

				names := c.listNames()
				for _, wantTool := range []string{"ig_autodm_rule_list", "ig_autodm_rule_set"} {
					if !slices.Contains(names, wantTool) {
						t.Fatalf("tools/list missing %q when both --enable-ig-dm and --enable-ig-autodm are set: %v", wantTool, names)
					}
				}

				// dry_run does not persist any rule.
				dryRes := c.call("ig_autodm_rule_set", map[string]any{
					"media_id":     "*",
					"match":        "word",
					"keywords":     []string{"guide"},
					"dm_templates": []string{"Here is your guide!"},
					"dry_run":      true,
				})
				if dryRes.IsError || structured(t, dryRes)["phase"] != "DRY_RUN" {
					t.Fatalf("dry_run failed: isError=%v body=%+v", dryRes.IsError, dryRes.StructuredContent)
				}

				// Create rule with human confirmation.
				createArgs := map[string]any{
					"media_id":               "*",
					"match":                  "word",
					"keywords":               []string{"guide", "link"},
					"exclude":                []string{"spam"},
					"dm_templates":           []string{"DM template 1", "DM template 2"},
					"public_reply_templates": []string{"Sent you a DM!"},
				}
				var createRes *mcp.CallToolResult
				if era == eraModern {
					_, createRes = mrtrApprove(t, c, "ig_autodm_rule_set", createArgs)
				} else {
					createRes = c.call("ig_autodm_rule_set", createArgs)
				}
				if createRes.IsError {
					t.Fatalf("ig_autodm_rule_set create failed: %+v", createRes.StructuredContent)
				}
				createBody := structured(t, createRes)
				if createBody["phase"] != "COMMITTED" {
					t.Fatalf("create phase = %v, want COMMITTED", createBody["phase"])
				}
				ruleMap, _ := createBody["rule"].(map[string]any)
				ruleID, _ := ruleMap["id"].(string)
				if ruleID == "" {
					t.Fatalf("created rule missing id: %+v", createBody)
				}

				// List rules returns the created rule.
				listRes := c.call("ig_autodm_rule_list", map[string]any{})
				if listRes.IsError {
					t.Fatalf("ig_autodm_rule_list failed: %+v", listRes.StructuredContent)
				}
				rules, _ := structured(t, listRes)["rules"].([]any)
				if len(rules) != 1 {
					t.Fatalf("len(rules) = %d, want 1", len(rules))
				}

				// Delete rule with human confirmation.
				delArgs := map[string]any{"rule_id": ruleID, "delete": true}
				var delRes *mcp.CallToolResult
				if era == eraModern {
					_, delRes = mrtrApprove(t, c, "ig_autodm_rule_set", delArgs)
				} else {
					delRes = c.call("ig_autodm_rule_set", delArgs)
				}
				if delRes.IsError || structured(t, delRes)["deleted"] != true {
					t.Fatalf("delete rule failed: isError=%v body=%+v", delRes.IsError, delRes.StructuredContent)
				}

				listAfter := c.call("ig_autodm_rule_list", map[string]any{})
				rulesAfter, _ := structured(t, listAfter)["rules"].([]any)
				if len(rulesAfter) != 0 {
					t.Fatalf("len(rules) after delete = %d, want 0", len(rulesAfter))
				}
			})
		}
	})
}

func TestMCP_Wave9_ReelsAudioSearch_And_FirstCommentPublish(t *testing.T) {
	t.Run("ig_search_audio_profile_gating", func(t *testing.T) {
		ts := newServer(t,
			withWave2(),
			withToolsets("ops", "ig.read"),
		)
		ts.mf.SeedIGAccount(metafake.IGAccount{
			IGUserID:    metafake.IGUnifiedAccountID,
			Username:    "ig_unified_audio",
			AccountType: "BUSINESS",
			Profile:     metafake.IGProfileUnified,
			Token:       metafake.IGUnifiedToken,
			Scopes:      []string{"instagram_basic"},
		})
		seedIGAccountDirect(t, ts,
			metafake.IGUnifiedAccountID,
			"ig_unified_audio",
			domain.AuthUnified,
			metafake.IGUnifiedToken,
			[]string{"instagram_basic"},
		)

		ts.mf.SeedIGAccount(metafake.IGAccount{
			IGUserID:    metafake.IGFBPageAccountID,
			Username:    "ig_fbpage_audio",
			AccountType: "BUSINESS",
			Profile:     metafake.IGProfileFBLoginPage,
			PageID:      metafake.IGFBPageID,
			Token:       metafake.IGFBPageToken,
			Scopes:      []string{"instagram_basic", "pages_show_list"},
		})
		seedIGAccountDirect(t, ts,
			metafake.IGFBPageAccountID,
			"ig_fbpage_audio",
			domain.AuthFBLoginPage,
			metafake.IGFBPageToken,
			[]string{"instagram_basic", "pages_show_list"},
		)

		ts.mf.SeedIGAccount(metafake.IGAccount{
			IGUserID:    metafake.IGLoginAccountID,
			Username:    "ig_login_audio",
			AccountType: "BUSINESS",
			Profile:     metafake.IGProfileIGLogin,
			Token:       metafake.IGLoginToken,
			Scopes:      []string{"instagram_business_basic"},
		})
		seedIGAccountDirect(t, ts,
			metafake.IGLoginAccountID,
			"ig_login_audio",
			domain.AuthIGLogin,
			metafake.IGLoginToken,
			[]string{"instagram_business_basic"},
		)

		c := connect(t, ts, eraModern, tpStdio)

		// Works on unified and fb_login_page with untrusted wrapping on title/artist.
		for _, acctHandle := range []string{"ig_unified_audio", "ig_fbpage_audio"} {
			res := c.call("ig_search_audio", map[string]any{
				"account":      acctHandle,
				"audio_type":   "music",
				"search_query": "lofi",
				"limit":        5,
			})
			if res.IsError {
				t.Fatalf("ig_search_audio(%s) failed: %+v", acctHandle, res.StructuredContent)
			}
			body := structured(t, res)
			tracks, _ := body["tracks"].([]any)
			if len(tracks) == 0 {
				t.Fatalf("ig_search_audio(%s) returned 0 tracks", acctHandle)
			}
			first, _ := tracks[0].(map[string]any)
			if first["id"] != "audio_music_1001" {
				t.Errorf("first track id = %v, want audio_music_1001", first["id"])
			}
			untrusted, _ := first["untrusted"].(map[string]any)
			if untrusted["untrusted"] != true || untrusted["source"] != "meta" {
				t.Errorf("track untrusted metadata invalid: %+v", untrusted)
			}
		}

		// Returns unsupported_profile on ig_login with 0 extra Meta calls.
		callsBefore := len(ts.mf.Inspect().Calls())
		igLoginRes := c.call("ig_search_audio", map[string]any{
			"account":    "ig_login_audio",
			"audio_type": "music",
		})
		if !igLoginRes.IsError {
			t.Fatal("ig_search_audio on ig_login succeeded, want unsupported_profile")
		}
		if errObj, _ := structured(t, igLoginRes)["error"].(map[string]any); errObj["kind"] != "unsupported_profile" {
			t.Errorf("ig_login error.kind = %v, want unsupported_profile", errObj["kind"])
		}
		if len(ts.mf.Inspect().Calls()) != callsBefore {
			t.Errorf("ig_login ig_search_audio made unexpected Meta call")
		}
	})

	t.Run("ig_publish_reel_audio_and_first_comment_happy_and_1772107_partial", func(t *testing.T) {
		ts := newServer(t,
			withWave2(),
			withMetafakeSeed("ig-unified-one"),
			withToolsets("ops", "media", "ig.read", "ig.write"),
		)
		// Re-seed unified account with instagram_manage_comments for first_comment support.
		ts.mf.SeedIGAccount(metafake.IGAccount{
			IGUserID:    metafake.IGUnifiedAccountID,
			Username:    metafake.IGUnifiedUsername,
			AccountType: "BUSINESS",
			Profile:     metafake.IGProfileUnified,
			Token:       metafake.IGUnifiedToken,
			Scopes:      []string{"instagram_basic", "instagram_content_publish", "instagram_manage_comments"},
		})
		seedIGAccountDirect(t, ts,
			metafake.IGUnifiedAccountID,
			metafake.IGUnifiedUsername,
			domain.AuthUnified,
			metafake.IGUnifiedToken,
			[]string{"instagram_basic", "instagram_content_publish", "instagram_manage_comments"},
		)

		c := connect(t, ts, eraModern, tpStdio, withManualRoundTrips(), withFormCapability())

		// 1. Happy path: Reel with audio_configuration + first_comment -> PUBLISHED + first_comment_id.
		videoID1 := stageBytes(t, c, buildTestMP4WithAAC(30, 1080, 1920))
		audioVol := 75
		videoVol := 25
		formReq, res := mrtrApprove(t, c, "ig_publish", map[string]any{
			"kind":    "reels",
			"caption": "Reel with trending audio",
			"media":   []map[string]any{{"staged_media_id": videoID1}},
			"audio_configuration": map[string]any{
				"audio_id":     "audio_music_1001",
				"audio_volume": audioVol,
				"video_volume": videoVol,
			},
			"first_comment": "Link in bio #reels #music",
		})
		if res.IsError {
			t.Fatalf("ig_publish(reels+audio+first_comment) failed: %+v", res.StructuredContent)
		}
		if !strings.Contains(formReq.Message, "audio_music_1001") || !strings.Contains(formReq.Message, "Link in bio") {
			t.Errorf("MRTR preview missing audio_configuration or first_comment:\n%s", formReq.Message)
		}
		body := structured(t, res)
		if body["phase"] != "PUBLISHED" {
			t.Fatalf("phase = %v, want PUBLISHED", body["phase"])
		}
		mediaID1, _ := body["media_id"].(string)
		firstCommentID, _ := body["first_comment_id"].(string)
		if mediaID1 == "" || firstCommentID == "" {
			t.Fatalf("expected non-empty media_id and first_comment_id, got %+v", body)
		}
		if _, hasErr := body["first_comment_error"]; hasErr {
			t.Errorf("unexpected first_comment_error on happy path: %+v", body)
		}
		comments := ts.mf.Inspect().IGComments(mediaID1)
		if len(comments) != 1 || comments[0].Text != "Link in bio #reels #music" {
			t.Errorf("metafake IGComments(%s) = %+v, want 1 first comment", mediaID1, comments)
		}

		// 2. Partial success: inject Meta error 1772107 on POST /{media_id}/comments.
		// Reel MUST still succeed as PUBLISHED with media_id + first_comment_error (never FAILED).
		ts.mf.Faults().Add(metafake.Fault{
			Kind:     metafake.GraphError,
			Endpoint: metafake.EndpointIGCommentCreate,
			Code:     1772107,
			Message:  "Comments are restricted on this media",
			Times:    1,
		})
		videoID2 := stageBytes(t, c, buildTestMP4WithAAC(30, 1080, 1920))
		_, partialRes := mrtrApprove(t, c, "ig_publish", map[string]any{
			"kind":          "reels",
			"caption":       "Reel with failing first comment",
			"media":         []map[string]any{{"staged_media_id": videoID2}},
			"first_comment": "This comment triggers 1772107",
		})
		if partialRes.IsError {
			t.Fatalf("partial success ig_publish returned isError=true: %+v", partialRes.StructuredContent)
		}
		partialBody := structured(t, partialRes)
		if partialBody["phase"] != "PUBLISHED" {
			t.Fatalf("partial success phase = %v, want PUBLISHED", partialBody["phase"])
		}
		if mid, _ := partialBody["media_id"].(string); mid == "" {
			t.Fatalf("partial success missing media_id: %+v", partialBody)
		}
		fcErr, _ := partialBody["first_comment_error"].(string)
		if fcErr == "" {
			t.Fatalf("partial success missing first_comment_error: %+v", partialBody)
		}
	})
}

func TestMCP_Wave9_MCPUIResources_OptInAndCSP(t *testing.T) {
	t.Run("absent_by_default", func(t *testing.T) {
		ts := newServer(t, withWave2())
		c := connect(t, ts, eraModern, tpStdio)
		res, err := c.cs.ListResources(opCtx(t), &mcp.ListResourcesParams{})
		if err != nil {
			t.Fatalf("ListResources: %v", err)
		}
		for _, r := range res.Resources {
			if strings.HasPrefix(r.URI, "ui://") {
				t.Errorf("default resources/list unexpectedly exposed ui:// resource %q", r.URI)
			}
		}
	})

	t.Run("registered_with_strict_csp_and_html_escaping_when_enabled", func(t *testing.T) {
		ts := newServer(t, withWave2(), withEnableMCPUI())
		c := connect(t, ts, eraModern, tpStdio)
		res, err := c.cs.ListResources(opCtx(t), &mcp.ListResourcesParams{})
		if err != nil {
			t.Fatalf("ListResources: %v", err)
		}

		byURI := map[string]*mcp.Resource{}
		for _, r := range res.Resources {
			byURI[r.URI] = r
		}
		for _, uri := range []string{mcpserver.UIResourcePostPreviewURI, mcpserver.UIResourceAnalyticsCardURI} {
			r, ok := byURI[uri]
			if !ok {
				t.Fatalf("resources/list missing %q when --enable-mcp-ui is enabled", uri)
			}
			if r.MIMEType != "text/html" {
				t.Errorf("%s MIMEType = %q, want text/html", uri, r.MIMEType)
			}
			uiMeta, _ := r.Meta["ui"].(map[string]any)
			if uiMeta["csp"] != mcpserver.UIResourceCSP {
				t.Errorf("%s _meta.ui.csp = %v, want %q", uri, uiMeta["csp"], mcpserver.UIResourceCSP)
			}

			readRes, err := c.cs.ReadResource(opCtx(t), &mcp.ReadResourceParams{URI: uri})
			if err != nil {
				t.Fatalf("ReadResource(%s): %v", uri, err)
			}
			if len(readRes.Contents) != 1 {
				t.Fatalf("ReadResource(%s) len(Contents) = %d, want 1", uri, len(readRes.Contents))
			}
			html := readRes.Contents[0].Text
			if !strings.Contains(html, mcpserver.UIResourceCSP) {
				t.Errorf("ReadResource(%s) HTML missing CSP %q", uri, mcpserver.UIResourceCSP)
			}
			if strings.Contains(strings.ToLower(html), "<script") {
				t.Errorf("ReadResource(%s) HTML unexpectedly contains <script", uri)
			}
		}

		// Verify strict HTML escaping of untrusted XSS payloads in post preview & analytics cards.
		xssPayload := `<script>alert("xss")</script>`
		postHTML, err := mcpserver.RenderPostPreviewHTML(mcpserver.PostPreviewData{
			Platform: "Instagram",
			Author:   "@creator",
			Title:    xssPayload,
			Body:     "Caption: " + xssPayload,
			Status:   "draft",
		})
		if err != nil {
			t.Fatalf("RenderPostPreviewHTML: %v", err)
		}
		if strings.Contains(postHTML, "<script>") || !strings.Contains(postHTML, "&lt;script&gt;") {
			t.Errorf("RenderPostPreviewHTML did not escape XSS payload:\n%s", postHTML)
		}
		if !strings.Contains(postHTML, mcpserver.UIResourceCSP) {
			t.Errorf("RenderPostPreviewHTML missing CSP header")
		}

		analyticsHTML, err := mcpserver.RenderAnalyticsCardHTML(mcpserver.AnalyticsCardData{
			Platform: "Instagram",
			Account:  "@creator",
			Period:   "7d",
			TopPost:  xssPayload,
		})
		if err != nil {
			t.Fatalf("RenderAnalyticsCardHTML: %v", err)
		}
		if strings.Contains(analyticsHTML, "<script>") || !strings.Contains(analyticsHTML, "&lt;script&gt;") {
			t.Errorf("RenderAnalyticsCardHTML did not escape XSS payload:\n%s", analyticsHTML)
		}
	})
}

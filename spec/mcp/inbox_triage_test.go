package mcp_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/inbox"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

func seedTriageInboxItem(t *testing.T, ts *testServer, id, accountID string, kind inbox.Kind, refID string, at time.Time, text, username string) {
	t.Helper()
	textJSON, err := inbox.EncodeTextJSON(text, username)
	if err != nil {
		t.Fatalf("EncodeTextJSON: %v", err)
	}
	atStr := at.UTC().Format("2006-01-02T15:04:05.000000000Z")
	if _, err := ts.db.SQL().ExecContext(context.Background(),
		`INSERT INTO inbox_items (id, account_id, kind, ref_id, at, seen, text_json, processed_at)
		 VALUES (?, ?, ?, ?, ?, 0, ?, ?)`,
		id, accountID, string(kind), refID, atStr, textJSON, atStr,
	); err != nil {
		t.Fatalf("insert inbox_items(%s): %v", id, err)
	}
}

func TestMCP_Both_InboxTriage_MarkHandledAndBackwardsCompat(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era+"/backwards-compat-and-mark-handled", func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("one-account"),
				withToolsets("ops", "threads.read"),
			)
			acct := ts.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

			seedTriageInboxItem(t, ts, "inb_t1", acct.ID, inbox.KindReply, "rep_1", testkit.T0.Add(-10*time.Minute), "First reply", "alice")
			seedTriageInboxItem(t, ts, "inb_t2", acct.ID, inbox.KindMention, "men_1", testkit.T0.Add(-5*time.Minute), "Second mention", "bob")

			c := connect(t, ts, era, tpStdio)

			// 1. Backwards compatibility: no new args -> identical v1.0.3 shape, 0 Meta calls.
			callsBefore := len(ts.mf.Inspect().Calls())
			legacyRes := c.call("inbox_list", map[string]any{})
			if legacyRes.IsError {
				t.Fatalf("inbox_list legacy isError: %+v", legacyRes.StructuredContent)
			}
			if callsAfter := len(ts.mf.Inspect().Calls()); callsAfter != callsBefore {
				t.Errorf("legacy inbox_list made %d Meta calls, want 0", callsAfter-callsBefore)
			}
			legacyItems, _ := structured(t, legacyRes)["items"].([]any)
			if len(legacyItems) != 2 {
				t.Fatalf("legacy items len = %d, want 2", len(legacyItems))
			}
			firstLegacy, _ := legacyItems[0].(map[string]any)
			for _, forbidden := range []string{"platform", "handled", "via_webhook", "unanswered"} {
				if _, exists := firstLegacy[forbidden]; exists {
					t.Errorf("legacy inbox_list item unexpectedly contains unified field %q: %+v", forbidden, firstLegacy)
				}
			}

			// 2. inbox_mark_handled persistence.
			markRes := c.call("inbox_mark_handled", map[string]any{
				"item_ids": []string{"inb_t1"},
				"handled":  true,
			})
			if markRes.IsError {
				t.Fatalf("inbox_mark_handled isError: %+v", markRes.StructuredContent)
			}
			markBody := structured(t, markRes)
			if markBody["updated"] != float64(1) || markBody["handled"] != true {
				t.Errorf("mark body = %+v, want updated=1 handled=true", markBody)
			}

			// include_handled=false hides inb_t1.
			unhandledRes := c.call("inbox_list", map[string]any{"include_handled": false})
			if unhandledRes.IsError {
				t.Fatalf("inbox_list(include_handled=false) isError: %+v", unhandledRes.StructuredContent)
			}
			unhandledItems, _ := structured(t, unhandledRes)["items"].([]any)
			if len(unhandledItems) != 1 || unhandledItems[0].(map[string]any)["id"] != "inb_t2" {
				t.Fatalf("unhandled items = %+v, want only inb_t2", unhandledItems)
			}

			// include_handled=true returns both with handled flags.
			allRes := c.call("inbox_list", map[string]any{"include_handled": true})
			if allRes.IsError {
				t.Fatalf("inbox_list(include_handled=true) isError: %+v", allRes.StructuredContent)
			}
			allItems, _ := structured(t, allRes)["items"].([]any)
			if len(allItems) != 2 {
				t.Fatalf("include_handled=true len = %d, want 2", len(allItems))
			}

			// 3. len > 100 rejection.
			tooMany := make([]string, 101)
			for i := range tooMany {
				tooMany[i] = fmt.Sprintf("inb_%03d", i)
			}
			rejectRes := c.call("inbox_mark_handled", map[string]any{"item_ids": tooMany})
			if !rejectRes.IsError {
				t.Fatalf("inbox_mark_handled with 101 items succeeded, want error")
			}
		})

		t.Run(era+"/mark-handled-works-under-readonly", func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withReadonly(),
				withToolsets("ops", "threads.read"),
			)
			c := connect(t, ts, era, tpStdio)

			found := false
			for _, n := range c.listNames() {
				if n == "inbox_mark_handled" {
					found = true
				}
			}
			if !found {
				t.Fatalf("inbox_mark_handled missing from tools/list under --readonly")
			}
			res := c.call("inbox_mark_handled", map[string]any{
				"item_ids": []string{"inb_ro_1"},
			})
			if res.IsError {
				t.Fatalf("inbox_mark_handled under --readonly isError: %+v", res.StructuredContent)
			}
		})
	}
}

func TestMCP_Both_InboxTriage_UnifiedIGCommentsDedupAndUntrusted(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("ig-business-with-comments"),
				withToolsets("ops", "threads.read", "ig.read"),
			)
			igAcct := seedIGAccountDirect(t, ts,
				metafake.IGBusinessAccountID,
				metafake.IGUnifiedUsername,
				domain.AuthUnified,
				metafake.IGUnifiedToken,
				fullIGBusinessScopes(),
			)

			// Seed a webhook inbox row whose ref_id matches live IG comment igc_001
			// so we verify deduplication (only 1 row for igc_001, with via_webhook=true).
			seedTriageInboxItem(t, ts, "inb_wh_igc_001", igAcct.ID, inbox.KindReply, "igc_001", testkit.T0.Add(-2*time.Minute), "Webhook copy of igc_001", "fan_001")

			c := connect(t, ts, era, tpStdio)

			// Mark ig_comment:igc_002 as handled so include_handled=false filters it out.
			if res := c.call("inbox_mark_handled", map[string]any{
				"item_ids": []string{"ig_comment:igc_002"},
				"handled":  true,
			}); res.IsError {
				t.Fatalf("inbox_mark_handled isError: %+v", res.StructuredContent)
			}

			res := c.call("inbox_list", map[string]any{
				"platform":                 "instagram",
				"include_live_ig_comments": true,
				"unanswered_only":          true,
				"include_handled":          false,
				"limit":                    50,
			})
			if res.IsError {
				t.Fatalf("unified inbox_list isError: %+v", res.StructuredContent)
			}

			items, _ := structured(t, res)["items"].([]any)
			if len(items) == 0 {
				t.Fatalf("unified inbox_list returned 0 items")
			}

			igc001Count := 0
			sawLiveOnly := false
			sawUntrustedPromptInjection := false
			for _, raw := range items {
				it, _ := raw.(map[string]any)
				if it["platform"] != "instagram" {
					t.Errorf("expected platform=instagram, got %v", it["platform"])
				}
				if it["id"] == "ig_comment:igc_002" {
					t.Errorf("handled item ig_comment:igc_002 should have been excluded")
				}
				if it["ref_id"] == "igc_001" {
					igc001Count++
					if it["via_webhook"] != true {
						t.Errorf("deduplicated igc_001 via_webhook = %v, want true", it["via_webhook"])
					}
				}
				if it["via_webhook"] == false {
					sawLiveOnly = true
				}
				untrusted, _ := it["untrusted"].(map[string]any)
				if untrusted["untrusted"] != true {
					t.Errorf("item %v missing untrusted=true", it["id"])
				}
				if it["ref_id"] == "igc_007" {
					sawUntrustedPromptInjection = true
				}
			}

			if igc001Count != 1 {
				t.Errorf("igc_001 appeared %d times, want exactly 1 (deduplicated)", igc001Count)
			}
			if !sawLiveOnly {
				t.Errorf("expected at least one live-polled IG comment with via_webhook=false")
			}
			if !sawUntrustedPromptInjection {
				t.Errorf("expected igc_007 in unified IG comments")
			}

			var textOut strings.Builder
			for _, blk := range res.Content {
				if tc, ok := blk.(*mcp.TextContent); ok {
					textOut.WriteString(tc.Text)
				}
			}
			if !strings.Contains(textOut.String(), "<untrusted-content>") {
				t.Errorf("unified inbox_list text missing <untrusted-content> framing:\n%s", textOut.String())
			}
		})
	}
}

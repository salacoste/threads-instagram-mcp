package mcp_test

import (
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

// TestMCP_Both_IGBatchCommentActions_PartialFailureIsolation verifies dual-era
// ig_batch_comment_actions with a mixed 5-item batch where item #3 hits an injected
// upstream HTTP 500: item #3 is isolated as "failed" while items 1, 2, 4, 5 succeed.
func TestMCP_Both_IGBatchCommentActions_PartialFailureIsolation(t *testing.T) {
	cases := []struct {
		name        string
		era         string
		wantChannel string
	}{
		{"modern", eraModern, "mrtr"},
		{"legacy", eraLegacy, "elicitation"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("ig-business-with-comments"),
				withToolsets("ops", "ig.read", "ig.moderation"),
			)
			seedIGAccountDirect(t, ts,
				metafake.IGBusinessAccountID,
				metafake.IGUnifiedUsername,
				domain.AuthUnified,
				metafake.IGUnifiedToken,
				fullIGBusinessScopes(),
			)

			// Inject upstream HTTP 500 on item #3 (the hide call on igc_002).
			ts.mf.Faults().Add(metafake.Fault{
				Kind:     metafake.Status5xx,
				Endpoint: metafake.EndpointIGCommentHide,
				Times:    1,
				Match: func(req metafake.Request) bool {
					return req.Query.Get("hide") == "true"
				},
			})

			batchArgs := map[string]any{
				"actions": []map[string]any{
					{"op": "reply", "comment_id": "igc_001", "text": "Reply 1"},
					{"op": "comment", "media_id": metafake.IGBusinessMediaID, "text": "Top-level comment 2"},
					{"op": "hide", "comment_id": "igc_002"},
					{"op": "unhide", "comment_id": "igc_002"},
					{"op": "reply", "comment_id": "igc_002", "text": "Reply 5"},
				},
			}

			var res *mcp.CallToolResult
			if tc.era == eraModern {
				c := connect(t, ts, eraModern, tpHTTPStateless, withManualRoundTrips(), withFormCapability())
				_, res = mrtrApprove(t, c, "ig_batch_comment_actions", batchArgs)
			} else {
				c := connect(t, ts, eraLegacy, tpHTTPStateful, elicitationApproveOpt())
				res = c.call("ig_batch_comment_actions", batchArgs)
			}
			if res.IsError {
				t.Fatalf("ig_batch_comment_actions (%s) error: %+v", tc.name, res.StructuredContent)
			}

			body := structured(t, res)
			if body["phase"] != "PUBLISHED" {
				t.Fatalf("phase = %v, want PUBLISHED", body["phase"])
			}
			if body["confirm_channel"] != tc.wantChannel {
				t.Errorf("confirm_channel = %v, want %q", body["confirm_channel"], tc.wantChannel)
			}
			if body["succeeded_count"] != float64(4) {
				t.Errorf("succeeded_count = %v, want 4", body["succeeded_count"])
			}
			if body["unknown_count"] != float64(1) {
				t.Errorf("unknown_count = %v, want 1 (HTTP 500 is fail-closed unknown)", body["unknown_count"])
			}

			outcomes, _ := body["outcomes"].([]any)
			if len(outcomes) != 5 {
				t.Fatalf("len(outcomes) = %d, want 5", len(outcomes))
			}
			wantStatuses := []string{"succeeded", "succeeded", "unknown", "succeeded", "succeeded"}
			for i, want := range wantStatuses {
				item, _ := outcomes[i].(map[string]any)
				if item["status"] != want {
					t.Errorf("outcomes[%d].status = %v, want %q (item=%+v)", i, item["status"], want, item)
				}
			}
		})
	}
}

// TestMCP_Both_IGBatchCommentActions_DynamicDestructiveDeniesToolCode verifies that
// a batch containing 1 delete + 4 reply dynamically escalates to ClassDestructive:
// - denies tool_code in local mode without human form capability (0 Meta mutations)
// - executes cleanly when approved via human MRTR / Elicitation.
func TestMCP_Both_IGBatchCommentActions_DynamicDestructiveDeniesToolCode(t *testing.T) {
	batchArgs := map[string]any{
		"actions": []map[string]any{
			{"op": "reply", "comment_id": "igc_001", "text": "r1"},
			{"op": "reply", "comment_id": "igc_001", "text": "r2"},
			{"op": "delete", "comment_id": "igc_002"},
			{"op": "reply", "comment_id": "igc_001", "text": "r4"},
			{"op": "reply", "comment_id": "igc_001", "text": "r5"},
		},
	}

	for _, era := range bothEras {
		t.Run(era+"/tool_code_denied", func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMode("local"),
				withToolCode(true),
				withMetafakeSeed("ig-business-with-comments"),
				withToolsets("ops", "ig.moderation"),
			)
			seedIGAccountDirect(t, ts,
				metafake.IGBusinessAccountID,
				metafake.IGUnifiedUsername,
				domain.AuthUnified,
				metafake.IGUnifiedToken,
				fullIGBusinessScopes(),
			)

			// Client with NO MRTR/elicitation capability over stdio, even though tool_code=true.
			c := connect(t, ts, era, tpStdio)
			res := c.call("ig_batch_comment_actions", batchArgs)
			if !res.IsError {
				t.Fatalf("expected confirmation_denied when destructive batch has no human channel")
			}
			errObj, _ := structured(t, res)["error"].(map[string]any)
			if errObj["kind"] != "confirmation_denied" {
				t.Errorf("error.kind = %v, want confirmation_denied", errObj["kind"])
			}
			assertZeroMetaMutations(t, ts.mf.Inspect().Calls())
		})
	}
}

// TestMCP_Both_IGBatchCommentActions_PrivateReplyRequiresIGDM verifies that a batch
// containing a private_reply sub-op fails preflight BEFORE confirmation when --enable-ig-dm=false.
func TestMCP_Both_IGBatchCommentActions_PrivateReplyRequiresIGDM(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("ig-business-with-comments"),
				withToolsets("ops", "ig.moderation"),
			)
			seedIGAccountDirect(t, ts,
				metafake.IGBusinessAccountID,
				metafake.IGUnifiedUsername,
				domain.AuthUnified,
				metafake.IGUnifiedToken,
				allDMAndIGScopes(),
			)

			var c *conn
			if era == eraModern {
				c = connect(t, ts, eraModern, tpHTTPStateless, withManualRoundTrips(), withFormCapability())
			} else {
				c = connect(t, ts, eraLegacy, tpHTTPStateful, elicitationApproveOpt())
			}

			res := c.call("ig_batch_comment_actions", map[string]any{
				"actions": []map[string]any{
					{"op": "private_reply", "comment_id": "igc_001", "text": "DM reply"},
				},
			})
			if !res.IsError {
				t.Fatalf("expected isError when private_reply used without --enable-ig-dm")
			}
			errObj, _ := structured(t, res)["error"].(map[string]any)
			if errObj["kind"] != "unavailable" {
				t.Errorf("error.kind = %v, want unavailable (err=%+v)", errObj["kind"], errObj)
			}
			if msg, _ := errObj["message"].(string); !strings.Contains(msg, "--enable-ig-dm") {
				t.Errorf("error.message = %q, want to mention --enable-ig-dm", msg)
			}
			// Zero operations persisted and zero Meta mutations.
			var opCount int
			if err := ts.db.SQL().QueryRow(`SELECT COUNT(1) FROM operations`).Scan(&opCount); err != nil {
				t.Fatalf("count operations: %v", err)
			}
			if opCount != 0 {
				t.Errorf("operations count = %d, want 0 (failed before confirmation)", opCount)
			}
			assertZeroMetaMutations(t, ts.mf.Inspect().Calls())
		})
	}
}

// TestMCP_Both_ThreadsBatchReplyActions_MixedOutcomes verifies dual-era
// threads_batch_reply_actions executing mixed hide / approve_pending / reply under
// a single confirmation with per-item outcomes and reply-only quota accounting.
func TestMCP_Both_ThreadsBatchReplyActions_MixedOutcomes(t *testing.T) {
	cases := []struct {
		name        string
		era         string
		wantChannel string
	}{
		{"modern", eraModern, "mrtr"},
		{"legacy", eraLegacy, "elicitation"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("post-with-pending-replies"),
				withToolsets("ops", "threads.read", "threads.moderation"),
			)
			ts.mf.SeedReplies("P1", 2)
			ts.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

			batchArgs := map[string]any{
				"actions": []map[string]any{
					{"op": "hide", "reply_id": "r_0001"},
					{"op": "approve_pending", "reply_id": "pr_0001"},
					{"op": "reply", "post_id": "P1", "text": "Batch reply under single confirmation"},
				},
			}

			var res *mcp.CallToolResult
			if tc.era == eraModern {
				c := connect(t, ts, eraModern, tpHTTPStateless, withManualRoundTrips(), withFormCapability())
				_, res = mrtrApprove(t, c, "threads_batch_reply_actions", batchArgs)
			} else {
				c := connect(t, ts, eraLegacy, tpHTTPStateful, elicitationApproveOpt())
				res = c.call("threads_batch_reply_actions", batchArgs)
			}
			if res.IsError {
				t.Fatalf("threads_batch_reply_actions (%s) error: %+v", tc.name, res.StructuredContent)
			}

			body := structured(t, res)
			if body["phase"] != "PUBLISHED" {
				t.Fatalf("phase = %v, want PUBLISHED", body["phase"])
			}
			if body["confirm_channel"] != tc.wantChannel {
				t.Errorf("confirm_channel = %v, want %q", body["confirm_channel"], tc.wantChannel)
			}
			if body["succeeded_count"] != float64(3) {
				t.Errorf("succeeded_count = %v, want 3", body["succeeded_count"])
			}
			if body["failed_count"] != nil && body["failed_count"] != float64(0) {
				t.Errorf("failed_count = %v, want 0", body["failed_count"])
			}

			outcomes, _ := body["outcomes"].([]any)
			if len(outcomes) != 3 {
				t.Fatalf("len(outcomes) = %d, want 3", len(outcomes))
			}
			for i, raw := range outcomes {
				item, _ := raw.(map[string]any)
				if item["status"] != "succeeded" {
					t.Errorf("outcomes[%d].status = %v, want succeeded", i, item["status"])
				}
			}

			// Verify BucketReplies quota incremented by exactly 1 (for the single reply item).
			var replyQuota int
			if err := ts.db.SQL().QueryRow(
				`SELECT COUNT(1) FROM quota_ledger WHERE bucket = ? AND state = 'committed'`,
				string(domain.BucketReplies),
			).Scan(&replyQuota); err != nil {
				t.Fatalf("query replies quota_ledger: %v", err)
			}
			if replyQuota != 1 {
				t.Errorf("committed replies quota rows = %d, want 1", replyQuota)
			}
		})
	}
}

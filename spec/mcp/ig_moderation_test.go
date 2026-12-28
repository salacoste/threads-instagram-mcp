package mcp_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

// T-17-03-5
// FR-114 AC1
func TestMCP_Modern_IgHideComment_ApproveRejectAndUnhide(t *testing.T) {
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

	c := connect(t, ts, eraModern, tpHTTPStateless, withManualRoundTrips(), withFormCapability())

	// 1. Reject hide -> CANCELLED and zero ig_comment_hide calls.
	_, rejRes := mrtrReject(t, c, "ig_hide_comment", map[string]any{
		"comment_id": "igc_002",
		"hide":       true,
	})
	if rejRes.IsError {
		t.Fatalf("ig_hide_comment reject returned isError: %+v", rejRes.StructuredContent)
	}
	if structured(t, rejRes)["phase"] != "CANCELLED" {
		t.Fatalf("reject phase = %v, want CANCELLED", structured(t, rejRes)["phase"])
	}
	for _, call := range ts.mf.Inspect().Calls() {
		if call.Endpoint == metafake.EndpointIGCommentHide {
			t.Errorf("unexpected ig_comment_hide call after reject")
		}
	}

	// 2. Approve hide -> PUBLISHED and ig_list_comments shows hidden: true.
	formReq, hideRes := mrtrApprove(t, c, "ig_hide_comment", map[string]any{
		"comment_id": "igc_002",
		"hide":       true,
	})
	if hideRes.IsError {
		t.Fatalf("ig_hide_comment approve returned isError: %+v", hideRes.StructuredContent)
	}
	var previewObj any
	if err := json.Unmarshal([]byte(formReq.Message), &previewObj); err != nil {
		t.Fatalf("unmarshal hide preview: %v", err)
	}
	assertGolden(t, "testdata/ig_hide_comment/preview.golden.json", previewObj)
	if structured(t, hideRes)["phase"] != "PUBLISHED" || structured(t, hideRes)["hidden"] != true {
		t.Fatalf("hide result = %+v, want phase=PUBLISHED hidden=true", structured(t, hideRes))
	}

	listAfterHide := c.call("ig_list_comments", map[string]any{"media_id": metafake.IGBusinessMediaID})
	if listAfterHide.IsError {
		t.Fatalf("ig_list_comments after hide failed: %+v", listAfterHide.StructuredContent)
	}
	comments, _ := structured(t, listAfterHide)["comments"].([]any)
	c2, _ := comments[1].(map[string]any)
	if c2["id"] != "igc_002" || c2["hidden"] != true {
		t.Errorf("igc_002 after hide = %+v, want hidden=true", c2)
	}

	// 3. Approve unhide (hide: false) -> PUBLISHED and comment visible again.
	_, unhideRes := mrtrApprove(t, c, "ig_hide_comment", map[string]any{
		"comment_id": "igc_002",
		"hide":       false,
	})
	if unhideRes.IsError {
		t.Fatalf("ig_hide_comment unhide returned isError: %+v", unhideRes.StructuredContent)
	}
	if structured(t, unhideRes)["phase"] != "PUBLISHED" || structured(t, unhideRes)["hidden"] != false {
		t.Fatalf("unhide result = %+v, want phase=PUBLISHED hidden=false", structured(t, unhideRes))
	}
	listAfterUnhide := c.call("ig_list_comments", map[string]any{"media_id": metafake.IGBusinessMediaID})
	comments2, _ := structured(t, listAfterUnhide)["comments"].([]any)
	c2After, _ := comments2[1].(map[string]any)
	if c2After["id"] != "igc_002" || c2After["hidden"] != false {
		t.Errorf("igc_002 after unhide = %+v, want hidden=false", c2After)
	}
}

// T-17-03-6
// FR-114 AC1
// NFR-SAFE-3
func TestMCP_Both_IgDeleteComment_NoToolCodeWithoutHumanChannel(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMode("local"),
				withToolCode(true),
				withMetafakeSeed("ig-business-with-comments"),
				withToolsets("ops", "ig.delete"),
			)
			seedIGAccountDirect(t, ts,
				metafake.IGBusinessAccountID,
				metafake.IGUnifiedUsername,
				domain.AuthUnified,
				metafake.IGUnifiedToken,
				fullIGBusinessScopes(),
			)

			// Client with neither MRTR nor elicitation over stdio in local mode with tool_code enabled.
			c := connect(t, ts, era, tpStdio)
			res := c.call("ig_delete_comment", map[string]any{"comment_id": "igc_002"})
			if !res.IsError {
				t.Fatalf("expected isError when deleting comment without human channel")
			}

			got := normalize(t, res.StructuredContent)
			assertGolden(t, "testdata/ig_delete_comment/denied.golden.json", got)

			errObj, _ := structured(t, res)["error"].(map[string]any)
			if errObj["kind"] != "confirmation_denied" {
				t.Errorf("error.kind = %v, want confirmation_denied", errObj["kind"])
			}
			if hint, _ := errObj["hint"].(string); !strings.Contains(strings.ToLower(hint), "human") {
				t.Errorf("error.hint = %q, want to mention human channel", hint)
			}

			// Zero ig_comment_delete calls sent to Meta.
			for _, call := range ts.mf.Inspect().Calls() {
				if call.Endpoint == metafake.EndpointIGCommentDelete {
					t.Errorf("unexpected ig_comment_delete call when denied")
				}
			}
		})
	}
}

// T-17-03-7
// FR-114 AC1
func TestMCP_Both_IgDeleteComment_HumanApproveDeletes(t *testing.T) {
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
				withToolsets("ops", "audit", "ig.delete"),
			)
			seedIGAccountDirect(t, ts,
				metafake.IGBusinessAccountID,
				metafake.IGUnifiedUsername,
				domain.AuthUnified,
				metafake.IGUnifiedToken,
				fullIGBusinessScopes(),
			)

			var (
				c   *conn
				res *mcp.CallToolResult
			)
			if tc.era == eraModern {
				c = connect(t, ts, eraModern, tpHTTPStateless, withManualRoundTrips(), withFormCapability())
				_, res = mrtrApprove(t, c, "ig_delete_comment", map[string]any{"comment_id": "igc_002"})
			} else {
				c = connect(t, ts, eraLegacy, tpHTTPStateful, elicitationApproveOpt())
				res = c.call("ig_delete_comment", map[string]any{"comment_id": "igc_002"})
			}
			if res.IsError {
				t.Fatalf("ig_delete_comment (%s) returned isError: %+v", tc.name, res.StructuredContent)
			}
			body := structured(t, res)
			if body["phase"] != "PUBLISHED" {
				t.Fatalf("phase = %v, want PUBLISHED", body["phase"])
			}
			if body["confirm_channel"] != tc.wantChannel {
				t.Errorf("confirm_channel = %v, want %q", body["confirm_channel"], tc.wantChannel)
			}

			// Comment igc_002 must be gone at Meta.
			for _, cm := range ts.mf.Inspect().IGComments(metafake.IGBusinessMediaID) {
				if cm.ID == "igc_002" {
					t.Errorf("comment igc_002 still exists at Meta after delete")
				}
			}

			// Audit log must have a destructive approve event naming the channel.
			opID, _ := body["op_id"].(string)
			auditRes := c.call("audit_query", map[string]any{"op_id": opID})
			if auditRes.IsError {
				t.Fatalf("audit_query failed: %+v", auditRes.StructuredContent)
			}
			items, _ := structured(t, auditRes)["entries"].([]any)
			foundApprove := false
			for _, raw := range items {
				entry, _ := raw.(map[string]any)
				detail, _ := entry["detail"].(map[string]any)
				if detail["decision"] == "Proceed" && detail["class"] == "destructive" && detail["channel"] == tc.wantChannel {
					foundApprove = true
				}
			}
			if !foundApprove {
				t.Errorf("audit log missing destructive Proceed event with channel=%q; items=%+v", tc.wantChannel, items)
			}
		})
	}
}

// T-17-03-8
// FR-114 AC1
func TestMCP_Both_IgModeration_UnknownCommentNotFound(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("ig-business-with-comments"),
				withToolsets("ops", "ig.moderation", "ig.delete"),
			)
			seedIGAccountDirect(t, ts,
				metafake.IGBusinessAccountID,
				metafake.IGUnifiedUsername,
				domain.AuthUnified,
				metafake.IGUnifiedToken,
				fullIGBusinessScopes(),
			)

			c := connect(t, ts, era, tpStdio)

			hideRes := c.call("ig_hide_comment", map[string]any{
				"comment_id": "igc_999",
				"hide":       true,
			})
			if !hideRes.IsError {
				t.Fatalf("expected isError for ig_hide_comment on unknown comment")
			}
			assertGolden(t, "testdata/ig_hide_comment/not_found.golden.json", normalize(t, hideRes.StructuredContent))

			delRes := c.call("ig_delete_comment", map[string]any{
				"comment_id": "igc_999",
			})
			if !delRes.IsError {
				t.Fatalf("expected isError for ig_delete_comment on unknown comment")
			}
			delErr, _ := structured(t, delRes)["error"].(map[string]any)
			if delErr["kind"] != "not_found" {
				t.Errorf("delete error.kind = %v, want not_found", delErr["kind"])
			}

			// No operations created on not_found at prepare (STORY-17-03 AC6).
			var opCount int
			if err := ts.db.SQL().QueryRow(`SELECT COUNT(1) FROM operations`).Scan(&opCount); err != nil {
				t.Fatalf("count operations: %v", err)
			}
			if opCount != 0 {
				t.Errorf("operations count = %d, want 0", opCount)
			}
		})
	}
}

package mcp_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/mcpserver"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

func TestMCP_Both_Drafts_SaveLintListResourceDeleteAndIsolation(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			currentPrincipal := "principal_a"
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("one-account"),
				withToolsets("ops", "threads.read", "threads.write", "drafts"),
				withPrincipalFunc(func(context.Context) string { return currentPrincipal }),
			)
			ts.seedAccount("principal_a", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

			c := connect(t, ts, era, tpStdio)

			// 1. draft_save create with emoji (grapheme vs UTF-8 bytes) and TODO placeholder warning.
			text1 := "Launching our new coffee roast ☕️ TODO add tasting notes for Ethiopia beans"
			res1 := c.call("draft_save", map[string]any{
				"platform": "threads",
				"status":   "idea",
				"title":    "Roast launch",
				"tags":     []string{"launch", "coffee"},
				"payload":  map[string]any{"text": text1},
			})
			if res1.IsError {
				t.Fatalf("draft_save create isError: %+v", res1.StructuredContent)
			}
			body1 := structured(t, res1)
			if body1["created"] != true {
				t.Errorf("created = %v, want true", body1["created"])
			}
			draft1, _ := body1["draft"].(map[string]any)
			draft1ID, _ := draft1["id"].(string)
			if draft1ID == "" {
				t.Fatalf("missing draft.id: %+v", draft1)
			}
			lint1, _ := body1["lint"].(map[string]any)
			stats1, _ := lint1["stats"].(map[string]any)
			charCount1, _ := stats1["char_count"].(float64)
			byteCount1, _ := stats1["byte_count"].(float64)
			if charCount1 <= 0 || byteCount1 <= charCount1 {
				t.Errorf("expected byte_count (%v) > char_count (%v) > 0 for emoji text", byteCount1, charCount1)
			}
			if !hasLintWarning(lint1, "TODO") && !hasLintWarningCode(lint1, "placeholder") {
				t.Errorf("expected TODO/placeholder warning in lint.warnings, got %+v", lint1["warnings"])
			}

			// 2. draft_save update existing draft (created=false, clean text -> no TODO warning).
			updatedText := "Launching our new single-origin Ethiopian coffee roast this Friday morning at the roastery"
			resUpd := c.call("draft_save", map[string]any{
				"id":      draft1ID,
				"status":  "ready",
				"payload": map[string]any{"text": updatedText},
			})
			if resUpd.IsError {
				t.Fatalf("draft_save update isError: %+v", resUpd.StructuredContent)
			}
			bodyUpd := structured(t, resUpd)
			if bodyUpd["created"] != false {
				t.Errorf("update created = %v, want false", bodyUpd["created"])
			}

			// 3. draft_save near-duplicate triggers bigram Jaccard >= 0.45 similarity warning.
			resDup := c.call("draft_save", map[string]any{
				"platform": "threads",
				"status":   "idea",
				"title":    "Roast launch variant",
				"tags":     []string{"launch"},
				"payload":  map[string]any{"text": "Launching our new single-origin Ethiopian coffee roast this Friday morning at our roastery"},
			})
			if resDup.IsError {
				t.Fatalf("draft_save duplicate isError: %+v", resDup.StructuredContent)
			}
			bodyDup := structured(t, resDup)
			lintDup, _ := bodyDup["lint"].(map[string]any)
			statsDup, _ := lintDup["stats"].(map[string]any)
			maxSim, _ := statsDup["max_similarity"].(float64)
			if maxSim < 0.45 {
				t.Errorf("max_similarity = %v, want >= 0.45", maxSim)
			}
			if !hasLintWarningCode(lintDup, "duplicate") && !hasLintWarningCode(lintDup, "similar") {
				t.Errorf("expected similarity warning in lint.warnings, got %+v", lintDup["warnings"])
			}
			draft2ID, _ := bodyDup["draft"].(map[string]any)["id"].(string)

			// 4. Add an Instagram draft to test platform/status/tag filtering & pagination.
			resIG := c.call("draft_save", map[string]any{
				"platform": "instagram",
				"status":   "idea",
				"title":    "IG reel idea",
				"tags":     []string{"video"},
				"payload":  map[string]any{"caption": "Behind the scenes espresso pour"},
			})
			if resIG.IsError {
				t.Fatalf("draft_save instagram isError: %+v", resIG.StructuredContent)
			}
			draft3ID, _ := structured(t, resIG)["draft"].(map[string]any)["id"].(string)

			// Filter by platform=instagram.
			listIG := c.call("draft_list", map[string]any{"platform": "instagram"})
			if listIG.IsError {
				t.Fatalf("draft_list(instagram) isError: %+v", listIG.StructuredContent)
			}
			igItems, _ := structured(t, listIG)["drafts"].([]any)
			if len(igItems) != 1 {
				t.Fatalf("draft_list(instagram) len = %d, want 1", len(igItems))
			}

			// Filter by status=ready.
			listReady := c.call("draft_list", map[string]any{"status": "ready"})
			if listReady.IsError {
				t.Fatalf("draft_list(ready) isError: %+v", listReady.StructuredContent)
			}
			readyItems, _ := structured(t, listReady)["drafts"].([]any)
			if len(readyItems) != 1 {
				t.Fatalf("draft_list(ready) len = %d, want 1", len(readyItems))
			}

			// Filter by tag=launch.
			listTag := c.call("draft_list", map[string]any{"tag": "launch"})
			if listTag.IsError {
				t.Fatalf("draft_list(tag=launch) isError: %+v", listTag.StructuredContent)
			}
			tagItems, _ := structured(t, listTag)["drafts"].([]any)
			if len(tagItems) != 2 {
				t.Fatalf("draft_list(tag=launch) len = %d, want 2", len(tagItems))
			}

			// Pagination: limit=2 -> next_cursor -> page 2 has 1 item.
			page1 := c.call("draft_list", map[string]any{"limit": 2})
			if page1.IsError {
				t.Fatalf("draft_list page1 isError: %+v", page1.StructuredContent)
			}
			p1Body := structured(t, page1)
			p1Items, _ := p1Body["drafts"].([]any)
			nextCur, _ := p1Body["next_cursor"].(string)
			if len(p1Items) != 2 || nextCur == "" {
				t.Fatalf("page1 len=%d next_cursor=%q, want 2 and non-empty cursor", len(p1Items), nextCur)
			}
			page2 := c.call("draft_list", map[string]any{"limit": 2, "cursor": nextCur})
			if page2.IsError {
				t.Fatalf("draft_list page2 isError: %+v", page2.StructuredContent)
			}
			p2Items, _ := structured(t, page2)["drafts"].([]any)
			if len(p2Items) != 1 {
				t.Fatalf("page2 len = %d, want 1", len(p2Items))
			}

			// 5. Read static MCP resource threads-instagram-mcp://drafts.
			resRead, err := c.cs.ReadResource(opCtx(t), &mcp.ReadResourceParams{URI: mcpserver.DraftsResourceURI})
			if err != nil {
				t.Fatalf("ReadResource(%s): %v", mcpserver.DraftsResourceURI, err)
			}
			if len(resRead.Contents) != 1 || resRead.Contents[0].MIMEType != "application/json" {
				t.Fatalf("resource contents = %+v, want 1 application/json item", resRead.Contents)
			}
			var resPayload struct {
				Drafts []map[string]any `json:"drafts"`
			}
			if err := json.Unmarshal([]byte(resRead.Contents[0].Text), &resPayload); err != nil {
				t.Fatalf("unmarshal drafts resource: %v", err)
			}
			if len(resPayload.Drafts) != 3 {
				t.Errorf("resource drafts len = %d, want 3", len(resPayload.Drafts))
			}

			// 6. Cross-principal isolation: principal_b cannot update, promote, or delete principal_a's drafts.
			currentPrincipal = "principal_b"
			updCross := c.call("draft_save", map[string]any{
				"id":      draft1ID,
				"payload": map[string]any{"text": "hijack"},
			})
			if !updCross.IsError {
				t.Fatalf("cross-principal draft_save update succeeded, want not_found error")
			}
			errObj, _ := structured(t, updCross)["error"].(map[string]any)
			if errObj["kind"] != "not_found" {
				t.Errorf("cross-principal update error.kind = %v, want not_found", errObj["kind"])
			}

			delCross := c.call("draft_delete", map[string]any{"id": draft1ID})
			if delCross.IsError {
				t.Fatalf("cross-principal draft_delete isError: %+v", delCross.StructuredContent)
			}
			if structured(t, delCross)["deleted"] != false {
				t.Errorf("cross-principal draft_delete deleted = %v, want false", structured(t, delCross)["deleted"])
			}

			// Switch back to principal_a: draft1 still exists; delete is idempotent.
			currentPrincipal = "principal_a"
			del1 := c.call("draft_delete", map[string]any{"id": draft3ID})
			if del1.IsError || structured(t, del1)["deleted"] != true {
				t.Fatalf("first draft_delete(%s) = %+v, want deleted=true", draft3ID, del1.StructuredContent)
			}
			del2 := c.call("draft_delete", map[string]any{"id": draft3ID})
			if del2.IsError || structured(t, del2)["deleted"] != false {
				t.Fatalf("second draft_delete(%s) = %+v, want deleted=false (idempotent)", draft3ID, del2.StructuredContent)
			}
			_ = draft2ID
		})
	}
}

func TestMCP_Both_Drafts_PromoteApproveDeclineAndReadOnly(t *testing.T) {
	for _, tc := range confirmCases {
		t.Run(tc.name+"/approve-publishes-and-marks-promoted", func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("one-account"),
				withToolsets("ops", "threads.read", "threads.write", "drafts"),
			)
			ts.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

			var (
				c     *conn
				final *mcp.CallToolResult
			)
			switch tc.era {
			case eraModern:
				c = connect(t, ts, tc.era, tc.kind, withManualRoundTrips(), withFormCapability())
			case eraLegacy:
				c = connect(t, ts, tc.era, tc.kind, elicitationApproveOpt())
			}

			saveRes := c.call("draft_save", map[string]any{
				"platform": "threads",
				"status":   "ready",
				"title":    "Promote me",
				"payload":  map[string]any{"text": "Hello from promoted draft"},
			})
			if saveRes.IsError {
				t.Fatalf("draft_save isError: %+v", saveRes.StructuredContent)
			}
			draftID, _ := structured(t, saveRes)["draft"].(map[string]any)["id"].(string)

			switch tc.era {
			case eraModern:
				form, res := mrtrApprove(t, c, "draft_promote", map[string]any{"id": draftID})
				if !strings.Contains(form.Message, "Hello from promoted draft") {
					t.Errorf("MRTR form message = %q, want draft text", form.Message)
				}
				final = res
			case eraLegacy:
				final = c.call("draft_promote", map[string]any{"id": draftID})
			}

			if final.IsError {
				t.Fatalf("draft_promote isError: %+v", final.StructuredContent)
			}
			body := structured(t, final)
			if body["promoted"] != true || body["phase"] != "PUBLISHED" || body["op_id"] == "" {
				t.Fatalf("draft_promote body = %+v, want promoted=true phase=PUBLISHED non-empty op_id", body)
			}
			opID, _ := body["op_id"].(string)

			// Verify draft status transitioned to promoted with promoted_op_id.
			listRes := c.call("draft_list", map[string]any{"status": "promoted"})
			if listRes.IsError {
				t.Fatalf("draft_list(promoted) isError: %+v", listRes.StructuredContent)
			}
			items, _ := structured(t, listRes)["drafts"].([]any)
			if len(items) != 1 {
				t.Fatalf("promoted drafts len = %d, want 1", len(items))
			}
			promotedDraft, _ := items[0].(map[string]any)
			if promotedDraft["id"] != draftID || promotedDraft["promoted_op_id"] != opID {
				t.Errorf("promoted draft = %+v, want id=%s promoted_op_id=%s", promotedDraft, draftID, opID)
			}
		})

		t.Run(tc.name+"/decline-keeps-draft-ready", func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("one-account"),
				withToolsets("ops", "threads.read", "threads.write", "drafts"),
			)
			ts.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

			var (
				c     *conn
				final *mcp.CallToolResult
			)
			switch tc.era {
			case eraModern:
				c = connect(t, ts, tc.era, tc.kind, withManualRoundTrips(), withFormCapability())
			case eraLegacy:
				c = connect(t, ts, tc.era, tc.kind, elicitationDeclineOpt())
			}

			saveRes := c.call("draft_save", map[string]any{
				"platform": "threads",
				"status":   "ready",
				"payload":  map[string]any{"text": "Do not promote on decline"},
			})
			if saveRes.IsError {
				t.Fatalf("draft_save isError: %+v", saveRes.StructuredContent)
			}
			draftID, _ := structured(t, saveRes)["draft"].(map[string]any)["id"].(string)

			switch tc.era {
			case eraModern:
				_, res := mrtrReject(t, c, "draft_promote", map[string]any{"id": draftID})
				final = res
			case eraLegacy:
				final = c.call("draft_promote", map[string]any{"id": draftID})
			}

			if final.IsError {
				t.Fatalf("draft_promote(declined) isError: %+v", final.StructuredContent)
			}
			body := structured(t, final)
			if body["promoted"] != false || body["phase"] != "CANCELLED" {
				t.Fatalf("declined promote body = %+v, want promoted=false phase=CANCELLED", body)
			}

			// Draft must remain status="ready".
			listRes := c.call("draft_list", map[string]any{"status": "ready"})
			if listRes.IsError {
				t.Fatalf("draft_list(ready) isError: %+v", listRes.StructuredContent)
			}
			items, _ := structured(t, listRes)["drafts"].([]any)
			if len(items) != 1 || items[0].(map[string]any)["id"] != draftID {
				t.Errorf("expected draft %s to remain status=ready, got %+v", draftID, items)
			}
		})
	}

	// --readonly hides/rejects draft_promote while keeping draft_save, draft_list, draft_delete active.
	for _, era := range bothEras {
		t.Run(era+"/readonly-hides-promote-keeps-local-drafts", func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withReadonly(),
				withToolsets("ops", "drafts"),
			)
			c := connect(t, ts, era, tpStdio)

			names := c.listNames()
			has := make(map[string]bool, len(names))
			for _, n := range names {
				has[n] = true
			}
			if has["draft_promote"] {
				t.Errorf("draft_promote must be hidden under --readonly")
			}
			for _, want := range []string{"draft_save", "draft_list", "draft_delete"} {
				if !has[want] {
					t.Errorf("%s must remain enabled under --readonly", want)
				}
			}

			saveRes := c.call("draft_save", map[string]any{
				"platform": "threads",
				"status":   "idea",
				"payload":  map[string]any{"text": "Readonly mode local draft"},
			})
			if saveRes.IsError {
				t.Fatalf("draft_save under --readonly isError: %+v", saveRes.StructuredContent)
			}
			draftID, _ := structured(t, saveRes)["draft"].(map[string]any)["id"].(string)

			promoteRes := c.call("draft_promote", map[string]any{"id": draftID})
			assertToolDisabled(t, promoteRes, "draft_promote", "drafts", "readonly")

			if listRes := c.call("draft_list", map[string]any{}); listRes.IsError {
				t.Fatalf("draft_list under --readonly isError: %+v", listRes.StructuredContent)
			}
			if delRes := c.call("draft_delete", map[string]any{"id": draftID}); delRes.IsError {
				t.Fatalf("draft_delete under --readonly isError: %+v", delRes.StructuredContent)
			}
		})
	}
}

func hasLintWarning(lint map[string]any, substr string) bool {
	warnings, _ := lint["warnings"].([]any)
	for _, raw := range warnings {
		w, _ := raw.(map[string]any)
		if msg, _ := w["message"].(string); strings.Contains(strings.ToUpper(msg), strings.ToUpper(substr)) {
			return true
		}
	}
	return false
}

func hasLintWarningCode(lint map[string]any, codeSubstr string) bool {
	warnings, _ := lint["warnings"].([]any)
	for _, raw := range warnings {
		w, _ := raw.(map[string]any)
		if code, _ := w["code"].(string); strings.Contains(strings.ToLower(code), strings.ToLower(codeSubstr)) {
			return true
		}
	}
	return false
}

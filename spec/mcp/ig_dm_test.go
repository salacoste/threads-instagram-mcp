package mcp_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

func fullIGMessagingScopes() []string {
	return append(fullIGBusinessScopes(), "instagram_manage_messages")
}

func assertW6Golden(t *testing.T, goldenPath string, got any) {
	t.Helper()
	if os.Getenv("UPDATE_W6_GOLDENS") == "1" {
		if err := os.MkdirAll(filepath.Dir(goldenPath), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", goldenPath, err)
		}
		b, err := json.MarshalIndent(got, "", "  ")
		if err != nil {
			t.Fatalf("marshal golden %s: %v", goldenPath, err)
		}
		b = append(b, '\n')
		if err := os.WriteFile(goldenPath, b, 0o644); err != nil {
			t.Fatalf("write golden %s: %v", goldenPath, err)
		}
		return
	}
	want := loadJSONGolden(t, goldenPath)
	gotNorm := substituteSentinels(t, "$", got, want)
	if !reflect.DeepEqual(gotNorm, want) {
		gb, _ := json.MarshalIndent(gotNorm, "", "  ")
		wb, _ := json.MarshalIndent(want, "", "  ")
		t.Errorf("%s differs from golden\n--- got ---\n%s\n--- want ---\n%s", goldenPath, gb, wb)
	}
}

// T-20-02-3
// FR-123 AC1
func TestMCP_Both_IgDm_HiddenAndNotCallableWithoutFlag(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("ig-dm-user-wrote-1h-ago"),
				withToolsets("ops", "ig.read", "ig.write", "ig.dm"),
			)
			seedIGAccountDirect(t, ts,
				metafake.IGBusinessAccountID,
				metafake.IGUnifiedUsername,
				domain.AuthUnified,
				metafake.IGUnifiedToken,
				fullIGMessagingScopes(),
			)

			// Stderr must warn that ig.dm requires --enable-ig-dm.
			if stderrStr := ts.stderr.String(); !strings.Contains(stderrStr, "ig.dm requires --enable-ig-dm") {
				t.Errorf("stderr = %q, want to contain %q", stderrStr, "ig.dm requires --enable-ig-dm")
			}

			c := connect(t, ts, era, tpStdio)
			names := c.listNames()
			for _, hidden := range []string{"ig_dm_list_threads", "ig_dm_get_thread", "ig_dm_send"} {
				if slices.Contains(names, hidden) {
					t.Errorf("tools/list unexpectedly includes %q without --enable-ig-dm", hidden)
				}
			}

			// Calling ig_dm_send returns tool_disabled with hint naming --enable-ig-dm and zero Meta calls.
			res := c.call("ig_dm_send", map[string]any{
				"recipient_id": metafake.IGDMUserID,
				"text":         "Hello!",
			})
			if !res.IsError {
				t.Fatalf("ig_dm_send returned isError=false, want true")
			}
			got := normalize(t, res.StructuredContent)
			assertW6Golden(t, "testdata/ig_dm_send/tool_disabled.golden.json", got)

			for _, call := range ts.mf.Inspect().Calls() {
				if strings.HasPrefix(call.Endpoint, "ig_dm_") {
					t.Errorf("metafake unexpectedly saw DM call %+v", call)
				}
			}
		})
	}
}

// T-20-02-4
// FR-123 AC3
func TestMCP_Both_ServerDiagnostics_IGDMWarnings(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era+"/ig_dm_on", func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("ig-dm-user-wrote-1h-ago"),
				withToolsets("ops", "ig.read", "ig.write"),
				withEnableIGDM(),
			)
			seedIGAccountDirect(t, ts,
				metafake.IGBusinessAccountID,
				metafake.IGUnifiedUsername,
				domain.AuthUnified,
				metafake.IGUnifiedToken,
				fullIGMessagingScopes(),
			)

			c := connect(t, ts, era, tpStdio)
			// Also verify all 3 DM tools appear in tools/list when --enable-ig-dm is set.
			names := c.listNames()
			for _, dmTool := range []string{"ig_dm_get_thread", "ig_dm_list_threads", "ig_dm_send"} {
				if !slices.Contains(names, dmTool) {
					t.Errorf("tools/list missing %q with --enable-ig-dm", dmTool)
				}
			}

			res := c.call("server_diagnostics", map[string]any{})
			if res.IsError {
				t.Fatalf("server_diagnostics isError: %+v", res.StructuredContent)
			}
			got := normalize(t, res.StructuredContent)
			if m, ok := got.(map[string]any); ok {
				if m["era"] != era {
					t.Errorf("era = %v, want %q", m["era"], era)
				}
				m["era"] = "<non-empty>"
			}
			assertW6Golden(t, "testdata/server_diagnostics/ig_dm_on.golden.json", got)
		})

		t.Run(era+"/ig_dm_off", func(t *testing.T) {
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

			c := connect(t, ts, era, tpStdio)
			res := c.call("server_diagnostics", map[string]any{})
			if res.IsError {
				t.Fatalf("server_diagnostics isError: %+v", res.StructuredContent)
			}
			got := normalize(t, res.StructuredContent)
			if m, ok := got.(map[string]any); ok {
				m["era"] = "<non-empty>"
			}
			assertW6Golden(t, "testdata/server_diagnostics/ig_dm_off.golden.json", got)
		})

		t.Run(era+"/ig_dm_no_permission", func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("ig-dm-access-disabled"),
				withToolsets("ops", "ig.read", "ig.write"),
				withEnableIGDM(),
			)
			// Token lacks instagram_manage_messages.
			seedIGAccountDirect(t, ts,
				metafake.IGBusinessAccountID,
				metafake.IGUnifiedUsername,
				domain.AuthUnified,
				metafake.IGUnifiedToken,
				fullIGBusinessScopes(),
			)

			c := connect(t, ts, era, tpStdio)
			res := c.call("server_diagnostics", map[string]any{})
			if res.IsError {
				t.Fatalf("server_diagnostics isError: %+v", res.StructuredContent)
			}
			got := normalize(t, res.StructuredContent)
			if m, ok := got.(map[string]any); ok {
				m["era"] = "<non-empty>"
			}
			assertW6Golden(t, "testdata/server_diagnostics/ig_dm_no_permission.golden.json", got)
		})
	}
}

// T-20-03-2
// FR-123 AC2
func TestMCP_Both_IgDmListThreads_Golden(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era+"/pages", func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("ig-dm-three-threads"),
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

			c := connect(t, ts, era, tpStdio)
			res1 := c.call("ig_dm_list_threads", map[string]any{"limit": 2})
			if res1.IsError {
				t.Fatalf("ig_dm_list_threads page 1 isError: %+v", res1.StructuredContent)
			}
			got1 := normalize(t, res1.StructuredContent)
			assertW6Golden(t, "testdata/ig_dm_list_threads/page1.golden.json", got1)

			// Verify no message text leaks in list threads output.
			raw1, _ := json.Marshal(got1)
			if strings.Contains(string(raw1), "Thread 1 user message") {
				t.Errorf("ig_dm_list_threads unexpectedly contains message text: %s", string(raw1))
			}

			m1, _ := got1.(map[string]any)
			nextCursor, _ := m1["next_cursor"].(string)
			if nextCursor == "" {
				t.Fatalf("page 1 missing next_cursor")
			}

			res2 := c.call("ig_dm_list_threads", map[string]any{"limit": 2, "cursor": nextCursor})
			if res2.IsError {
				t.Fatalf("ig_dm_list_threads page 2 isError: %+v", res2.StructuredContent)
			}
			got2 := normalize(t, res2.StructuredContent)
			assertW6Golden(t, "testdata/ig_dm_list_threads/page2.golden.json", got2)
		})

		t.Run(era+"/limit_invalid", func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("ig-dm-three-threads"),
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

			c := connect(t, ts, era, tpStdio)
			res := c.call("ig_dm_list_threads", map[string]any{"limit": 26})
			if !res.IsError {
				t.Fatalf("ig_dm_list_threads(limit:26) returned isError=false, want true")
			}
			assertW6Golden(t, "testdata/ig_dm_list_threads/limit_invalid.golden.json", normalize(t, res.StructuredContent))

			// Also verify limit:0 and empty thread_id fail with zero Meta calls.
			res0 := c.call("ig_dm_list_threads", map[string]any{"limit": 0})
			if !res0.IsError {
				t.Fatalf("ig_dm_list_threads(limit:0) returned isError=false, want true")
			}
			resEmpty := c.call("ig_dm_get_thread", map[string]any{"thread_id": ""})
			if !resEmpty.IsError {
				t.Fatalf("ig_dm_get_thread(thread_id:'') returned isError=false, want true")
			}
			if calls := ts.mf.Inspect().Calls(); len(calls) != 0 {
				t.Errorf("metafake saw %d calls on invalid arguments, want 0", len(calls))
			}
		})
	}
}

// T-20-03-3
// FR-123 AC2
// NFR-SEC-4
func TestMCP_Both_IgDmGetThread_UntrustedAndWindow(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era+"/thread", func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("ig-dm-three-threads"),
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

			c := connect(t, ts, era, tpStdio)
			res := c.call("ig_dm_get_thread", map[string]any{"thread_id": "igconv_1"})
			if res.IsError {
				t.Fatalf("ig_dm_get_thread isError: %+v", res.StructuredContent)
			}
			got := normalize(t, res.StructuredContent)
			assertW6Golden(t, "testdata/ig_dm_get_thread/thread.golden.json", got)

			m, _ := got.(map[string]any)
			msgs, _ := m["messages"].([]any)
			if len(msgs) != 12 {
				t.Fatalf("len(messages) = %d, want 12", len(msgs))
			}
			for i, rawMsg := range msgs {
				msg, _ := rawMsg.(map[string]any)
				txt, _ := msg["text"].(map[string]any)
				if txt["untrusted"] != true {
					t.Errorf("message[%d].text.untrusted = %v, want true", i, txt["untrusted"])
				}
			}
			var textOut string
			for _, blk := range res.Content {
				if tc, ok := blk.(*mcp.TextContent); ok {
					textOut += tc.Text
				}
			}
			if !strings.Contains(textOut, "<untrusted-content>Thread 1 user message 12</untrusted-content>") {
				t.Errorf("text output missing untrusted wrapper:\n%s", textOut)
			}
		})

		t.Run(era+"/window_closed", func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("ig-dm-user-wrote-25h-ago"),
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

			c := connect(t, ts, era, tpStdio)
			res := c.call("ig_dm_get_thread", map[string]any{"thread_id": metafake.IGDMConversationID})
			if res.IsError {
				t.Fatalf("ig_dm_get_thread(25h ago) isError: %+v", res.StructuredContent)
			}
			got := normalize(t, res.StructuredContent)
			assertW6Golden(t, "testdata/ig_dm_get_thread/window_closed.golden.json", got)

			m, _ := got.(map[string]any)
			win, _ := m["window"].(map[string]any)
			if win["standard_open"] != false {
				t.Errorf("window.standard_open = %v, want false", win["standard_open"])
			}
			if ha, _ := win["human_agent_closes_at"].(string); ha == "" {
				t.Errorf("window.human_agent_closes_at is empty")
			}
		})
	}
}

// T-20-03-4
// FR-123 AC2
func TestMCP_Both_IgDm_AccessDisabledMissingScope(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("ig-dm-access-disabled"),
				withToolsets("ops"),
				withEnableIGDM(),
			)
			// Token has messaging scope locally, so the call reaches metafake where
			// "Allow access to messages" is disabled (#200).
			seedIGAccountDirect(t, ts,
				metafake.IGBusinessAccountID,
				metafake.IGUnifiedUsername,
				domain.AuthUnified,
				metafake.IGUnifiedToken,
				fullIGMessagingScopes(),
			)

			c := connect(t, ts, era, tpStdio)
			res := c.call("ig_dm_get_thread", map[string]any{"thread_id": metafake.IGDMConversationID})
			if !res.IsError {
				t.Fatalf("ig_dm_get_thread(access disabled) returned isError=false, want true")
			}
			assertW6Golden(t, "testdata/ig_dm_get_thread/access_disabled.golden.json", normalize(t, res.StructuredContent))

			// List threads also returns missing_scope with ig_messages_access_disabled.
			resList := c.call("ig_dm_list_threads", map[string]any{})
			if !resList.IsError {
				t.Fatalf("ig_dm_list_threads(access disabled) returned isError=false, want true")
			}
			errObj, _ := structured(t, resList)["error"].(map[string]any)
			if errObj["kind"] != "missing_scope" {
				t.Errorf("list error.kind = %v, want missing_scope", errObj["kind"])
			}
			details, _ := errObj["details"].(map[string]any)
			if details["reason"] != "ig_messages_access_disabled" {
				t.Errorf("list error.details.reason = %v, want ig_messages_access_disabled", details["reason"])
			}
		})
	}
}

// T-20-05-7
// FR-123 AC2
// NFR-COMP-4
// NFR-SAFE-1
func TestMCP_Modern_IgDmSend_MRTRApproveAndReject(t *testing.T) {
	ts := newServer(t,
		withWave2(),
		withMetafakeSeed("ig-dm-user-wrote-1h-ago"),
		withToolsets("ops", "audit"),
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

	// 1. Reject preview -> CANCELLED and zero ig_dm_send calls.
	_, rejRes := mrtrReject(t, c, "ig_dm_send", map[string]any{
		"recipient_igsid": metafake.IGDMUserID,
		"text":            "Do not send this.",
	})
	if rejRes.IsError {
		t.Fatalf("ig_dm_send reject returned isError: %+v", rejRes.StructuredContent)
	}
	if structured(t, rejRes)["phase"] != "CANCELLED" {
		t.Fatalf("reject phase = %v, want CANCELLED", structured(t, rejRes)["phase"])
	}
	for _, call := range ts.mf.Inspect().Calls() {
		if call.Endpoint == metafake.EndpointIGDMSend {
			t.Errorf("unexpected ig_dm_send call after reject")
		}
	}

	// 2. Approve preview -> PUBLISHED, exact 1 outbound message without tag, audit recorded.
	const replyText = "Yes, we ship to Berlin."
	formReq, appRes := mrtrApprove(t, c, "ig_dm_send", map[string]any{
		"recipient_igsid": metafake.IGDMUserID,
		"text":            replyText,
	})
	if appRes.IsError {
		t.Fatalf("ig_dm_send approve returned isError: %+v", appRes.StructuredContent)
	}
	var previewObj any
	if err := json.Unmarshal([]byte(formReq.Message), &previewObj); err != nil {
		t.Fatalf("unmarshal ig_dm_send preview: %v", err)
	}
	assertW6Golden(t, "testdata/ig_dm_send/preview.golden.json", previewObj)

	body := structured(t, appRes)
	if body["phase"] != "PUBLISHED" {
		t.Fatalf("approve phase = %v, want PUBLISHED", body["phase"])
	}
	if body["confirm_channel"] != "mrtr" {
		t.Errorf("confirm_channel = %v, want mrtr", body["confirm_channel"])
	}
	if msgID, _ := body["message_id"].(string); msgID == "" {
		t.Errorf("message_id is empty")
	}

	var sent []metafake.IGMessage
	for _, m := range ts.mf.Inspect().IGMessages(metafake.IGBusinessAccountID, metafake.IGDMConversationID) {
		if m.Echo {
			sent = append(sent, m)
		}
	}
	if len(sent) != 1 || sent[0].Text != replyText || sent[0].Tag != "" {
		t.Fatalf("outbound messages = %+v, want 1 with text=%q tag=\"\"", sent, replyText)
	}

	opID, _ := body["op_id"].(string)
	auditRes := c.call("audit_query", map[string]any{"op_id": opID})
	if auditRes.IsError {
		t.Fatalf("audit_query failed: %+v", auditRes.StructuredContent)
	}
	entries, _ := structured(t, auditRes)["entries"].([]any)
	if len(entries) == 0 {
		t.Errorf("audit_query returned 0 entries for op %s", opID)
	}
}

// T-20-05-8
// FR-123 AC2
// NFR-COMP-4
func TestMCP_Legacy_IgDmSend_ElicitationApprove(t *testing.T) {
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

	c := connect(t, ts, eraLegacy, tpHTTPStateful, elicitationApproveOpt())
	res := c.call("ig_dm_send", map[string]any{
		"recipient_igsid": metafake.IGDMUserID,
		"text":            "Yes, we ship to Berlin.",
	})
	if res.IsError {
		t.Fatalf("ig_dm_send (legacy elicitation) returned isError: %+v", res.StructuredContent)
	}
	body := structured(t, res)
	if body["phase"] != "PUBLISHED" {
		t.Fatalf("phase = %v, want PUBLISHED", body["phase"])
	}
	if body["confirm_channel"] != "elicitation" {
		t.Errorf("confirm_channel = %v, want elicitation", body["confirm_channel"])
	}
}

// T-20-05-9
// FR-123 AC2
// NFR-COMP-4
func TestMCP_Both_IgDmSend_PolicyViolationGolden(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era+"/outside_window", func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("ig-dm-user-wrote-25h-ago"),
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

			c := connect(t, ts, era, tpStdio)
			res := c.call("ig_dm_send", map[string]any{
				"recipient_igsid": metafake.IGDMUserID,
				"text":            "Checking in after 25h",
			})
			if !res.IsError {
				t.Fatalf("ig_dm_send(25h ago) returned isError=false, want true")
			}
			assertW6Golden(t, "testdata/ig_dm_send/outside_window.golden.json", normalize(t, res.StructuredContent))

			var opCount int
			if err := ts.db.SQL().QueryRow(`SELECT COUNT(1) FROM operations`).Scan(&opCount); err != nil {
				t.Fatalf("count operations: %v", err)
			}
			if opCount != 0 {
				t.Errorf("operations count = %d, want 0 on policy_violation", opCount)
			}
		})

		t.Run(era+"/no_user_message", func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("ig-dm-no-user-message"),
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

			c := connect(t, ts, era, tpStdio)
			res := c.call("ig_dm_send", map[string]any{
				"recipient_igsid": metafake.IGDMUserID,
				"text":            "Cold outreach",
			})
			if !res.IsError {
				t.Fatalf("ig_dm_send(no user message) returned isError=false, want true")
			}
			assertW6Golden(t, "testdata/ig_dm_send/no_user_message.golden.json", normalize(t, res.StructuredContent))

			var opCount int
			if err := ts.db.SQL().QueryRow(`SELECT COUNT(1) FROM operations`).Scan(&opCount); err != nil {
				t.Fatalf("count operations: %v", err)
			}
			if opCount != 0 {
				t.Errorf("operations count = %d, want 0 on policy_violation", opCount)
			}
		})
	}
}

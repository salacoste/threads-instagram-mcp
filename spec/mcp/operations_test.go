package mcp_test

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

const disconnectAlicePreview = "Disconnect @alice and delete its stored tokens from this server."

// T-05-06-1
// FR-033 AC2
// FR-036 AC1
func TestMCP_Modern_AccountsDisconnect_MRTRApprove(t *testing.T) {
	transports := []struct {
		name string
		kind transportKind
	}{
		{"stdio", tpStdio},
		{"httpStateless", tpHTTPStateless},
	}

	for _, tp := range transports {
		t.Run(tp.name, func(t *testing.T) {
			ts := newServer(t, withMode("local"), withMetafakeSeed("one-account"))
			ts.seedAccount("local", metafake.OneAccountID, "alice", metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

			c := connect(t, ts, eraModern, tp.kind, withManualRoundTrips(), withFormCapability())

			r1 := c.call("accounts_disconnect", map[string]any{"account": "@alice"})
			if !r1.NeedsInput() {
				t.Fatalf("round 1 did not request input: %+v", r1)
			}
			formReq, ok := r1.InputRequests["form"].(*mcp.ElicitParams)
			if !ok {
				t.Fatalf("round 1 input request is not *mcp.ElicitParams: %+v", r1.InputRequests)
			}
			if formReq.Message != disconnectAlicePreview {
				t.Errorf("preview = %q, want %q", formReq.Message, disconnectAlicePreview)
			}
			if r1.RequestState == "" {
				t.Fatalf("round 1 returned empty requestState")
			}

			r2, err := c.cs.CallTool(opCtx(t), &mcp.CallToolParams{
				Name:         "accounts_disconnect",
				Arguments:    map[string]any{"account": "@alice"},
				RequestState: r1.RequestState,
				InputResponses: mcp.InputResponseMap{
					"form": &mcp.ElicitResult{Action: "accept", Content: map[string]any{"decision": "approve"}},
				},
			})
			if err != nil {
				t.Fatalf("round 2 CallTool: %v", err)
			}
			if r2.IsError {
				t.Fatalf("round 2 returned isError: %+v", r2.StructuredContent)
			}
			body := structured(t, r2)
			if body["status"] != accounts.StatusDisconnected {
				t.Errorf("status = %v, want disconnected", body["status"])
			}

			listRes := c.call("accounts_list", map[string]any{})
			if items := structured(t, listRes)["items"].([]any); len(items) != 0 {
				t.Errorf("accounts_list after disconnect = %+v, want empty", items)
			}
		})
	}
}

// T-05-06-2
// FR-038 AC1
func TestMCP_Modern_AccountsDisconnect_MRTRRejectAndReplay(t *testing.T) {
	ts := newServer(t, withMode("local"), withMetafakeSeed("one-account"))
	ts.seedAccount("local", metafake.OneAccountID, "alice", metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

	c := connect(t, ts, eraModern, tpStdio, withManualRoundTrips(), withFormCapability())
	r1 := c.call("accounts_disconnect", map[string]any{"account": "@alice"})
	if !r1.NeedsInput() {
		t.Fatalf("round 1 did not request input: %+v", r1)
	}

	rej, err := c.cs.CallTool(opCtx(t), &mcp.CallToolParams{
		Name:         "accounts_disconnect",
		Arguments:    map[string]any{"account": "@alice"},
		RequestState: r1.RequestState,
		InputResponses: mcp.InputResponseMap{
			"form": &mcp.ElicitResult{Action: "accept", Content: map[string]any{"decision": "reject"}},
		},
	})
	if err != nil {
		t.Fatalf("reject round 2: %v", err)
	}
	if rej.IsError {
		t.Fatalf("human reject should be non-error, got %+v", rej.StructuredContent)
	}
	rejBody := structured(t, rej)
	if rejBody["phase"] != "CANCELLED" || rejBody["reason"] != "rejected_by_human" {
		t.Fatalf("reject body = %+v, want phase=CANCELLED reason=rejected_by_human", rejBody)
	}
	opID, _ := rejBody["op_id"].(string)

	// @alice is still listed.
	if items := structured(t, c.call("accounts_list", map[string]any{}))["items"].([]any); len(items) != 1 {
		t.Fatalf("expected @alice to remain listed after reject, got %+v", items)
	}

	// operation_get shows event actor human:local.
	opRes := c.call("operation_get", map[string]any{"op_id": opID})
	if opRes.IsError {
		t.Fatalf("operation_get error: %+v", opRes.StructuredContent)
	}
	events, _ := structured(t, opRes)["events"].([]any)
	foundHumanActor := false
	for _, raw := range events {
		ev := raw.(map[string]any)
		if ev["actor"] == "human:local" && ev["to"] == "CANCELLED" {
			foundHumanActor = true
		}
	}
	if !foundHumanActor {
		t.Errorf("operation_get events = %+v, want event with actor=human:local to=CANCELLED", events)
	}

	// Replaying the same requestState with approve returns confirmation_mismatch.
	replay, err := c.cs.CallTool(opCtx(t), &mcp.CallToolParams{
		Name:         "accounts_disconnect",
		Arguments:    map[string]any{"account": "@alice"},
		RequestState: r1.RequestState,
		InputResponses: mcp.InputResponseMap{
			"form": &mcp.ElicitResult{Action: "accept", Content: map[string]any{"decision": "approve"}},
		},
	})
	if err != nil {
		t.Fatalf("replay CallTool: %v", err)
	}
	if !replay.IsError || structured(t, replay)["error"].(map[string]any)["kind"] != "confirmation_mismatch" {
		t.Fatalf("replay = %+v, want confirmation_mismatch", replay.StructuredContent)
	}
	if items := structured(t, c.call("accounts_list", map[string]any{}))["items"].([]any); len(items) != 1 {
		t.Fatalf("expected @alice to remain listed after replay")
	}
}

// T-05-06-3
// FR-033 AC2
func TestMCP_Legacy_AccountsDisconnect_ElicitationAccept(t *testing.T) {
	transports := []struct {
		name string
		kind transportKind
	}{
		{"stdio", tpStdio},
		{"httpStateful", tpHTTPStateful},
	}

	for _, tp := range transports {
		t.Run(tp.name, func(t *testing.T) {
			ts := newServer(t, withMode("local"), withMetafakeSeed("one-account"))
			ts.seedAccount("local", metafake.OneAccountID, "alice", metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

			var mu sync.Mutex
			elicits := 0
			c := connect(t, ts, eraLegacy, tp.kind, withElicitation(
				func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
					mu.Lock()
					elicits++
					mu.Unlock()
					if req.Params.Message != disconnectAlicePreview {
						t.Errorf("elicitation message = %q, want %q", req.Params.Message, disconnectAlicePreview)
					}
					return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"decision": "approve"}}, nil
				},
			))

			res := c.call("accounts_disconnect", map[string]any{"account": "@alice"})
			if res.IsError {
				t.Fatalf("accounts_disconnect returned isError: %+v", res.StructuredContent)
			}
			if structured(t, res)["status"] != accounts.StatusDisconnected {
				t.Errorf("status = %v, want disconnected", structured(t, res)["status"])
			}
			mu.Lock()
			gotElicits := elicits
			mu.Unlock()
			if gotElicits != 1 {
				t.Errorf("elicitation count = %d, want 1", gotElicits)
			}
			if items := structured(t, c.call("accounts_list", map[string]any{}))["items"].([]any); len(items) != 0 {
				t.Errorf("expected 0 accounts after disconnect, got %+v", items)
			}
		})
	}
}

// T-05-06-4
// FR-038 AC1
func TestMCP_Legacy_AccountsDisconnect_ElicitationDeclineCancel(t *testing.T) {
	for _, action := range []string{"decline", "cancel"} {
		t.Run(action, func(t *testing.T) {
			ts := newServer(t, withMode("local"), withMetafakeSeed("one-account"))
			ts.seedAccount("local", metafake.OneAccountID, "alice", metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

			c := connect(t, ts, eraLegacy, tpHTTPStateful, withElicitation(
				func(_ context.Context, _ *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
					return &mcp.ElicitResult{Action: action}, nil
				},
			))

			res := c.call("accounts_disconnect", map[string]any{"account": "@alice"})
			if res.IsError {
				t.Fatalf("action %s returned isError: %+v", action, res.StructuredContent)
			}
			if structured(t, res)["phase"] != "CANCELLED" {
				t.Errorf("phase = %v, want CANCELLED", structured(t, res)["phase"])
			}
			if items := structured(t, c.call("accounts_list", map[string]any{}))["items"].([]any); len(items) != 1 {
				t.Errorf("expected @alice to remain after %s", action)
			}
		})
	}
}

// T-05-06-5
// FR-036 AC1
// FR-033 AC3
func TestMCP_Both_AccountsDisconnect_NoFormClient_Deny(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			ts := newServer(t, withMode("local"), withToolCode(true), withMetafakeSeed("one-account"))
			ts.seedAccount("local", metafake.OneAccountID, "alice", metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

			c := connect(t, ts, era, tpStdio)
			res := c.call("accounts_disconnect", map[string]any{"account": "alice"})
			if !res.IsError {
				t.Fatalf("expected confirmation_denied error, got %+v", res.StructuredContent)
			}
			errObj := structured(t, res)["error"].(map[string]any)
			if errObj["kind"] != "confirmation_denied" {
				t.Errorf("error.kind = %v, want confirmation_denied", errObj["kind"])
			}
			details, _ := errObj["details"].(map[string]any)
			if details["reason"] != "destructive_requires_human" {
				t.Errorf("details.reason = %v, want destructive_requires_human", details["reason"])
			}
			if strings.Contains(ts.stderr.String(), "Confirmation code") {
				t.Errorf("no confirmation code may be printed to stderr for destructive op: %q", ts.stderr.String())
			}
			if items := structured(t, c.call("accounts_list", map[string]any{}))["items"].([]any); len(items) != 1 {
				t.Errorf("expected @alice to remain connected")
			}
		})
	}
}

// T-05-06-6
// FR-035 AC2
func TestMCP_Modern_AccountsDisconnect_TamperedRequestState(t *testing.T) {
	ts := newServer(t, withMode("local"), withMetafakeSeed("one-account"))
	ts.seedAccount("local", metafake.OneAccountID, "alice", metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

	c := connect(t, ts, eraModern, tpStdio, withManualRoundTrips(), withFormCapability())
	r1 := c.call("accounts_disconnect", map[string]any{"account": "@alice"})
	if !r1.NeedsInput() {
		t.Fatalf("round 1 did not request input")
	}

	tampered := r1.RequestState
	if tampered[len(tampered)-1] == 'A' {
		tampered = tampered[:len(tampered)-1] + "B"
	} else {
		tampered = tampered[:len(tampered)-1] + "A"
	}

	res, err := c.cs.CallTool(opCtx(t), &mcp.CallToolParams{
		Name:         "accounts_disconnect",
		Arguments:    map[string]any{"account": "@alice"},
		RequestState: tampered,
		InputResponses: mcp.InputResponseMap{
			"form": &mcp.ElicitResult{Action: "accept", Content: map[string]any{"decision": "approve"}},
		},
	})
	if err != nil {
		t.Fatalf("tampered round 2: %v", err)
	}
	if !res.IsError || structured(t, res)["error"].(map[string]any)["kind"] != "confirmation_mismatch" {
		t.Fatalf("tampered = %+v, want confirmation_mismatch", res.StructuredContent)
	}
	if items := structured(t, c.call("accounts_list", map[string]any{}))["items"].([]any); len(items) != 1 {
		t.Errorf("expected @alice to remain after tampered state")
	}
}

// T-05-06-7
// FR-035 AC1
func TestMCP_Modern_AccountsDisconnect_ArgsChangedBetweenRounds(t *testing.T) {
	ts := newServer(t, withMode("local"), withMetafakeSeed("two-accounts"))
	ts.seedAccount("local", metafake.OneAccountID, "alice", metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())
	ts.seedAccount("local", metafake.SecondAccountID, "bob", metafake.SecondAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

	c := connect(t, ts, eraModern, tpStdio, withManualRoundTrips(), withFormCapability())
	r1 := c.call("accounts_disconnect", map[string]any{"account": "@alice"})
	if !r1.NeedsInput() {
		t.Fatalf("round 1 did not request input")
	}

	res, err := c.cs.CallTool(opCtx(t), &mcp.CallToolParams{
		Name:         "accounts_disconnect",
		Arguments:    map[string]any{"account": "@bob"},
		RequestState: r1.RequestState,
		InputResponses: mcp.InputResponseMap{
			"form": &mcp.ElicitResult{Action: "accept", Content: map[string]any{"decision": "approve"}},
		},
	})
	if err != nil {
		t.Fatalf("round 2 with changed args: %v", err)
	}
	if !res.IsError || structured(t, res)["error"].(map[string]any)["kind"] != "confirmation_mismatch" {
		t.Fatalf("changed args = %+v, want confirmation_mismatch", res.StructuredContent)
	}
	if items := structured(t, c.call("accounts_list", map[string]any{}))["items"].([]any); len(items) != 2 {
		t.Errorf("expected both accounts to remain, got %d", len(items))
	}
}

// T-05-07-5
// T-05-07-6
// FR-037 AC2
// FR-036 AC1
func TestMCP_Both_OperationConfirm_ToolCodeAndDestructiveDenied(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			ts := newServer(t, withMode("local"), withToolCode(true))
			ctx := context.Background()

			writeOp, err := ts.opsSvc.Prepare(ctx, ops.PrepareInput{
				Principal: "local",
				AccountID: "acct_1",
				Intent:    domain.PostIntent{Text: "publish hello"},
				Preview:   "publish hello",
			})
			if err != nil {
				t.Fatalf("Prepare writeOp: %v", err)
			}
			destrOp, err := ts.opsSvc.Prepare(ctx, ops.PrepareInput{
				Principal: "local",
				AccountID: "acct_1",
				Intent:    domain.DisconnectIntent{Account: "alice", AccountID: "acct_1"},
				Preview:   "Disconnect @alice",
			})
			if err != nil {
				t.Fatalf("Prepare destrOp: %v", err)
			}

			reqRes, err := ts.opsSvc.RequestCode(ctx, "local", writeOp.ID, confirm.ModeLocal, true)
			if err != nil {
				t.Fatalf("RequestCode: %v", err)
			}
			stderrText := ts.stderr.String()
			idx := strings.LastIndex(stderrText, ": ")
			if idx == -1 {
				t.Fatalf("expected confirmation code on stderr, got %q", stderrText)
			}
			code := strings.TrimSpace(stderrText[idx+2:])
			if len(code) != 6 || strings.Contains(reqRes.Instruction, code) {
				t.Fatalf("invalid code %q or leaked into instruction %q", code, reqRes.Instruction)
			}

			c := connect(t, ts, era, tpStdio)

			// Destructive op denied via operation_confirm.
			destrRes := c.call("operation_confirm", map[string]any{"op_id": destrOp.ID, "code": "AAAAAA"})
			if !destrRes.IsError {
				t.Fatalf("expected confirmation_denied for destructive op")
			}
			destrErr := structured(t, destrRes)["error"].(map[string]any)
			if destrErr["kind"] != "confirmation_denied" {
				t.Errorf("destructive confirm error.kind = %v, want confirmation_denied", destrErr["kind"])
			}

			// Valid code approves write op without echoing the code.
			okRes := c.call("operation_confirm", map[string]any{"op_id": writeOp.ID, "code": code})
			if okRes.IsError {
				t.Fatalf("operation_confirm error: %+v", okRes.StructuredContent)
			}
			raw, _ := json.Marshal(okRes.StructuredContent)
			if strings.Contains(string(raw), code) {
				t.Fatalf("operation_confirm leaked code %q in response", code)
			}
			body := structured(t, okRes)
			if body["phase"] != "APPROVED" || body["confirm_channel"] != "tool_code" {
				t.Errorf("operation_confirm = %+v, want phase=APPROVED confirm_channel=tool_code", body)
			}

			// Single-use: replaying the same code fails.
			replayRes := c.call("operation_confirm", map[string]any{"op_id": writeOp.ID, "code": code})
			if !replayRes.IsError {
				t.Fatalf("expected error on code replay")
			}
		})
	}
}

// T-05-08-3
// FR-032 AC1
func TestMCP_Both_OperationGet_Prepared(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			ts := newServer(t, withWave1())
			op, err := ts.opsSvc.Prepare(context.Background(), ops.PrepareInput{
				Principal: "local",
				AccountID: "acct_1",
				Intent:    domain.PostIntent{Text: "draft post"},
				Preview:   "draft post",
			})
			if err != nil {
				t.Fatalf("Prepare: %v", err)
			}

			c := connect(t, ts, era, tpStdio)
			res := c.call("operation_get", map[string]any{"op_id": op.ID})
			if res.IsError {
				t.Fatalf("operation_get error: %+v", res.StructuredContent)
			}
			body := structured(t, res)
			if body["op_id"] != op.ID || body["phase"] != "PREPARED" || body["preview_text"] != "draft post" {
				t.Errorf("operation_get = %+v", body)
			}
			if events, _ := body["events"].([]any); len(events) == 0 {
				t.Errorf("expected at least 1 lifecycle event")
			}
		})
	}
}

// T-05-08-4
// FR-032 AC2
func TestMCP_Both_OperationsList_Filtered(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			ts := newServer(t, withWave1())
			ctx := context.Background()

			op1, err := ts.opsSvc.Prepare(ctx, ops.PrepareInput{
				Principal: "local", AccountID: "acct_a",
				Intent: domain.PostIntent{Text: "p1"}, Preview: "p1",
			})
			if err != nil {
				t.Fatalf("Prepare op1: %v", err)
			}
			ts.clk.Advance(time.Minute)
			op2, err := ts.opsSvc.Prepare(ctx, ops.PrepareInput{
				Principal: "local", AccountID: "acct_a",
				Intent: domain.PostIntent{Text: "p2"}, Preview: "p2",
			})
			if err != nil {
				t.Fatalf("Prepare op2: %v", err)
			}
			if _, err := ts.opsSvc.CancelForPrincipal(ctx, "local", op2.ID, ops.ActorAgent, "cancelled"); err != nil {
				t.Fatalf("Cancel op2: %v", err)
			}
			ts.clk.Advance(time.Minute)
			if _, err := ts.opsSvc.Prepare(ctx, ops.PrepareInput{
				Principal: "local", AccountID: "acct_b",
				Intent: domain.PostIntent{Text: "p3"}, Preview: "p3",
			}); err != nil {
				t.Fatalf("Prepare op3: %v", err)
			}

			c := connect(t, ts, era, tpStdio)
			res := c.call("operations_list", map[string]any{
				"phase":   []string{"PREPARED"},
				"account": "acct_a",
			})
			if res.IsError {
				t.Fatalf("operations_list error: %+v", res.StructuredContent)
			}
			items, _ := structured(t, res)["items"].([]any)
			if len(items) != 1 || items[0].(map[string]any)["op_id"] != op1.ID {
				t.Fatalf("filtered items = %+v, want [%s]", items, op1.ID)
			}

			// Pagination with limit=2 across all 3 ops.
			p1 := c.call("operations_list", map[string]any{"limit": 2})
			b1 := structured(t, p1)
			i1 := b1["items"].([]any)
			cursor, _ := b1["next_cursor"].(string)
			if len(i1) != 2 || cursor == "" {
				t.Fatalf("page 1 = %+v, want 2 items + next_cursor", b1)
			}
			p2 := c.call("operations_list", map[string]any{"limit": 2, "cursor": cursor})
			i2 := structured(t, p2)["items"].([]any)
			if len(i2) != 1 {
				t.Fatalf("page 2 items = %d, want 1", len(i2))
			}
		})
	}
}

// T-05-08-5
// FR-032 AC3
func TestMCP_Both_OperationCancel_PreparedAndConflict(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			ts := newServer(t, withWave1())
			ctx := context.Background()

			prepOp, err := ts.opsSvc.Prepare(ctx, ops.PrepareInput{
				Principal: "local", AccountID: "acct_1",
				Intent: domain.PostIntent{Text: "cancel me"}, Preview: "cancel me",
			})
			if err != nil {
				t.Fatalf("Prepare prepOp: %v", err)
			}
			pubOp, err := ts.opsSvc.Prepare(ctx, ops.PrepareInput{
				Principal: "local", AccountID: "acct_1",
				Intent: domain.PostIntent{Text: "already publishing"}, Preview: "already publishing",
			})
			if err != nil {
				t.Fatalf("Prepare pubOp: %v", err)
			}
			if _, err := ts.db.DB.SQL().Exec(`UPDATE operations SET phase = ? WHERE id = ?`, string(domain.PUBLISHING), pubOp.ID); err != nil {
				t.Fatalf("set PUBLISHING: %v", err)
			}

			c := connect(t, ts, era, tpStdio)
			okRes := c.call("operation_cancel", map[string]any{"op_id": prepOp.ID})
			if okRes.IsError {
				t.Fatalf("operation_cancel(PREPARED) error: %+v", okRes.StructuredContent)
			}
			if structured(t, okRes)["phase"] != "CANCELLED" {
				t.Errorf("phase = %v, want CANCELLED", structured(t, okRes)["phase"])
			}

			confRes := c.call("operation_cancel", map[string]any{"op_id": pubOp.ID})
			if !confRes.IsError {
				t.Fatalf("expected conflict error cancelling PUBLISHING op")
			}
			errObj := structured(t, confRes)["error"].(map[string]any)
			if errObj["kind"] != "conflict" {
				t.Errorf("error.kind = %v, want conflict", errObj["kind"])
			}
			details, _ := errObj["details"].(map[string]any)
			if details["phase"] != "PUBLISHING" {
				t.Errorf("details.phase = %v, want PUBLISHING", details["phase"])
			}
		})
	}
}

// T-05-08-6
// FR-032 AC4
func TestMCP_Both_OperationResource_ReadAndUpdated(t *testing.T) {
	cases := []struct {
		name           string
		era            string
		kind           transportKind
		expectNotified bool
	}{
		{"modern-stdio", eraModern, tpStdio, true},
		{"legacy-httpStateful", eraLegacy, tpHTTPStateful, true},
		{"modern-httpStateless", eraModern, tpHTTPStateless, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts := newServer(t, withWave1())
			op, err := ts.opsSvc.Prepare(context.Background(), ops.PrepareInput{
				Principal: "local", AccountID: "acct_1",
				Intent: domain.PostIntent{Text: "watch me"}, Preview: "watch me",
			})
			if err != nil {
				t.Fatalf("Prepare: %v", err)
			}
			opURI := ops.OperationResourceURI(op.ID)

			notifCh := make(chan string, 4)
			var copts []connOpt
			if tc.expectNotified {
				copts = append(copts, withResourceUpdatedHandler(func(uri string) {
					notifCh <- uri
				}))
			}
			c := connect(t, ts, tc.era, tc.kind, copts...)

			// resources/read equals operation_get structuredContent.
			getRes := c.call("operation_get", map[string]any{"op_id": op.ID})
			if getRes.IsError {
				t.Fatalf("operation_get error: %+v", getRes.StructuredContent)
			}
			readRes, err := c.cs.ReadResource(opCtx(t), &mcp.ReadResourceParams{URI: opURI})
			if err != nil || len(readRes.Contents) != 1 {
				t.Fatalf("ReadResource(%s): err=%v res=%+v", opURI, err, readRes)
			}
			var fromRes any
			if err := json.Unmarshal([]byte(readRes.Contents[0].Text), &fromRes); err != nil {
				t.Fatalf("unmarshal resource: %v", err)
			}
			if !reflect.DeepEqual(normalize(t, getRes.StructuredContent), fromRes) {
				t.Errorf("resource body differs from operation_get\nresource: %+v\ntool:     %+v", fromRes, getRes.StructuredContent)
			}

			if tc.expectNotified {
				if err := c.cs.Subscribe(opCtx(t), &mcp.SubscribeParams{URI: opURI}); err != nil {
					t.Fatalf("Subscribe(%s): %v", opURI, err)
				}
				cancelRes := c.call("operation_cancel", map[string]any{"op_id": op.ID})
				if cancelRes.IsError {
					t.Fatalf("operation_cancel error: %+v", cancelRes.StructuredContent)
				}
				select {
				case uri := <-notifCh:
					if uri != opURI {
						t.Errorf("notification URI = %q, want %q", uri, opURI)
					}
				case <-time.After(1 * time.Second):
					t.Errorf("timed out waiting for notifications/resources/updated for %s", opURI)
				}
			}
		})
	}
}

// T-05-08-7
// FR-032 AC1
// FR-019 AC1
func TestMCP_Both_Operation_UnknownOrForeign_NotFound(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			var mu sync.Mutex
			principal := "p1"
			getPrincipal := func(context.Context) string {
				mu.Lock()
				defer mu.Unlock()
				return principal
			}

			ts := newServer(t, withPrincipalFunc(getPrincipal))
			p2Op, err := ts.opsSvc.Prepare(context.Background(), ops.PrepareInput{
				Principal: "p2", AccountID: "acct_2",
				Intent: domain.PostIntent{Text: "secret p2"}, Preview: "secret p2",
			})
			if err != nil {
				t.Fatalf("Prepare p2Op: %v", err)
			}

			c := connect(t, ts, era, tpStdio)
			for _, id := range []string{"op_nonexistent", p2Op.ID} {
				getRes := c.call("operation_get", map[string]any{"op_id": id})
				if !getRes.IsError || structured(t, getRes)["error"].(map[string]any)["kind"] != "not_found" {
					t.Errorf("operation_get(%s) = %+v, want not_found", id, getRes.StructuredContent)
				}
				cancelRes := c.call("operation_cancel", map[string]any{"op_id": id})
				if !cancelRes.IsError || structured(t, cancelRes)["error"].(map[string]any)["kind"] != "not_found" {
					t.Errorf("operation_cancel(%s) = %+v, want not_found", id, cancelRes.StructuredContent)
				}
				if _, err := c.cs.ReadResource(opCtx(t), &mcp.ReadResourceParams{URI: ops.OperationResourceURI(id)}); err == nil {
					t.Errorf("ReadResource(%s) expected error for unknown/foreign op", id)
				}
			}
		})
	}
}

package mcp_test

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/mcpserver"
	"github.com/salacoste/threads-instagram-mcp/internal/netguard"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

func allThreadsScopesWithLocation() []string {
	return append(allThreadsScopes(), "threads_location_tagging")
}

func mrtrApprove(t *testing.T, c *conn, tool string, args map[string]any) (*mcp.ElicitParams, *mcp.CallToolResult) {
	t.Helper()
	r1 := c.call(tool, args)
	if !r1.NeedsInput() {
		t.Fatalf("%s round 1 did not request input: isError=%v structured=%+v", tool, r1.IsError, r1.StructuredContent)
	}
	formReq, ok := r1.InputRequests["form"].(*mcp.ElicitParams)
	if !ok {
		t.Fatalf("%s round 1 input request is not *mcp.ElicitParams: %+v", tool, r1.InputRequests)
	}
	if r1.RequestState == "" {
		t.Fatalf("%s round 1 returned empty requestState", tool)
	}
	r2, err := c.cs.CallTool(opCtx(t), &mcp.CallToolParams{
		Name:         tool,
		Arguments:    args,
		RequestState: r1.RequestState,
		InputResponses: mcp.InputResponseMap{
			"form": &mcp.ElicitResult{Action: "accept", Content: map[string]any{"decision": "approve"}},
		},
	})
	if err != nil {
		t.Fatalf("%s round 2 CallTool: %v", tool, err)
	}
	return formReq, r2
}

func mrtrReject(t *testing.T, c *conn, tool string, args map[string]any) (string, *mcp.CallToolResult) {
	t.Helper()
	r1 := c.call(tool, args)
	if !r1.NeedsInput() {
		t.Fatalf("%s round 1 did not request input: isError=%v structured=%+v", tool, r1.IsError, r1.StructuredContent)
	}
	r2, err := c.cs.CallTool(opCtx(t), &mcp.CallToolParams{
		Name:         tool,
		Arguments:    args,
		RequestState: r1.RequestState,
		InputResponses: mcp.InputResponseMap{
			"form": &mcp.ElicitResult{Action: "accept", Content: map[string]any{"decision": "reject"}},
		},
	})
	if err != nil {
		t.Fatalf("%s reject round 2 CallTool: %v", tool, err)
	}
	return r1.RequestState, r2
}

func elicitationApproveOpt() connOpt {
	return withElicitation(func(_ context.Context, _ *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
		return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"decision": "approve"}}, nil
	})
}

func elicitationDeclineOpt() connOpt {
	return withElicitation(func(_ context.Context, _ *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
		return &mcp.ElicitResult{Action: "decline"}, nil
	})
}

// ======================================================================================
// EPIC-06: media_stage, media_list, media_release
// ======================================================================================

// T-06-02-5
// T-06-02-6
// FR-050 AC1
func TestMCP_Both_MediaStage_Base64AndPath(t *testing.T) {
	jpgPath := filepath.Join("..", "..", "testdata", "fixtures", "media", "ok_640x480.jpg")
	jpgBytes, err := os.ReadFile(jpgPath)
	if err != nil {
		t.Fatalf("read fixture %s: %v", jpgPath, err)
	}
	jpgB64 := base64.StdEncoding.EncodeToString(jpgBytes)

	gifBytes, err := os.ReadFile(filepath.Join("..", "..", "testdata", "fixtures", "media", "anim.gif"))
	if err != nil {
		t.Fatalf("read anim.gif: %v", err)
	}
	gifB64 := base64.StdEncoding.EncodeToString(gifBytes)

	for _, era := range bothEras {
		t.Run(era+"/base64_and_path", func(t *testing.T) {
			ts := newServer(t, withWave2())
			c := connect(t, ts, era, tpStdio)

			// Base64 stage.
			res := c.call("media_stage", map[string]any{"base64": jpgB64, "content_type": "image/jpeg"})
			if res.IsError {
				t.Fatalf("media_stage(base64) error: %+v", res.StructuredContent)
			}
			body := structured(t, res)
			id, _ := body["staged_media_id"].(string)
			if !strings.HasPrefix(id, "sm_") {
				t.Errorf("staged_media_id = %q, want sm_ prefix", id)
			}
			if body["content_type"] != "image/jpeg" || body["state"] != "staged" {
				t.Errorf("unexpected media_stage body: %+v", body)
			}
			if probe, _ := body["probe"].(map[string]any); probe == nil || probe["ok"] != true {
				t.Errorf("expected probe.ok=true, got %+v", body["probe"])
			}

			// Local file path stage in local mode.
			resPath := c.call("media_stage", map[string]any{"path": jpgPath})
			if resPath.IsError {
				t.Fatalf("media_stage(path) error: %+v", resPath.StructuredContent)
			}
			if structured(t, resPath)["content_type"] != "image/jpeg" {
				t.Errorf("media_stage(path) content_type = %v", structured(t, resPath)["content_type"])
			}

			// Invalid source combinations: 0 sources and 2 sources.
			for _, badArgs := range []map[string]any{
				{},
				{"path": jpgPath, "base64": jpgB64},
			} {
				bad := c.call("media_stage", badArgs)
				if !bad.IsError || structured(t, bad)["error"].(map[string]any)["kind"] != "invalid_argument" {
					t.Errorf("bad args %+v = %+v, want invalid_argument", badArgs, bad.StructuredContent)
				}
			}

			// Invalid media (anim.gif) fails validation before upload.
			objsBefore := len(ts.memHost.Objects())
			badMedia := c.call("media_stage", map[string]any{"base64": gifB64})
			if !badMedia.IsError || structured(t, badMedia)["error"].(map[string]any)["kind"] != "media_invalid" {
				t.Errorf("anim.gif = %+v, want media_invalid", badMedia.StructuredContent)
			}
			if len(ts.memHost.Objects()) != objsBefore {
				t.Errorf("invalid media should not have been uploaded")
			}
		})

		t.Run(era+"/path_rejected_in_remote_mode", func(t *testing.T) {
			ts := newServer(t, withWave2(), withMode("remote"))
			c := connect(t, ts, era, tpStdio)
			res := c.call("media_stage", map[string]any{"path": jpgPath})
			if !res.IsError {
				t.Fatalf("expected invalid_argument for path in remote mode")
			}
			errObj := structured(t, res)["error"].(map[string]any)
			if errObj["kind"] != "invalid_argument" {
				t.Errorf("error.kind = %v, want invalid_argument", errObj["kind"])
			}
			if details, _ := errObj["details"].(map[string]any); details["field"] != "path" {
				t.Errorf("details.field = %v, want path", details["field"])
			}
			if len(ts.memHost.Objects()) != 0 {
				t.Errorf("expected 0 uploaded objects in remote mode path rejection")
			}
		})
	}
}

// T-06-02-7
// FR-050 AC1
// FR-054 AC2
func TestMCP_Modern_MediaStage_URLGuarded(t *testing.T) {
	mp4Bytes, err := os.ReadFile(filepath.Join("..", "..", "testdata", "fixtures", "media", "ok_h264_5s.mp4"))
	if err != nil {
		t.Fatalf("read ok_h264_5s.mp4: %v", err)
	}

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write(mp4Bytes)
	}))
	defer srv.Close()

	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())

	ts := newServer(t,
		withWave2(),
		withNetguardOptions(
			netguard.WithAllowCIDRs("127.0.0.1/32"),
			netguard.WithRootCAs(pool),
		),
	)
	c := connect(t, ts, eraModern, tpStdio)

	// Allowlisted TLS server succeeds.
	okRes := c.call("media_stage", map[string]any{"url": srv.URL + "/clip.mp4"})
	if okRes.IsError {
		t.Fatalf("media_stage(url) error: %+v", okRes.StructuredContent)
	}
	if structured(t, okRes)["content_type"] != "video/mp4" {
		t.Errorf("content_type = %v, want video/mp4", structured(t, okRes)["content_type"])
	}

	// Non-HTTPS or blocked private address is refused with url_blocked.
	for _, blocked := range []string{"http://example.com/a.jpg", "https://10.0.0.5/a.jpg"} {
		bad := c.call("media_stage", map[string]any{"url": blocked})
		if !bad.IsError || structured(t, bad)["error"].(map[string]any)["kind"] != "url_blocked" {
			t.Errorf("media_stage(url=%s) = %+v, want url_blocked", blocked, bad.StructuredContent)
		}
	}
}

// T-06-06-7
// FR-055 AC1
// FR-019 AC1
func TestMCP_Both_MediaListRelease_AndPrincipalIsolation(t *testing.T) {
	jpgPath := filepath.Join("..", "..", "testdata", "fixtures", "media", "320x320.jpg")

	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			var mu sync.Mutex
			principal := "alice"
			getPrincipal := func(context.Context) string {
				mu.Lock()
				defer mu.Unlock()
				return principal
			}
			setPrincipal := func(p string) {
				mu.Lock()
				principal = p
				mu.Unlock()
			}

			ts := newServer(t, withWave2(), withPrincipalFunc(getPrincipal))
			c := connect(t, ts, era, tpStdio)

			// Alice stages 2 items.
			r1 := c.call("media_stage", map[string]any{"path": jpgPath})
			r2 := c.call("media_stage", map[string]any{"path": jpgPath})
			if r1.IsError || r2.IsError {
				t.Fatalf("stage failed: %+v / %+v", r1.StructuredContent, r2.StructuredContent)
			}
			id1 := structured(t, r1)["staged_media_id"].(string)

			// Bob stages 1 item.
			setPrincipal("bob")
			rb := c.call("media_stage", map[string]any{"path": jpgPath})
			if rb.IsError {
				t.Fatalf("bob stage failed: %+v", rb.StructuredContent)
			}
			bobID := structured(t, rb)["staged_media_id"].(string)

			// Alice lists only her 2 items, and cannot release Bob's item.
			setPrincipal("alice")
			listRes := c.call("media_list", map[string]any{})
			if listRes.IsError {
				t.Fatalf("media_list error: %+v", listRes.StructuredContent)
			}
			if items := structured(t, listRes)["items"].([]any); len(items) != 2 {
				t.Fatalf("alice media_list count = %d, want 2", len(items))
			}

			foreignRel := c.call("media_release", map[string]any{"staged_media_id": bobID})
			if !foreignRel.IsError || structured(t, foreignRel)["error"].(map[string]any)["kind"] != "not_found" {
				t.Errorf("releasing foreign media = %+v, want not_found", foreignRel.StructuredContent)
			}

			// Releasing Alice's item twice is idempotent; MemHost deletes it once.
			rel1 := c.call("media_release", map[string]any{"staged_media_id": id1})
			rel2 := c.call("media_release", map[string]any{"staged_media_id": id1})
			if rel1.IsError || rel2.IsError {
				t.Fatalf("media_release error: %+v / %+v", rel1.StructuredContent, rel2.StructuredContent)
			}
			if len(ts.memHost.Released()) != 1 {
				t.Errorf("MemHost.Released() len = %d, want 1", len(ts.memHost.Released()))
			}

			// media_list with state=released shows url=null.
			relList := c.call("media_list", map[string]any{"state": "released"})
			if relList.IsError {
				t.Fatalf("media_list(released) error: %+v", relList.StructuredContent)
			}
			relItems := structured(t, relList)["items"].([]any)
			if len(relItems) != 1 {
				t.Fatalf("released items = %d, want 1", len(relItems))
			}
			item0 := relItems[0].(map[string]any)
			if item0["staged_media_id"] != id1 || item0["url"] != nil || item0["state"] != "released" {
				t.Errorf("released item = %+v, want id=%s url=nil state=released", item0, id1)
			}
		})
	}
}

// ======================================================================================
// EPIC-07: threads_post, threads_reply, threads_repost, threads_post_chain, 2026 fields
// ======================================================================================

// T-07-05-1
// T-07-05-2
// FR-033 AC2
// FR-040 AC1
func TestMCP_Both_ThreadsPost_ApprovePublishes(t *testing.T) {
	for _, tc := range confirmCases {
		t.Run(tc.name, func(t *testing.T) {
			ts := newServer(t, withWave2(), withMetafakeSeed("one-account"))
			ts.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

			var final *mcp.CallToolResult
			switch tc.era {
			case eraModern:
				c := connect(t, ts, tc.era, tc.kind, withManualRoundTrips(), withFormCapability())
				form, res := mrtrApprove(t, c, "threads_post", map[string]any{"text": "hello threads"})
				if !strings.Contains(form.Message, "hello threads") {
					t.Errorf("MRTR form preview = %q, want it to contain post text", form.Message)
				}
				final = res
			case eraLegacy:
				c := connect(t, ts, tc.era, tc.kind, elicitationApproveOpt())
				final = c.call("threads_post", map[string]any{"text": "hello threads"})
			}

			if final.IsError {
				t.Fatalf("threads_post returned isError: %+v", final.StructuredContent)
			}
			body := structured(t, final)
			if body["phase"] != "PUBLISHED" {
				t.Errorf("phase = %v, want PUBLISHED", body["phase"])
			}
			if body["media_id"] == "" || body["permalink"] == "" || body["op_id"] == "" {
				t.Errorf("expected op_id, media_id, permalink in %+v", body)
			}
			posts := ts.mf.Inspect().Posts(metafake.OneAccountID)
			if len(posts) != 1 || posts[0].Text != "hello threads" {
				t.Errorf("metafake posts = %+v, want 1 post with text 'hello threads'", posts)
			}
		})
	}
}

// T-07-05-4
// FR-030 AC2
func TestMCP_Both_ThreadsPost_DryRunNoMetaCall(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			ts := newServer(t, withWave2(), withMetafakeSeed("one-account"))
			acct := ts.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

			c := connect(t, ts, era, tpStdio)
			res := c.call("threads_post", map[string]any{
				"text":    "dry run preview",
				"dry_run": true,
			})
			if res.IsError {
				t.Fatalf("threads_post(dry_run) error: %+v", res.StructuredContent)
			}
			body := structured(t, res)
			if body["phase"] != "PREPARED" || body["op_id"] == "" || body["digest"] == "" {
				t.Errorf("dry_run result = %+v, want PREPARED with op_id and digest", body)
			}
			if preview, _ := body["preview_text"].(string); !strings.Contains(preview, "dry run preview") {
				t.Errorf("preview_text = %q, want post text", preview)
			}
			if calls := ts.mf.Inspect().Calls(); len(calls) != 0 {
				t.Errorf("dry_run made %d metafake calls, want 0", len(calls))
			}
			if cnt, err := ts.ledger.Count(context.Background(), acct.ID, domain.BucketPosts, ts.clk.Now()); err != nil || cnt != 0 {
				t.Errorf("dry_run posts ledger count = %d (err=%v), want 0", cnt, err)
			}
		})
	}
}

// T-07-05-3
// FR-038 AC1
func TestMCP_Both_ThreadsPost_RejectReleasesQuotaAndReplayMismatch(t *testing.T) {
	t.Run("modern_mrtr_reject_and_replay", func(t *testing.T) {
		ts := newServer(t, withWave2(), withMetafakeSeed("one-account"))
		acct := ts.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

		c := connect(t, ts, eraModern, tpHTTPStateless, withManualRoundTrips(), withFormCapability())
		state, rej := mrtrReject(t, c, "threads_post", map[string]any{"text": "do not publish"})
		if rej.IsError {
			t.Fatalf("human reject returned isError: %+v", rej.StructuredContent)
		}
		body := structured(t, rej)
		if body["phase"] != "CANCELLED" || body["op_id"] == "" {
			t.Fatalf("reject body = %+v, want phase=CANCELLED", body)
		}
		if cnt, err := ts.ledger.Count(context.Background(), acct.ID, domain.BucketPosts, ts.clk.Now()); err != nil || cnt != 0 {
			t.Errorf("posts ledger count after reject = %d (err=%v), want 0", cnt, err)
		}
		if len(ts.mf.Inspect().Posts(metafake.OneAccountID)) != 0 {
			t.Errorf("expected 0 published posts after reject")
		}

		// Replaying the same requestState with approve fails with confirmation_mismatch.
		replay, err := c.cs.CallTool(opCtx(t), &mcp.CallToolParams{
			Name:         "threads_post",
			Arguments:    map[string]any{"text": "do not publish"},
			RequestState: state,
			InputResponses: mcp.InputResponseMap{
				"form": &mcp.ElicitResult{Action: "accept", Content: map[string]any{"decision": "approve"}},
			},
		})
		if err != nil {
			t.Fatalf("replay CallTool: %v", err)
		}
		if !replay.IsError || structured(t, replay)["error"].(map[string]any)["kind"] != "confirmation_mismatch" {
			t.Errorf("replay = %+v, want confirmation_mismatch", replay.StructuredContent)
		}
	})

	t.Run("legacy_elicitation_decline_releases_quota", func(t *testing.T) {
		ts := newServer(t, withWave2(), withMetafakeSeed("one-account"))
		acct := ts.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

		c := connect(t, ts, eraLegacy, tpHTTPStateful, elicitationDeclineOpt())
		res := c.call("threads_post", map[string]any{"text": "declined post"})
		if res.IsError {
			t.Fatalf("decline returned isError: %+v", res.StructuredContent)
		}
		if structured(t, res)["phase"] != "CANCELLED" {
			t.Errorf("phase = %v, want CANCELLED", structured(t, res)["phase"])
		}
		if cnt, err := ts.ledger.Count(context.Background(), acct.ID, domain.BucketPosts, ts.clk.Now()); err != nil || cnt != 0 {
			t.Errorf("posts ledger count after decline = %d (err=%v), want 0", cnt, err)
		}
	})
}

// T-07-05-5
// FR-037 AC1
func TestMCP_Both_ThreadsPost_ToolCodeAndOperationConfirm(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era+"/local_tool_code_publishes", func(t *testing.T) {
			ts := newServer(t, withWave2(), withMode("local"), withToolCode(true), withMetafakeSeed("one-account"))
			ts.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

			// Client without form capabilities triggers tool_code in local mode.
			c := connect(t, ts, era, tpStdio)
			prep := c.call("threads_post", map[string]any{"text": "via tool code"})
			if prep.IsError {
				t.Fatalf("threads_post(tool_code) error: %+v", prep.StructuredContent)
			}
			prepBody := structured(t, prep)
			opID, _ := prepBody["op_id"].(string)
			if opID == "" || prepBody["channel"] != "tool_code" || prepBody["phase"] != "PREPARED" {
				t.Fatalf("prep body = %+v, want op_id + channel=tool_code + phase=PREPARED", prepBody)
			}

			// Extract 6-char code from human stderr and verify it was NOT in the tool response.
			stderrText := ts.stderr.String()
			marker := "Confirmation code for operation " + opID + ": "
			idx := strings.LastIndex(stderrText, marker)
			if idx == -1 {
				t.Fatalf("missing confirmation code on stderr: %q", stderrText)
			}
			rest := stderrText[idx+len(marker):]
			code := strings.TrimSpace(strings.SplitN(rest, "\n", 2)[0])
			if len(code) != 6 {
				t.Fatalf("parsed code = %q, want 6 chars", code)
			}
			rawPrep, _ := json.Marshal(prep.StructuredContent)
			if strings.Contains(string(rawPrep), code) {
				t.Fatalf("confirmation code leaked into threads_post response")
			}

			// operation_confirm verifies the code, approves, and executes via Executor!
			conf := c.call("operation_confirm", map[string]any{"op_id": opID, "code": code})
			if conf.IsError {
				t.Fatalf("operation_confirm error: %+v", conf.StructuredContent)
			}
			confBody := structured(t, conf)
			if confBody["phase"] != "PUBLISHED" || confBody["media_id"] == "" {
				t.Errorf("operation_confirm = %+v, want phase=PUBLISHED + media_id", confBody)
			}
			posts := ts.mf.Inspect().Posts(metafake.OneAccountID)
			if len(posts) != 1 || posts[0].Text != "via tool code" {
				t.Errorf("metafake posts = %+v, want 1 post 'via tool code'", posts)
			}
		})
	}

	t.Run("remote_without_forms_denied", func(t *testing.T) {
		ts := newServer(t, withWave2(), withMode("remote"), withToolCode(true), withMetafakeSeed("one-account"))
		ts.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())
		c := connect(t, ts, eraModern, tpStdio)
		res := c.call("threads_post", map[string]any{"text": "remote blocked"})
		if !res.IsError || structured(t, res)["error"].(map[string]any)["kind"] != "confirmation_denied" {
			t.Errorf("remote without forms = %+v, want confirmation_denied", res.StructuredContent)
		}
	})
}

// T-07-05-6
// T-07-05-7
// FR-050 AC2
// FR-035 AC1
func TestMCP_Modern_ThreadsPost_StagedMediaAndIntentMismatch(t *testing.T) {
	jpgPath := filepath.Join("..", "..", "testdata", "fixtures", "media", "ok_640x480.jpg")

	ts := newServer(t, withWave2(), withMetafakeSeed("one-account"))
	ts.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

	c := connect(t, ts, eraModern, tpStdio, withManualRoundTrips(), withFormCapability())

	// Stage media first.
	stRes := c.call("media_stage", map[string]any{"path": jpgPath})
	if stRes.IsError {
		t.Fatalf("media_stage error: %+v", stRes.StructuredContent)
	}
	smID := structured(t, stRes)["staged_media_id"].(string)

	// Publish referencing staged_media_id.
	_, pubRes := mrtrApprove(t, c, "threads_post", map[string]any{
		"text": "photo post",
		"media": []map[string]any{
			{"staged_media_id": smID, "alt_text": "test photo"},
		},
	})
	if pubRes.IsError {
		t.Fatalf("threads_post(staged_media_id) error: %+v", pubRes.StructuredContent)
	}
	if structured(t, pubRes)["phase"] != "PUBLISHED" {
		t.Errorf("phase = %v, want PUBLISHED", structured(t, pubRes)["phase"])
	}

	// Changing text between MRTR round 1 and round 2 returns confirmation_mismatch.
	r1 := c.call("threads_post", map[string]any{"text": "original text"})
	if !r1.NeedsInput() {
		t.Fatalf("round 1 did not ask for input")
	}
	r2, err := c.cs.CallTool(opCtx(t), &mcp.CallToolParams{
		Name:         "threads_post",
		Arguments:    map[string]any{"text": "tampered text"},
		RequestState: r1.RequestState,
		InputResponses: mcp.InputResponseMap{
			"form": &mcp.ElicitResult{Action: "accept", Content: map[string]any{"decision": "approve"}},
		},
	})
	if err != nil {
		t.Fatalf("tampered round 2: %v", err)
	}
	if !r2.IsError || structured(t, r2)["error"].(map[string]any)["kind"] != "confirmation_mismatch" {
		t.Errorf("tampered text = %+v, want confirmation_mismatch", r2.StructuredContent)
	}
}

// T-07-08-3
// T-07-08-4
// FR-046 AC1
// FR-046 AC2
// FR-075 AC1
func TestMCP_Both_ThreadsPost_2026FieldsAndMissingLocationScope(t *testing.T) {
	t.Run("poll_reply_control_and_reply_approvals_both_eras", func(t *testing.T) {
		for _, era := range bothEras {
			t.Run(era, func(t *testing.T) {
				ts := newServer(t, withWave2(), withMetafakeSeed("one-account"))
				ts.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopesWithLocation())

				args := map[string]any{
					"text":                   "Pick a language",
					"poll":                   map[string]any{"options": []string{"Go", "Rust"}},
					"reply_control":          "accounts_you_follow",
					"topic_tag":              "golang",
					"is_made_with_ai":        true,
					"enable_reply_approvals": true,
				}

				var res *mcp.CallToolResult
				if era == eraModern {
					c := connect(t, ts, era, tpStdio, withManualRoundTrips(), withFormCapability())
					var form *mcp.ElicitParams
					form, res = mrtrApprove(t, c, "threads_post", args)
					if !strings.Contains(form.Message, "Go") || !strings.Contains(form.Message, "Rust") {
						t.Errorf("poll preview missing options: %q", form.Message)
					}
				} else {
					c := connect(t, ts, era, tpStdio, elicitationApproveOpt())
					res = c.call("threads_post", args)
				}
				if res.IsError || structured(t, res)["phase"] != "PUBLISHED" {
					t.Fatalf("2026 post failed: isError=%v body=%+v", res.IsError, res.StructuredContent)
				}

				// Verify metafake recorded threads_create + threads_publish and stored ReplyApprovals=true.
				var sawCreate, sawPublish bool
				for _, call := range ts.mf.Inspect().Calls() {
					if call.Endpoint == "threads_create" && call.Outcome == "ok" {
						sawCreate = true
					}
					if call.Endpoint == "threads_publish" && call.Outcome == "ok" {
						sawPublish = true
					}
				}
				if !sawCreate || !sawPublish {
					t.Errorf("expected threads_create and threads_publish ok calls (sawCreate=%v sawPublish=%v)", sawCreate, sawPublish)
				}
				posts := ts.mf.Inspect().Posts(metafake.OneAccountID)
				if len(posts) != 1 || !posts[0].ReplyApprovals {
					t.Errorf("expected published post with ReplyApprovals=true, got %+v", posts)
				}
			})
		}
	})

	t.Run("missing_location_scope_no_meta_call", func(t *testing.T) {
		ts := newServer(t, withWave2(), withMetafakeSeed("account-no-location-scope"))
		ts.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

		c := connect(t, ts, eraModern, tpStdio, withManualRoundTrips(), withFormCapability())
		res := c.call("threads_post", map[string]any{
			"text":        "checking in",
			"location_id": "loc_123",
		})
		if !res.IsError {
			t.Fatalf("expected missing_scope error for location_id")
		}
		errObj := structured(t, res)["error"].(map[string]any)
		if errObj["kind"] != "missing_scope" {
			t.Errorf("error.kind = %v, want missing_scope", errObj["kind"])
		}
		if details, _ := errObj["details"].(map[string]any); details["scope"] != "threads_location_tagging" {
			t.Errorf("details.scope = %v, want threads_location_tagging", details["scope"])
		}
		if hint, _ := errObj["hint"].(string); !strings.Contains(hint, "accounts_connect") {
			t.Errorf("hint = %q, want accounts_connect mention", hint)
		}
		if len(ts.mf.Inspect().Calls()) != 0 {
			t.Errorf("expected 0 metafake calls on missing_scope")
		}
	})
}

// T-07-06-1
// T-07-06-2
// T-07-06-3
// T-07-06-4
// T-07-06-6
// FR-044 AC1
// FR-044 AC2
func TestMCP_Both_ThreadsReply_Repost_Quote(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			ts := newServer(t, withWave2(), withMetafakeSeed("post-with-thread"))
			acct := ts.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

			var c *conn
			if era == eraModern {
				c = connect(t, ts, era, tpStdio, withManualRoundTrips(), withFormCapability())
			} else {
				c = connect(t, ts, era, tpStdio, elicitationApproveOpt())
			}

			runApprove := func(tool string, args map[string]any) *mcp.CallToolResult {
				if era == eraModern {
					_, res := mrtrApprove(t, c, tool, args)
					return res
				}
				return c.call(tool, args)
			}

			// 1. threads_reply uses replies bucket (posts stays 0).
			repRes := runApprove("threads_reply", map[string]any{"reply_to": "P1", "text": "great post!"})
			if repRes.IsError || structured(t, repRes)["phase"] != "PUBLISHED" {
				t.Fatalf("threads_reply failed: %+v", repRes.StructuredContent)
			}
			if rc, _ := ts.ledger.Count(context.Background(), acct.ID, domain.BucketReplies, ts.clk.Now()); rc != 1 {
				t.Errorf("replies count = %d, want 1", rc)
			}
			if pc, _ := ts.ledger.Count(context.Background(), acct.ID, domain.BucketPosts, ts.clk.Now()); pc != 0 {
				t.Errorf("posts count after reply = %d, want 0", pc)
			}

			// 2. threads_repost uses posts bucket.
			repostRes := runApprove("threads_repost", map[string]any{"post_id": "P1"})
			if repostRes.IsError || structured(t, repostRes)["phase"] != "PUBLISHED" {
				t.Fatalf("threads_repost failed: %+v", repostRes.StructuredContent)
			}
			if pc, _ := ts.ledger.Count(context.Background(), acct.ID, domain.BucketPosts, ts.clk.Now()); pc != 1 {
				t.Errorf("posts count after repost = %d, want 1", pc)
			}

			// 3. Quote post via threads_post{quote_post_id} uses posts bucket.
			quoteRes := runApprove("threads_post", map[string]any{"quote_post_id": "P1", "text": "check this out"})
			if quoteRes.IsError || structured(t, quoteRes)["phase"] != "PUBLISHED" {
				t.Fatalf("quote post failed: %+v", quoteRes.StructuredContent)
			}
			if pc, _ := ts.ledger.Count(context.Background(), acct.ID, domain.BucketPosts, ts.clk.Now()); pc != 2 {
				t.Errorf("posts count after quote = %d, want 2", pc)
			}

			// 4. Dry runs make 0 new Meta calls.
			callsBefore := len(ts.mf.Inspect().Calls())
			for _, tc := range []struct {
				tool string
				args map[string]any
			}{
				{"threads_reply", map[string]any{"reply_to": "P1", "text": "dry reply", "dry_run": true}},
				{"threads_repost", map[string]any{"post_id": "P1", "dry_run": true}},
				{"threads_post", map[string]any{"quote_post_id": "P1", "text": "dry quote", "dry_run": true}},
			} {
				dr := c.call(tc.tool, tc.args)
				if dr.IsError || structured(t, dr)["phase"] != "PREPARED" {
					t.Errorf("%s dry_run = %+v, want PREPARED", tc.tool, dr.StructuredContent)
				}
			}
			if len(ts.mf.Inspect().Calls()) != callsBefore {
				t.Errorf("dry_run made unexpected Meta calls")
			}
		})
	}
}

// T-07-07-1
// T-07-07-6
// T-07-07-7
// FR-045 AC1
// FR-045 AC2
func TestMCP_Both_ThreadsPostChain_ThreeLinks(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			ts := newServer(t, withWave2(), withMetafakeSeed("one-account"))
			acct := ts.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

			var c *conn
			if era == eraModern {
				c = connect(t, ts, era, tpStdio, withManualRoundTrips(), withFormCapability())
			} else {
				c = connect(t, ts, era, tpStdio, elicitationApproveOpt())
			}

			// Invalid link 3 rejected before any Meta call.
			badChain := c.call("threads_post_chain", map[string]any{
				"links": []map[string]any{
					{"text": "part 1"},
					{"text": "part 2"},
					{"text": strings.Repeat("x", 501)},
				},
			})
			if !badChain.IsError {
				t.Fatalf("expected invalid_argument for 501-char link 3")
			}
			badErr := structured(t, badChain)["error"].(map[string]any)
			if badErr["kind"] != "invalid_argument" {
				t.Errorf("error.kind = %v, want invalid_argument", badErr["kind"])
			}
			if details, _ := badErr["details"].(map[string]any); details["field"] != "links[2].text" {
				t.Errorf("details.field = %v, want links[2].text", details["field"])
			}
			if len(ts.mf.Inspect().Calls()) != 0 {
				t.Errorf("expected 0 Meta calls on invalid chain")
			}

			chainArgs := map[string]any{
				"links": []map[string]any{
					{"text": "Link one"},
					{"text": "Link two"},
					{"text": "Link three"},
				},
			}

			var res *mcp.CallToolResult
			if era == eraModern {
				var form *mcp.ElicitParams
				form, res = mrtrApprove(t, c, "threads_post_chain", chainArgs)
				for _, want := range []string{"Link one", "Link two", "Link three"} {
					if !strings.Contains(form.Message, want) {
						t.Errorf("chain preview missing %q: %q", want, form.Message)
					}
				}
			} else {
				res = c.call("threads_post_chain", chainArgs)
			}

			if res.IsError {
				t.Fatalf("threads_post_chain failed: %+v", res.StructuredContent)
			}
			body := structured(t, res)
			if body["phase"] != "PUBLISHED" {
				t.Fatalf("chain phase = %v, want PUBLISHED", body["phase"])
			}
			links, _ := body["links"].([]any)
			if len(links) != 3 {
				t.Fatalf("chain links len = %d, want 3", len(links))
			}
			for i, raw := range links {
				lk := raw.(map[string]any)
				if lk["phase"] != "PUBLISHED" || lk["media_id"] == "" {
					t.Errorf("link[%d] = %+v, want PUBLISHED with media_id", i, lk)
				}
			}

			// Posts quota charged 3.
			if cnt, _ := ts.ledger.Count(context.Background(), acct.ID, domain.BucketPosts, ts.clk.Now()); cnt != 3 {
				t.Errorf("posts ledger count after 3-link chain = %d, want 3", cnt)
			}
			if posts := ts.mf.Inspect().Posts(metafake.OneAccountID); len(posts) != 3 {
				t.Errorf("metafake posts = %d, want 3", len(posts))
			}

			// Modern era: changing link 2 text between rounds returns confirmation_mismatch.
			if era == eraModern {
				r1 := c.call("threads_post_chain", chainArgs)
				if !r1.NeedsInput() {
					t.Fatalf("round 1 did not ask for input")
				}
				tamperedArgs := map[string]any{
					"links": []map[string]any{
						{"text": "Link one"},
						{"text": "Link two EDITED"},
						{"text": "Link three"},
					},
				}
				r2, err := c.cs.CallTool(opCtx(t), &mcp.CallToolParams{
					Name:         "threads_post_chain",
					Arguments:    tamperedArgs,
					RequestState: r1.RequestState,
					InputResponses: mcp.InputResponseMap{
						"form": &mcp.ElicitResult{Action: "accept", Content: map[string]any{"decision": "approve"}},
					},
				})
				if err != nil {
					t.Fatalf("tampered chain round 2: %v", err)
				}
				if !r2.IsError || structured(t, r2)["error"].(map[string]any)["kind"] != "confirmation_mismatch" {
					t.Errorf("tampered chain = %+v, want confirmation_mismatch", r2.StructuredContent)
				}
			}
		})
	}
}

// ======================================================================================
// EPIC-08: threads_get_quota, quota resource, 251st post quota_exceeded, breaker open
// ======================================================================================

// T-08-04-1
// T-08-04-2
// T-08-04-3
// T-08-04-6
// FR-064 AC1
// FR-023 AC3
func TestMCP_Both_ThreadsGetQuota_And_QuotaResource(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			var mu sync.Mutex
			principal := "p1"
			getPrincipal := func(context.Context) string {
				mu.Lock()
				defer mu.Unlock()
				return principal
			}

			ts := newServer(t, withWave2(), withMetafakeSeed("post-with-thread"), withPrincipalFunc(getPrincipal))
			acct1 := ts.seedAccount("p1", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())
			acct2 := ts.seedAccount("p2", metafake.SecondAccountID, metafake.SecondAccountHandle, metafake.SecondAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

			ctx := context.Background()
			// Seed 2 committed posts and 1 keyword search for acct1.
			for i := 0; i < 2; i++ {
				resID, err := ts.ledger.Reserve(ctx, acct1.ID, domain.BucketPosts, "seed_post_"+string(rune('a'+i)))
				if err != nil {
					t.Fatalf("Reserve: %v", err)
				}
				if err := ts.ledger.Commit(ctx, resID); err != nil {
					t.Fatalf("Commit: %v", err)
				}
			}

			c := connect(t, ts, era, tpStdio)

			// Exercise threads_search once so keyword_searches_24h increments.
			searchRes := c.call("threads_search", map[string]any{"q": "Root"})
			if searchRes.IsError {
				t.Fatalf("threads_search error: %+v", searchRes.StructuredContent)
			}

			callsBefore := len(ts.mf.Inspect().Calls())

			qRes := c.call("threads_get_quota", map[string]any{})
			if qRes.IsError {
				t.Fatalf("threads_get_quota error: %+v", qRes.StructuredContent)
			}
			// Zero Meta calls on threads_get_quota!
			if len(ts.mf.Inspect().Calls()) != callsBefore {
				t.Errorf("threads_get_quota made unexpected Meta calls")
			}

			qBody := structured(t, qRes)
			buckets := qBody["buckets"].(map[string]any)
			postsBucket := buckets["posts"].(map[string]any)
			if postsBucket["used"].(float64) != 2 || postsBucket["remaining"].(float64) != 248 {
				t.Errorf("posts bucket = %+v, want used=2 remaining=248", postsBucket)
			}
			searchObj := qBody["search"].(map[string]any)
			if searchObj["keyword_searches_24h"].(float64) != 1 {
				t.Errorf("search.keyword_searches_24h = %v, want 1", searchObj["keyword_searches_24h"])
			}
			breakerObj := qBody["breaker"].(map[string]any)
			if breakerObj["state"] != "closed" || breakerObj["open"] != false {
				t.Errorf("breaker = %+v, want closed", breakerObj)
			}

			// Resource threads-instagram-mcp://quota equals threads_get_quota structuredContent.
			for _, uri := range []string{
				mcpserver.QuotaResourceURI,
				mcpserver.QuotaResourceURI + "/" + acct1.ID,
			} {
				readRes, err := c.cs.ReadResource(opCtx(t), &mcp.ReadResourceParams{URI: uri})
				if err != nil || len(readRes.Contents) != 1 {
					t.Fatalf("ReadResource(%s): err=%v res=%+v", uri, err, readRes)
				}
				var fromRes any
				if err := json.Unmarshal([]byte(readRes.Contents[0].Text), &fromRes); err != nil {
					t.Fatalf("unmarshal resource %s: %v", uri, err)
				}
				if !reflect.DeepEqual(normalize(t, qRes.StructuredContent), fromRes) {
					t.Errorf("resource %s differs from threads_get_quota\nres:  %+v\ntool: %+v", uri, fromRes, qRes.StructuredContent)
				}
			}

			// Principal isolation: p1 cannot read p2's account via tool or resource.
			foreignTool := c.call("threads_get_quota", map[string]any{"account": acct2.ID})
			if !foreignTool.IsError || structured(t, foreignTool)["error"].(map[string]any)["kind"] != "not_found" {
				t.Errorf("foreign threads_get_quota = %+v, want not_found", foreignTool.StructuredContent)
			}
			if _, err := c.cs.ReadResource(opCtx(t), &mcp.ReadResourceParams{URI: mcpserver.QuotaResourceURI + "/" + acct2.ID}); err == nil {
				t.Errorf("ReadResource for foreign account should fail")
			}
		})
	}
}

// T-08-04-4
// FR-062 AC1
func TestMCP_Both_ThreadsPost_QuotaExceeded_251stPost(t *testing.T) {
	// Disable daily soft breaker and raise hourly cap so the 251st post specifically
	// hits the 250/24h Meta posts quota limit (quota_exceeded) with 0 ops and 0 Meta writes.
	for _, era := range bothEras {
		t.Run(era+"/251st_post", func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("posts-250"),
				withBreakerConfig(quota.BreakerConfig{
					MaxWritesPerHour: 1000,
					DisableDaySoft:   true,
				}),
			)
			acct := ts.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

			ctx := context.Background()
			for i := 0; i < 250; i++ {
				resID, err := ts.ledger.Reserve(ctx, acct.ID, domain.BucketPosts, "")
				if err != nil {
					t.Fatalf("Reserve %d: %v", i, err)
				}
				if err := ts.ledger.Commit(ctx, resID); err != nil {
					t.Fatalf("Commit %d: %v", i, err)
				}
			}

			var c *conn
			if era == eraModern {
				c = connect(t, ts, era, tpStdio, withManualRoundTrips(), withFormCapability())
			} else {
				c = connect(t, ts, era, tpStdio, elicitationApproveOpt())
			}

			res := c.call("threads_post", map[string]any{"text": "251st post"})
			if !res.IsError {
				t.Fatalf("expected quota_exceeded on 251st post, got %+v", res.StructuredContent)
			}
			errObj := structured(t, res)["error"].(map[string]any)
			if errObj["kind"] != "quota_exceeded" || errObj["retryable"] != false {
				t.Errorf("error = %+v, want kind=quota_exceeded retryable=false", errObj)
			}
			details, _ := errObj["details"].(map[string]any)
			if details["bucket"] != "posts" || details["resets_at"] == "" {
				t.Errorf("details = %+v, want bucket=posts + resets_at", details)
			}

			// 0 operations created and 0 Meta write calls.
			var opCount int
			if err := ts.db.DB.SQL().QueryRow(`SELECT COUNT(*) FROM operations`).Scan(&opCount); err != nil {
				t.Fatalf("count operations: %v", err)
			}
			if opCount != 0 {
				t.Errorf("operations count = %d, want 0", opCount)
			}
			for _, call := range ts.mf.Inspect().Calls() {
				if call.Method != "GET" {
					t.Errorf("unexpected Meta write call on quota_exceeded: %s %s", call.Method, call.Path)
				}
			}

			// threads_get_quota shows posts.remaining=0.
			qRes := c.call("threads_get_quota", map[string]any{})
			postsBucket := structured(t, qRes)["buckets"].(map[string]any)["posts"].(map[string]any)
			if postsBucket["remaining"].(float64) != 0 {
				t.Errorf("posts.remaining = %v, want 0", postsBucket["remaining"])
			}
		})
	}
}

// T-08-04-5
// FR-064 AC1
// FR-063 AC1
func TestMCP_Both_ThreadsPost_BreakerCircuitOpen(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			ts := newServer(t, withWave2(), withMetafakeSeed("one-account"))
			acct := ts.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

			// Seed 30 committed writes in the last hour (default hourly breaker cap = 30).
			ctx := context.Background()
			for i := 0; i < 30; i++ {
				resID, err := ts.ledger.Reserve(ctx, acct.ID, domain.BucketPosts, "")
				if err != nil {
					t.Fatalf("Reserve %d: %v", i, err)
				}
				if err := ts.ledger.Commit(ctx, resID); err != nil {
					t.Fatalf("Commit %d: %v", i, err)
				}
			}

			c := connect(t, ts, era, tpStdio, withManualRoundTrips(), withFormCapability())
			res := c.call("threads_post", map[string]any{"text": "blocked by breaker"})
			if !res.IsError {
				t.Fatalf("expected circuit_open error, got %+v", res.StructuredContent)
			}
			errObj := structured(t, res)["error"].(map[string]any)
			if errObj["kind"] != "circuit_open" {
				t.Errorf("error.kind = %v, want circuit_open", errObj["kind"])
			}
			if details, _ := errObj["details"].(map[string]any); details["reason"] != "max_writes_per_hour" {
				t.Errorf("details = %+v, want reason=max_writes_per_hour", details)
			}
			for _, call := range ts.mf.Inspect().Calls() {
				if call.Method != "GET" {
					t.Errorf("unexpected Meta write on circuit_open: %s %s", call.Method, call.Path)
				}
			}

			// threads_get_quota reports breaker open.
			qRes := c.call("threads_get_quota", map[string]any{})
			breakerObj := structured(t, qRes)["breaker"].(map[string]any)
			if breakerObj["state"] != "open" || breakerObj["open"] != true || breakerObj["reason"] != "max_writes_per_hour" {
				t.Errorf("breaker = %+v, want state=open open=true reason=max_writes_per_hour", breakerObj)
			}
		})
	}
}

// ======================================================================================
// EPIC-09: audit_query
// ======================================================================================

// T-09-03-3
// T-09-03-4
// T-09-03-5
// T-09-03-6
// FR-071 AC1
// FR-019 AC1
func TestMCP_Both_AuditQuery_DisabledByDefault_And_PrincipalIsolation(t *testing.T) {
	t.Run("disabled_by_default", func(t *testing.T) {
		for _, era := range bothEras {
			t.Run(era, func(t *testing.T) {
				ts := newServer(t, withWave2())
				c := connect(t, ts, era, tpStdio)
				for _, n := range c.listNames() {
					if n == "audit_query" {
						t.Fatalf("audit_query must be absent under default toolsets")
					}
				}
				res := c.call("audit_query", map[string]any{})
				assertToolDisabled(t, res, "audit_query", "audit", "toolset_disabled")
			})
		}
	})

	t.Run("principal_isolation_hash_chain_and_redaction", func(t *testing.T) {
		markers := testkit.MarkerSecrets()
		for _, era := range bothEras {
			t.Run(era, func(t *testing.T) {
				var mu sync.Mutex
				principal := "alice"
				getPrincipal := func(context.Context) string {
					mu.Lock()
					defer mu.Unlock()
					return principal
				}

				ts := newServer(t,
					withWave2(),
					withMarkerSecrets(),
					withPrincipalFunc(getPrincipal),
					withToolsets("accounts", "ops", "threads.read", "audit"),
				)
				ctx := context.Background()

				// Append entries for alice (with a marker secret that must be redacted) and bob.
				if _, err := ts.auditLog.Append(ctx, audit.Entry{
					PrincipalID: "alice",
					Actor:       "human:alice",
					Action:      audit.ActAccountDisconnect,
					Target:      "acct_alice",
					OpID:        "op_alice_1",
					Detail:      map[string]any{"note": "secret=" + markers.MetaToken},
				}); err != nil {
					t.Fatalf("append alice entry: %v", err)
				}
				ts.clk.Advance(time.Minute)
				if _, err := ts.auditLog.Append(ctx, audit.Entry{
					PrincipalID: "bob",
					Actor:       "human:bob",
					Action:      audit.ActAccountDisconnect,
					Target:      "acct_bob",
					OpID:        "op_bob_1",
					Detail:      map[string]any{"note": "bob private"},
				}); err != nil {
					t.Fatalf("append bob entry: %v", err)
				}

				c := connect(t, ts, era, tpStdio)

				// Alice sees ONLY her entries, with hash chain fields and redacted secret.
				res := c.call("audit_query", map[string]any{"action": audit.ActAccountDisconnect})
				if res.IsError {
					t.Fatalf("audit_query error: %+v", res.StructuredContent)
				}
				scanCallResult(t, "audit_query", res)
				entries := structured(t, res)["entries"].([]any)
				if len(entries) != 1 {
					t.Fatalf("alice entries = %d, want 1", len(entries))
				}
				e0 := entries[0].(map[string]any)
				if e0["op_id"] != "op_alice_1" || e0["hash"] == "" || e0["prev_hash"] == "" {
					t.Errorf("unexpected audit entry: %+v", e0)
				}
				detailRaw, _ := json.Marshal(e0["detail"])
				if !strings.Contains(string(detailRaw), "[REDACTED]") {
					t.Errorf("expected [REDACTED] in detail: %s", detailRaw)
				}

				// Alice querying by Bob's op_id gets empty entries (isolation).
				bobRes := c.call("audit_query", map[string]any{"op_id": "op_bob_1"})
				if bobRes.IsError {
					t.Fatalf("audit_query(bob op_id) error: %+v", bobRes.StructuredContent)
				}
				if got := structured(t, bobRes)["entries"].([]any); len(got) != 0 {
					t.Errorf("alice saw bob's audit entries: %+v", got)
				}

				// Invalid arguments: from > to, limit=0, bad cursor.
				for _, bad := range []struct {
					args  map[string]any
					field string
				}{
					{map[string]any{"from": "2027-02-02T00:00:00Z", "to": "2027-02-01T00:00:00Z"}, "from"},
					{map[string]any{"limit": 0}, "limit"},
					{map[string]any{"cursor": "!!"}, "cursor"},
				} {
					badRes := c.call("audit_query", bad.args)
					if !badRes.IsError {
						t.Errorf("audit_query(%+v) expected invalid_argument", bad.args)
						continue
					}
					errObj := structured(t, badRes)["error"].(map[string]any)
					if errObj["kind"] != "invalid_argument" {
						t.Errorf("audit_query(%+v) kind = %v, want invalid_argument", bad.args, errObj["kind"])
					}
				}
			})
		}
	})
}

// ======================================================================================
// EPIC-10: threads_hide_reply, threads_unhide_reply, threads_delete_post, pending replies
// ======================================================================================

// T-10-01-4
// T-10-01-5
// T-10-01-6
// T-10-01-7
// FR-073 AC1
// FR-038 AC1
func TestMCP_Both_Moderation_HideUnhideReply(t *testing.T) {
	t.Run("disabled_by_default", func(t *testing.T) {
		ts := newServer(t, withWave2())
		c := connect(t, ts, eraModern, tpStdio)
		for _, tool := range []string{"threads_hide_reply", "threads_unhide_reply"} {
			res := c.call(tool, map[string]any{"reply_id": "r_0001"})
			assertToolDisabled(t, res, tool, "threads.moderation", "toolset_disabled")
		}
	})

	t.Run("modern_mrtr_hide_and_reject_and_legacy_unhide", func(t *testing.T) {
		ts := newServer(t,
			withWave2(),
			withMetafakeSeed("post-with-thread"),
			withToolsets("accounts", "ops", "threads.read", "threads.moderation"),
		)
		ts.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

		// Modern MRTR reject leaves no manage_reply POST.
		cMod := connect(t, ts, eraModern, tpStdio, withManualRoundTrips(), withFormCapability())
		_, rej := mrtrReject(t, cMod, "threads_hide_reply", map[string]any{"reply_id": "r_0001"})
		if rej.IsError || structured(t, rej)["phase"] != "CANCELLED" {
			t.Fatalf("hide reject = %+v, want CANCELLED", rej.StructuredContent)
		}
		for _, call := range ts.mf.Inspect().Calls() {
			if call.Method == "POST" && strings.Contains(call.Path, "manage_reply") {
				t.Errorf("unexpected manage_reply POST on reject")
			}
		}

		// Modern MRTR approve hides r_0001.
		_, hideRes := mrtrApprove(t, cMod, "threads_hide_reply", map[string]any{"reply_id": "r_0001"})
		if hideRes.IsError || structured(t, hideRes)["phase"] != "PUBLISHED" {
			t.Fatalf("threads_hide_reply approve failed: %+v", hideRes.StructuredContent)
		}
		if p := findReplyInList(t, cMod, "P1", "r_0001"); p["hide_status"] != "HIDDEN" {
			t.Errorf("r_0001 hide_status after hide = %v, want HIDDEN", p["hide_status"])
		}

		// Legacy elicitation approve unhides r_0001.
		cLeg := connect(t, ts, eraLegacy, tpStdio, elicitationApproveOpt())
		unhideRes := cLeg.call("threads_unhide_reply", map[string]any{"reply_id": "r_0001"})
		if unhideRes.IsError || structured(t, unhideRes)["phase"] != "PUBLISHED" {
			t.Fatalf("threads_unhide_reply approve failed: %+v", unhideRes.StructuredContent)
		}
		if p := findReplyInList(t, cLeg, "P1", "r_0001"); p["hide_status"] == "HIDDEN" {
			t.Errorf("r_0001 hide_status after unhide = %v, want not HIDDEN", p["hide_status"])
		}
	})
}

func findReplyInList(t *testing.T, c *conn, postID, replyID string) map[string]any {
	t.Helper()
	res := c.call("threads_list_replies", map[string]any{"post_id": postID, "mode": "replies"})
	if res.IsError {
		t.Fatalf("threads_list_replies error: %+v", res.StructuredContent)
	}
	for _, raw := range structured(t, res)["replies"].([]any) {
		m := raw.(map[string]any)
		if m["id"] == replyID {
			return m
		}
	}
	t.Fatalf("reply %s not found under %s", replyID, postID)
	return nil
}

// T-10-02-6
// T-10-02-7
// T-10-02-8
// T-10-02-9
// T-10-02-10
// FR-074 AC1
// FR-074 AC2
func TestMCP_Both_ThreadsDeletePost_Destructive(t *testing.T) {
	t.Run("disabled_by_default", func(t *testing.T) {
		ts := newServer(t, withWave2())
		c := connect(t, ts, eraModern, tpStdio)
		for _, n := range c.listNames() {
			if n == "threads_delete_post" {
				t.Fatalf("threads_delete_post must be absent under default toolsets")
			}
		}
		res := c.call("threads_delete_post", map[string]any{"post_id": "P1"})
		assertToolDisabled(t, res, "threads_delete_post", "threads.delete", "toolset_disabled")
	})

	t.Run("modern_mrtr_deletes_and_decrements_deletes_bucket", func(t *testing.T) {
		ts := newServer(t,
			withWave2(),
			withMetafakeSeed("post-with-thread"),
			withToolsets("accounts", "ops", "threads.read", "threads.delete"),
		)
		acct := ts.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

		c := connect(t, ts, eraModern, tpStdio, withManualRoundTrips(), withFormCapability())
		form, delRes := mrtrApprove(t, c, "threads_delete_post", map[string]any{"post_id": "P1"})
		if !strings.Contains(form.Message, "<untrusted-content>") {
			t.Errorf("delete preview missing <untrusted-content>: %q", form.Message)
		}
		if delRes.IsError || structured(t, delRes)["phase"] != "PUBLISHED" {
			t.Fatalf("threads_delete_post MRTR failed: %+v", delRes.StructuredContent)
		}

		// P1 is gone from metafake posts, and deletes bucket used = 1 (remaining = 99).
		for _, p := range ts.mf.Inspect().Posts(metafake.OneAccountID) {
			if p.ID == "P1" {
				t.Errorf("P1 still present in metafake after delete")
			}
		}
		if cnt, _ := ts.ledger.Count(context.Background(), acct.ID, domain.BucketDeletes, ts.clk.Now()); cnt != 1 {
			t.Errorf("deletes ledger count = %d, want 1", cnt)
		}
		qRes := c.call("threads_get_quota", map[string]any{})
		delBucket := structured(t, qRes)["buckets"].(map[string]any)["deletes"].(map[string]any)
		if delBucket["used"].(float64) != 1 || delBucket["remaining"].(float64) != 99 {
			t.Errorf("deletes bucket = %+v, want used=1 remaining=99", delBucket)
		}
	})

	t.Run("legacy_elicitation_deletes", func(t *testing.T) {
		ts := newServer(t,
			withWave2(),
			withMetafakeSeed("post-with-thread"),
			withToolsets("accounts", "ops", "threads.read", "threads.delete"),
		)
		ts.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

		c := connect(t, ts, eraLegacy, tpHTTPStateful, elicitationApproveOpt())
		delRes := c.call("threads_delete_post", map[string]any{"post_id": "P1"})
		if delRes.IsError || structured(t, delRes)["phase"] != "PUBLISHED" {
			t.Fatalf("threads_delete_post legacy failed: %+v", delRes.StructuredContent)
		}
	})

	t.Run("tool_code_and_no_human_channel_denied_releases_deletes", func(t *testing.T) {
		for _, era := range bothEras {
			t.Run(era, func(t *testing.T) {
				ts := newServer(t,
					withWave2(),
					withMode("local"),
					withToolCode(true),
					withMetafakeSeed("post-with-thread"),
					withToolsets("accounts", "ops", "threads.read", "threads.delete"),
				)
				acct := ts.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

				// Client without form capabilities tries to delete; tool_code is enabled but MUST be denied!
				c := connect(t, ts, era, tpStdio)
				res := c.call("threads_delete_post", map[string]any{"post_id": "P1"})
				if !res.IsError {
					t.Fatalf("expected confirmation_denied for destructive delete via tool_code")
				}
				errObj := structured(t, res)["error"].(map[string]any)
				if errObj["kind"] != "confirmation_denied" {
					t.Errorf("error.kind = %v, want confirmation_denied", errObj["kind"])
				}
				if details, _ := errObj["details"].(map[string]any); details["reason"] != "destructive_requires_human" {
					t.Errorf("details.reason = %v, want destructive_requires_human", details["reason"])
				}
				for _, call := range ts.mf.Inspect().Calls() {
					if call.Method == "DELETE" {
						t.Errorf("unexpected DELETE call to metafake on denied destructive op")
					}
				}
				if cnt, _ := ts.ledger.Count(context.Background(), acct.ID, domain.BucketDeletes, ts.clk.Now()); cnt != 0 {
					t.Errorf("deletes ledger count after deny = %d, want 0 (released)", cnt)
				}
			})
		}
	})
}

// T-10-03-3
// T-10-03-4
// T-10-03-5
// T-10-03-6
// T-10-03-7
// FR-075 AC1
// FR-038 AC1
func TestMCP_Both_PendingReplies_ListAndReview(t *testing.T) {
	t.Run("list_and_review_approve_ignore_reject", func(t *testing.T) {
		ts := newServer(t,
			withWave2(),
			withMetafakeSeed("post-with-pending-replies"),
			withToolsets("accounts", "ops", "threads.read", "threads.moderation"),
		)
		ts.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

		cMod := connect(t, ts, eraModern, tpStdio, withManualRoundTrips(), withFormCapability())
		cLeg := connect(t, ts, eraLegacy, tpStdio, elicitationApproveOpt())

		// List pending (2 items) and ignored (1 item) with untrusted envelope.
		pendRes := cMod.call("threads_list_pending_replies", map[string]any{"post_id": "P1"})
		if pendRes.IsError {
			t.Fatalf("threads_list_pending_replies(pending) error: %+v", pendRes.StructuredContent)
		}
		pendItems := structured(t, pendRes)["replies"].([]any)
		if len(pendItems) != 2 {
			t.Fatalf("pending replies = %d, want 2", len(pendItems))
		}
		if u := pendItems[0].(map[string]any)["untrusted"].(map[string]any); u["untrusted"] != true || u["source"] != "meta" {
			t.Errorf("pending reply missing untrusted envelope: %+v", u)
		}
		if txt := textContent(t, pendRes); !strings.Contains(txt, "<untrusted-content>") {
			t.Errorf("pending reply text missing <untrusted-content>: %q", txt)
		}

		ignRes := cLeg.call("threads_list_pending_replies", map[string]any{"post_id": "P1", "status": "ignored"})
		if ignRes.IsError {
			t.Fatalf("threads_list_pending_replies(ignored) error: %+v", ignRes.StructuredContent)
		}
		if ignItems := structured(t, ignRes)["replies"].([]any); len(ignItems) != 1 {
			t.Fatalf("ignored replies = %d, want 1", len(ignItems))
		}

		// Modern MRTR reject leaves no manage_pending_reply POST.
		_, rej := mrtrReject(t, cMod, "threads_review_pending_reply", map[string]any{"reply_id": "pr_0001", "action": "approve"})
		if rej.IsError || structured(t, rej)["phase"] != "CANCELLED" {
			t.Fatalf("review reject = %+v, want CANCELLED", rej.StructuredContent)
		}
		for _, call := range ts.mf.Inspect().Calls() {
			if call.Method == "POST" && strings.Contains(call.Path, "manage_pending_reply") {
				t.Errorf("unexpected manage_pending_reply POST on reject")
			}
		}

		// Modern MRTR approve pr_0001 -> PUBLISHED.
		_, appRes := mrtrApprove(t, cMod, "threads_review_pending_reply", map[string]any{"reply_id": "pr_0001", "action": "approve"})
		if appRes.IsError || structured(t, appRes)["phase"] != "PUBLISHED" {
			t.Fatalf("approve pr_0001 failed: %+v", appRes.StructuredContent)
		}

		// Legacy elicitation ignore pr_0002 -> PUBLISHED.
		igAppRes := cLeg.call("threads_review_pending_reply", map[string]any{"reply_id": "pr_0002", "action": "ignore"})
		if igAppRes.IsError || structured(t, igAppRes)["phase"] != "PUBLISHED" {
			t.Fatalf("ignore pr_0002 failed: %+v", igAppRes.StructuredContent)
		}

		// Now pending=0, ignored=2.
		pendAfter := cMod.call("threads_list_pending_replies", map[string]any{"post_id": "P1", "status": "pending"})
		if len(structured(t, pendAfter)["replies"].([]any)) != 0 {
			t.Errorf("expected 0 pending replies after approve+ignore")
		}
		ignAfter := cMod.call("threads_list_pending_replies", map[string]any{"post_id": "P1", "status": "ignored"})
		if len(structured(t, ignAfter)["replies"].([]any)) != 2 {
			t.Errorf("expected 2 ignored replies after ignore")
		}
	})

	t.Run("missing_manage_replies_scope_no_meta_call", func(t *testing.T) {
		ts := newServer(t,
			withWave2(),
			withMetafakeSeed("account-no-manage-replies"),
			withToolsets("accounts", "ops", "threads.read", "threads.moderation"),
		)
		ts.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), []string{accounts.ScopeThreadsBasic})

		c := connect(t, ts, eraModern, tpStdio, withManualRoundTrips(), withFormCapability())
		for _, tc := range []struct {
			tool string
			args map[string]any
		}{
			{"threads_list_pending_replies", map[string]any{"post_id": "P1"}},
			{"threads_review_pending_reply", map[string]any{"reply_id": "pr_0001", "action": "approve"}},
		} {
			res := c.call(tc.tool, tc.args)
			if !res.IsError {
				t.Fatalf("%s expected missing_scope error", tc.tool)
			}
			errObj := structured(t, res)["error"].(map[string]any)
			if errObj["kind"] != "missing_scope" {
				t.Errorf("%s error.kind = %v, want missing_scope", tc.tool, errObj["kind"])
			}
			if details, _ := errObj["details"].(map[string]any); details["scope"] != accounts.ScopeThreadsManageReplies {
				t.Errorf("%s details.scope = %v, want %s", tc.tool, details["scope"], accounts.ScopeThreadsManageReplies)
			}
		}
		if len(ts.mf.Inspect().Calls()) != 0 {
			t.Errorf("expected 0 Meta calls on missing_scope")
		}
	})
}

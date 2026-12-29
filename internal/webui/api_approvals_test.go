package webui_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
)

func TestWebUI_Approvals_BearerSelfApprovalRejected403(t *testing.T) {
	// 1. Daemon mode Bearer token MUST return 403 on POST /api/v1/approvals/{op_id}/decision.
	hDaemon := newStudioHarness(t, harnessOpts{mode: "daemon"})
	op, err := hDaemon.opsSvc.Prepare(context.Background(), ops.PrepareInput{
		Principal: "local",
		AccountID: "acc_local",
		Intent:    domain.PostIntent{Text: "Agent trying to self-approve"},
		Preview:   "Agent trying to self-approve",
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	rec := hDaemon.doJSON(http.MethodPost, "http://127.0.0.1:8765/api/v1/approvals/"+op.ID+"/decision", map[string]any{
		"decision":        "approve",
		"expected_digest": op.PayloadDigest,
	}, nil, "", hDaemon.daemonTok)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("daemon bearer approval status = %d body=%s, want 403", rec.Code, rec.Body.String())
	}

	// 2. Remote mode OAuth Bearer token MUST also return 403.
	hRemote := newStudioHarness(t, harnessOpts{mode: "remote"})
	opR, err := hRemote.opsSvc.Prepare(context.Background(), ops.PrepareInput{
		Principal: "prn_alice",
		AccountID: "acc_alice",
		Intent:    domain.PostIntent{Text: "Remote AI self-approve"},
		Preview:   "Remote AI self-approve",
	})
	if err != nil {
		t.Fatalf("Prepare remote: %v", err)
	}
	recR := hRemote.doJSON(http.MethodPost, "https://studio.example.test/api/v1/approvals/"+opR.ID+"/decision", map[string]any{
		"decision":        "approve",
		"expected_digest": opR.PayloadDigest,
	}, nil, "", "oauth_bearer_alice")
	if recR.Code != http.StatusForbidden {
		t.Fatalf("remote OAuth bearer approval status = %d body=%s, want 403", recR.Code, recR.Body.String())
	}
}

func TestWebUI_Approvals_ApproveRejectDigestMismatchAndEditReprepare(t *testing.T) {
	h := newStudioHarness(t, harnessOpts{mode: "daemon"})
	cookie, csrf := h.daemonLogin()

	op1, err := h.opsSvc.Prepare(context.Background(), ops.PrepareInput{
		Principal: "local",
		AccountID: "acc_1",
		Intent:    domain.PostIntent{Text: "<script>alert(1)</script> Hello"},
		Preview:   "<script>alert(1)</script> Hello",
	})
	if err != nil {
		t.Fatalf("Prepare op1: %v", err)
	}

	// GET /api/v1/approvals returns untrusted envelope with JSON-escaped XSS payload.
	listRec := h.doJSON(http.MethodGet, "http://127.0.0.1:8765/api/v1/approvals", nil, cookie, "", "")
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/approvals status = %d", listRec.Code)
	}
	if strings.Contains(listRec.Body.String(), "<script>") {
		t.Fatalf("raw unescaped <script> tag in JSON response: %s", listRec.Body.String())
	}
	var listResp struct {
		Items []struct {
			OpID          string `json:"op_id"`
			PayloadDigest string `json:"payload_digest"`
			Preview       struct {
				Text      string `json:"text"`
				Untrusted bool   `json:"untrusted"`
				Source    string `json:"source"`
			} `json:"preview"`
		} `json:"items"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil || len(listResp.Items) != 1 {
		t.Fatalf("unexpected approvals list: err=%v resp=%+v", err, listResp)
	}
	if !listResp.Items[0].Preview.Untrusted || listResp.Items[0].Preview.Source != "meta" {
		t.Fatalf("expected untrusted meta envelope, got %+v", listResp.Items[0].Preview)
	}

	// Digest mismatch -> 409 Conflict.
	badDigest := h.doJSON(http.MethodPost, "http://127.0.0.1:8765/api/v1/approvals/"+op1.ID+"/decision", map[string]any{
		"decision":        "approve",
		"expected_digest": "wrong_digest",
	}, cookie, csrf, "")
	if badDigest.Code != http.StatusConflict {
		t.Fatalf("digest mismatch status = %d, want 409", badDigest.Code)
	}

	// Edit & Re-Prepare mints fresh op_id + fresh digest and cancels old op1.
	editRec := h.doJSON(http.MethodPost, "http://127.0.0.1:8765/api/v1/approvals/"+op1.ID+"/decision", map[string]any{
		"decision":        "edit_reprepare",
		"expected_digest": op1.PayloadDigest,
		"edited_text":     "Clean edited copy",
	}, cookie, csrf, "")
	if editRec.Code != http.StatusCreated {
		t.Fatalf("edit_reprepare status = %d body=%s, want 201", editRec.Code, editRec.Body.String())
	}
	var fresh struct {
		OpID          string `json:"op_id"`
		PayloadDigest string `json:"payload_digest"`
	}
	_ = json.Unmarshal(editRec.Body.Bytes(), &fresh)
	if fresh.OpID == "" || fresh.OpID == op1.ID || fresh.PayloadDigest == op1.PayloadDigest {
		t.Fatalf("expected fresh op_id & digest, got %+v", fresh)
	}

	// Approve fresh op with exact digest -> 200 + job_id.
	appRec := h.doJSON(http.MethodPost, "http://127.0.0.1:8765/api/v1/approvals/"+fresh.OpID+"/decision", map[string]any{
		"decision":        "approve",
		"expected_digest": fresh.PayloadDigest,
	}, cookie, csrf, "")
	if appRec.Code != http.StatusOK {
		t.Fatalf("approve status = %d body=%s, want 200", appRec.Code, appRec.Body.String())
	}
	var appOut struct {
		Phase string `json:"phase"`
		JobID string `json:"job_id"`
	}
	_ = json.Unmarshal(appRec.Body.Bytes(), &appOut)
	if appOut.Phase != "APPROVED" || appOut.JobID == "" {
		t.Fatalf("unexpected approve response: %+v", appOut)
	}
}

func TestWebUI_Approvals_DestructivePhraseCheck(t *testing.T) {
	h := newStudioHarness(t, harnessOpts{mode: "daemon"})
	cookie, csrf := h.daemonLogin()

	op, err := h.opsSvc.Prepare(context.Background(), ops.PrepareInput{
		Principal: "local",
		AccountID: "acc_1",
		Intent:    domain.DeletePostIntent{PostID: "post_777"},
		Preview:   "Delete Threads post post_777",
	})
	if err != nil {
		t.Fatalf("Prepare destructive: %v", err)
	}

	// Missing confirmation phrase -> 403.
	recDeny := h.doJSON(http.MethodPost, "http://127.0.0.1:8765/api/v1/approvals/"+op.ID+"/decision", map[string]any{
		"decision":        "approve",
		"expected_digest": op.PayloadDigest,
		"reauth_confirm":  "",
	}, cookie, csrf, "")
	if recDeny.Code != http.StatusForbidden {
		t.Fatalf("destructive missing phrase status = %d, want 403", recDeny.Code)
	}

	// Scheduling destructive -> 403.
	recSched := h.doJSON(http.MethodPost, "http://127.0.0.1:8765/api/v1/approvals/"+op.ID+"/decision", map[string]any{
		"decision":        "schedule",
		"expected_digest": op.PayloadDigest,
		"schedule_at":     h.clk.Now().Add(2 * time.Hour).Format(time.RFC3339),
		"reauth_confirm":  confirm.DestructiveConfirmPhrase(op.ID),
	}, cookie, csrf, "")
	if recSched.Code != http.StatusForbidden {
		t.Fatalf("destructive schedule status = %d, want 403", recSched.Code)
	}

	// Exact phrase -> 200.
	recOK := h.doJSON(http.MethodPost, "http://127.0.0.1:8765/api/v1/approvals/"+op.ID+"/decision", map[string]any{
		"decision":        "approve",
		"expected_digest": op.PayloadDigest,
		"reauth_confirm":  confirm.DestructiveConfirmPhrase(op.ID),
	}, cookie, csrf, "")
	if recOK.Code != http.StatusOK {
		t.Fatalf("destructive approve with phrase status = %d body=%s, want 200", recOK.Code, recOK.Body.String())
	}
}

func TestWebUI_MediaPreview_PrincipalScoped(t *testing.T) {
	h := newStudioHarness(t, harnessOpts{mode: "remote"})
	cookieAlice, _ := h.remoteLogin("prn_alice", "alice")
	cookieBob, _ := h.remoteLogin("prn_bob", "bob")

	// Stage a tiny valid JPEG-like blob via MemHost + staged_media row.
	data := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01, 0xFF, 0xD9}
	urlStr, err := h.memHost.Put(context.Background(), "m/2026/preview.jpg", "image/jpeg", data, time.Hour)
	if err != nil {
		t.Fatalf("memHost.Put: %v", err)
	}
	_, err = h.db.SQL().ExecContext(context.Background(), `
		INSERT INTO staged_media (id, principal_id, host, key, url, content_type, bytes, sha256, expires_at, downloads_left, probe_status)
		VALUES ('med_001', 'prn_alice', 'mem', 'm/2026/preview.jpg', ?, 'image/jpeg', ?, 'abc', ?, 5, '{"state":"staged"}')
	`, urlStr, len(data), h.clk.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano))
	if err != nil {
		t.Fatalf("insert staged_media: %v", err)
	}

	// Owner gets image bytes.
	recAlice := h.doJSON(http.MethodGet, "https://studio.example.test/api/v1/media/med_001", nil, cookieAlice, "", "")
	if recAlice.Code != http.StatusOK {
		t.Fatalf("owner GET media status = %d body=%s", recAlice.Code, recAlice.Body.String())
	}
	if !bytes.Equal(recAlice.Body.Bytes(), data) {
		t.Fatalf("media bytes mismatch")
	}

	// Foreign principal gets 404.
	recBob := h.doJSON(http.MethodGet, "https://studio.example.test/api/v1/media/med_001", nil, cookieBob, "", "")
	if recBob.Code != http.StatusNotFound {
		t.Fatalf("foreign principal GET media status = %d, want 404", recBob.Code)
	}
}

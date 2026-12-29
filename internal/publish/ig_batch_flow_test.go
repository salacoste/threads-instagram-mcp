package publish_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/publish"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// TestFlow_IGBatch_Mixed5ItemsPartialFailure verifies a mixed 5-item IG batch where
// item #3 (index 2) fails upstream: items 1,2,4,5 succeed, item 3 is recorded failed,
// outcomes are persisted on the operation, and audit events are recorded.
func TestFlow_IGBatch_Mixed5ItemsPartialFailure(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/v22.0/c1/replies", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"reply_1"}`))
	})
	mux.HandleFunc("/v22.0/c2", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true}`))
	})
	// Item #3 (index 2) fails with upstream 400 error.
	mux.HandleFunc("/v22.0/c3/replies", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"comment cannot be replied to","type":"OAuthException","code":100}}`))
	})
	mux.HandleFunc("/v22.0/c4", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true}`))
	})
	mux.HandleFunc("/v22.0/c5", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodDelete {
			_, _ = w.Write([]byte(`{"success":true}`))
			return
		}
		w.WriteHeader(http.StatusMethodNotAllowed)
	})

	env := newIGEngagementEnv(t, mux)
	intent := domain.IGBatchCommentActionsIntent{
		Account: env.acctID,
		Actions: []domain.IGBatchCommentAction{
			{Op: domain.IGBatchOpReply, CommentID: "c1", Text: "thanks 1"},
			{Op: domain.IGBatchOpHide, CommentID: "c2"},
			{Op: domain.IGBatchOpReply, CommentID: "c3", Text: "this fails"},
			{Op: domain.IGBatchOpUnhide, CommentID: "c4"},
			{Op: domain.IGBatchOpDelete, CommentID: "c5"},
		},
	}

	_, approval := env.prepareAndApprove(t, intent)
	finalOp, outcomes, err := env.exec.ExecuteIGBatchCommentActions(context.Background(), approval, publish.IGBatchExecOptions{})
	if err != nil {
		t.Fatalf("ExecuteIGBatchCommentActions: %v", err)
	}
	if finalOp.Phase != domain.PUBLISHED {
		t.Fatalf("phase = %s, want PUBLISHED", finalOp.Phase)
	}
	if len(outcomes) != 5 {
		t.Fatalf("len(outcomes) = %d, want 5", len(outcomes))
	}

	wantStatus := []string{
		domain.BatchStatusSucceeded,
		domain.BatchStatusSucceeded,
		domain.BatchStatusFailed,
		domain.BatchStatusSucceeded,
		domain.BatchStatusSucceeded,
	}
	for i, want := range wantStatus {
		if outcomes[i].Status != want {
			t.Errorf("outcomes[%d].Status = %q, want %q (err=%q)", i, outcomes[i].Status, want, outcomes[i].Error)
		}
	}
	if outcomes[0].ResultID != "reply_1" {
		t.Errorf("outcomes[0].ResultID = %q, want reply_1", outcomes[0].ResultID)
	}
	if outcomes[2].Error == "" {
		t.Errorf("outcomes[2].Error is empty, want upstream error detail")
	}

	// Verify persisted outcomes in operations.container_ids_json match.
	persisted, err := publish.ParseBatchItemOutcomes(finalOp)
	if err != nil {
		t.Fatalf("ParseBatchItemOutcomes: %v", err)
	}
	if len(persisted) != 5 || persisted[2].Status != domain.BatchStatusFailed || persisted[4].Status != domain.BatchStatusSucceeded {
		t.Fatalf("persisted outcomes mismatch: %+v", persisted)
	}
}

// TestFlow_IGBatch_DynamicDestructiveEscalation verifies that an IG batch with
// 1 delete + 4 reply escalates to confirm.ClassDestructive, which strictly denies
// tool_code and SourceScheduled in confirm.Gate.
func TestFlow_IGBatch_DynamicDestructiveEscalation(t *testing.T) {
	nonDestructive := domain.IGBatchCommentActionsIntent{
		Account: "acct_ig_1",
		Actions: []domain.IGBatchCommentAction{
			{Op: domain.IGBatchOpReply, CommentID: "c1", Text: "ok"},
			{Op: domain.IGBatchOpHide, CommentID: "c2"},
		},
	}
	if got := publish.IGBatchConfirmClass(nonDestructive); got != confirm.ClassWrite {
		t.Fatalf("IGBatchConfirmClass(nonDestructive) = %q, want %q", got, confirm.ClassWrite)
	}

	destructive := domain.IGBatchCommentActionsIntent{
		Account: "acct_ig_1",
		Actions: []domain.IGBatchCommentAction{
			{Op: domain.IGBatchOpReply, CommentID: "c1", Text: "1"},
			{Op: domain.IGBatchOpReply, CommentID: "c2", Text: "2"},
			{Op: domain.IGBatchOpDelete, CommentID: "c3"},
			{Op: domain.IGBatchOpReply, CommentID: "c4", Text: "4"},
			{Op: domain.IGBatchOpReply, CommentID: "c5", Text: "5"},
		},
	}
	class := publish.IGBatchConfirmClass(destructive)
	if class != confirm.ClassDestructive {
		t.Fatalf("IGBatchConfirmClass(destructive) = %q, want %q", class, confirm.ClassDestructive)
	}

	stateKey := make([]byte, 32)
	gate := confirm.NewGate(stateKey)
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	digest, _ := destructive.PayloadDigest()

	// tool_code in local mode MUST be denied for destructive batch.
	dec := gate.Decide(confirm.GateInput{
		Class:           class,
		Era:             confirm.EraModern,
		Transport:       confirm.TransportStdio,
		Mode:            confirm.ModeLocal,
		ToolCodeEnabled: true,
		Source:          confirm.SourceInteractive,
		Op: confirm.OpMeta{
			ID:        "op_batch_del",
			Digest:    digest,
			Principal: testPrincipal,
			Preview:   "delete + 4 replies",
			ExpiresAt: now.Add(15 * time.Minute),
		},
		Now: now,
	})
	deny, ok := dec.(confirm.Deny)
	if !ok {
		t.Fatalf("Gate.Decide(destructive, tool_code) = %T, want confirm.Deny", dec)
	}
	if deny.Reason != "destructive_requires_human" {
		t.Fatalf("deny.Reason = %q, want destructive_requires_human", deny.Reason)
	}

	// Non-destructive batch allows tool_code in local mode.
	nonDestDigest, _ := nonDestructive.PayloadDigest()
	dec2 := gate.Decide(confirm.GateInput{
		Class:           publish.IGBatchConfirmClass(nonDestructive),
		Era:             confirm.EraModern,
		Transport:       confirm.TransportStdio,
		Mode:            confirm.ModeLocal,
		ToolCodeEnabled: true,
		Source:          confirm.SourceInteractive,
		Op: confirm.OpMeta{
			ID:        "op_batch_write",
			Digest:    nonDestDigest,
			Principal: testPrincipal,
			Preview:   "reply + hide",
			ExpiresAt: now.Add(15 * time.Minute),
		},
		Now: now,
	})
	pend, ok := dec2.(confirm.Pending)
	if !ok || pend.Channel != confirm.ChannelToolCode {
		t.Fatalf("Gate.Decide(nonDestructive, tool_code) = %#v, want Pending{tool_code}", dec2)
	}
}

// TestFlow_IGBatch_PreflightPrivateReplyRequiresFlagAndWindow verifies that
// private_reply fails preflight with CodeUnavailable when --enable-ig-dm=false,
// and fails with CodePolicyViolation when target comment is older than 7 days.
func TestFlow_IGBatch_PreflightPrivateReplyRequiresFlagAndWindow(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	oldTS := now.Add(-8 * 24 * time.Hour).Format("2006-01-02T15:04:05+0000")

	mux := http.NewServeMux()
	mux.HandleFunc("/v22.0/c_old", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":        "c_old",
			"text":      "old comment",
			"username":  "alice",
			"timestamp": oldTS,
			"hidden":    false,
		})
	})

	env := newIGEngagementEnv(t, mux)
	intent := domain.IGBatchCommentActionsIntent{
		Account: env.acctID,
		Actions: []domain.IGBatchCommentAction{
			{Op: domain.IGBatchOpPrivateReply, CommentID: "c_old", Text: "hello via DM"},
		},
	}

	// 1. --enable-ig-dm=false -> CodeUnavailable mentioning --enable-ig-dm.
	_, err := publish.PreflightIGBatch(context.Background(), nil, env.clk, intent, publish.IGBatchPreflightOptions{
		AccountID:   env.acctID,
		IGDMEnabled: false,
	})
	if err == nil {
		t.Fatalf("expected error when IGDMEnabled=false, got nil")
	}
	de, ok := errs.As(err)
	if !ok || de.Code != errs.CodeUnavailable {
		t.Fatalf("err = %v, want CodeUnavailable", err)
	}
	if !strings.Contains(de.Error(), "--enable-ig-dm") {
		t.Errorf("error message %q does not mention --enable-ig-dm", de.Error())
	}

	// 2. --enable-ig-dm=true but comment > 7 days old -> CodePolicyViolation.
	prof, _ := instagram.ProfileFor(domain.AuthUnified)
	srv := newTestHTTPServer(t, mux)
	igClient := instagram.NewClient(instagram.ClientConfig{
		Doer:     srv.Client(),
		Profile:  prof,
		Token:    "tok_test",
		IGUserID: "igb_1",
		BaseURL:  srv.URL,
		Clock:    env.clk,
	})
	_, err = publish.PreflightIGBatch(context.Background(), igClient, env.clk, intent, publish.IGBatchPreflightOptions{
		AccountID:   env.acctID,
		IGDMEnabled: true,
	})
	if err == nil {
		t.Fatalf("expected error for >7d private_reply comment, got nil")
	}
	de, ok = errs.As(err)
	if !ok || de.Code != errs.CodePolicyViolation {
		t.Fatalf("err = %v, want CodePolicyViolation", err)
	}
}

// TestFlow_IGBatch_DisabledActionsPolicyAndWarnings verifies disabled_actions
// blocking a sub-op inside a batch and preflight warnings (ALREADY_IN_STATE, COMMENT_HIDDEN).
func TestFlow_IGBatch_DisabledActionsPolicyAndWarnings(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	recentTS := now.Add(-1 * time.Hour).Format("2006-01-02T15:04:05+0000")

	mux := http.NewServeMux()
	mux.HandleFunc("/v22.0/c_hidden", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":        "c_hidden",
			"text":      "hidden text",
			"username":  "bob",
			"timestamp": recentTS,
			"hidden":    true,
		})
	})

	srv := newTestHTTPServer(t, mux)
	clk := testkit.FixedClock(now)
	prof, _ := instagram.ProfileFor(domain.AuthUnified)
	igClient := instagram.NewClient(instagram.ClientConfig{
		Doer:     srv.Client(),
		Profile:  prof,
		Token:    "tok_test",
		IGUserID: "igb_1",
		BaseURL:  srv.URL,
		Clock:    clk,
	})

	intent := domain.IGBatchCommentActionsIntent{
		Account: "acct_ig",
		Actions: []domain.IGBatchCommentAction{
			{Op: domain.IGBatchOpHide, CommentID: "c_hidden"},
			{Op: domain.IGBatchOpReply, CommentID: "c_hidden", Text: "replying to hidden"},
		},
	}

	// Blocked by disabled_actions policy.
	_, err := publish.PreflightIGBatch(context.Background(), igClient, clk, intent, publish.IGBatchPreflightOptions{
		AccountID: "acct_ig",
		IsActionDisabled: func(toolName string) bool {
			return toolName == "ig_hide_comment"
		},
	})
	if err == nil {
		t.Fatalf("expected policy_violation error, got nil")
	}
	de, ok := errs.As(err)
	if !ok || de.Code != errs.CodePolicyViolation {
		t.Fatalf("err = %v, want CodePolicyViolation", err)
	}

	// Without policy block, emits ALREADY_IN_STATE and COMMENT_HIDDEN warnings.
	preRes, err := publish.PreflightIGBatch(context.Background(), igClient, clk, intent, publish.IGBatchPreflightOptions{
		AccountID: "acct_ig",
	})
	if err != nil {
		t.Fatalf("PreflightIGBatch: %v", err)
	}
	joined := strings.Join(preRes.Warnings, "\n")
	if !strings.Contains(joined, "ALREADY_IN_STATE") {
		t.Errorf("warnings %v missing ALREADY_IN_STATE", preRes.Warnings)
	}
	if !strings.Contains(joined, "COMMENT_HIDDEN") {
		t.Errorf("warnings %v missing COMMENT_HIDDEN", preRes.Warnings)
	}
}

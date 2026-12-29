package publish_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/publish"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

func newTestHTTPServer(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

type failingReplyRoundTripper struct {
	base            http.RoundTripper
	failReplySubstr string
}

func (f failingReplyRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodPost && strings.Contains(req.URL.Path, "/threads") && !strings.Contains(req.URL.Path, "threads_publish") && req.Body != nil {
		bodyBytes, err := io.ReadAll(req.Body)
		if err == nil {
			req.Body = io.NopCloser(bytes.NewReader(bodyBytes))
			if bytes.Contains(bodyBytes, []byte(f.failReplySubstr)) {
				rec := httptest.NewRecorder()
				rec.Header().Set("Content-Type", "application/json")
				rec.WriteHeader(http.StatusBadRequest)
				_, _ = rec.WriteString(`{"error":{"message":"reply rejected upstream","type":"OAuthException","code":100}}`)
				return rec.Result(), nil
			}
		}
	}
	return f.base.RoundTrip(req)
}

// TestFlow_ThreadsBatch_MixedPartialFailureAndQuotaTracking verifies a mixed Threads
// hide / approve_pending / reply / failing-reply / ignore_pending batch:
// - partial-failure isolation continues after item #3 fails
// - BucketReplies is incremented atomically ONLY for the 1 succeeded reply (not the failed reply)
// - per-item outcomes are persisted on the operation.
func TestFlow_ThreadsBatch_MixedPartialFailureAndQuotaTracking(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		env := newTestEnv(t, envOpts{
			seed: "post-with-pending-replies",
			rtWrap: func(base http.RoundTripper) http.RoundTripper {
				return failingReplyRoundTripper{base: base, failReplySubstr: "FAIL_THIS_REPLY"}
			},
		})

		ctx := context.Background()
		intent := domain.ThreadsBatchReplyActionsIntent{
			Account: env.acct.ID,
			Actions: []domain.ThreadsBatchReplyAction{
				{Op: domain.ThreadsBatchOpApprovePending, ReplyID: "pr_0001"},
				{Op: domain.ThreadsBatchOpHide, ReplyID: "pr_0001"},
				{Op: domain.ThreadsBatchOpReply, PostID: "P1", Text: "succeeded reply 1"},
				{Op: domain.ThreadsBatchOpReply, PostID: "P1", Text: "FAIL_THIS_REPLY"},
				{Op: domain.ThreadsBatchOpIgnorePending, ReplyID: "pr_0002"},
			},
		}

		op, err := env.opsSvc.Prepare(ctx, ops.PrepareInput{
			Principal: testPrincipal,
			AccountID: env.acct.ID,
			Intent:    intent,
			Preview:   "threads batch preview",
			Actor:     ops.ActorAgent,
		})
		if err != nil {
			t.Fatalf("ops.Prepare: %v", err)
		}
		approval := testkit.ApproveViaToolCode(t, env.codes, op)
		if _, err := env.opsSvc.Approve(ctx, approval); err != nil {
			t.Fatalf("ops.Approve: %v", err)
		}

		finalOp, outcomes, err := env.exec.ExecuteThreadsBatchReplyActions(ctx, approval, publish.ThreadsBatchExecOptions{
			Ledger: env.ledger,
		})
		if err != nil {
			t.Fatalf("ExecuteThreadsBatchReplyActions: %v", err)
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
			domain.BatchStatusSucceeded,
			domain.BatchStatusFailed,
			domain.BatchStatusSucceeded,
		}
		for i, want := range wantStatus {
			if outcomes[i].Status != want {
				t.Errorf("outcomes[%d].Status = %q, want %q (err=%q)", i, outcomes[i].Status, want, outcomes[i].Error)
			}
		}
		if outcomes[2].ResultID == "" {
			t.Errorf("outcomes[2].ResultID is empty, want published reply ID")
		}

		// Verify BucketReplies was incremented ONLY for the 1 succeeded reply (not the failed reply).
		usage, err := env.ledger.Usage(ctx, env.acct.ID, domain.BucketReplies)
		if err != nil {
			t.Fatalf("ledger.Usage: %v", err)
		}
		if usage.Used != 1 {
			t.Fatalf("BucketReplies used = %d, want 1 (only succeeded reply counted)", usage.Used)
		}

		persisted, err := publish.ParseBatchItemOutcomes(finalOp)
		if err != nil {
			t.Fatalf("ParseBatchItemOutcomes: %v", err)
		}
		if len(persisted) != 5 || persisted[3].Status != domain.BatchStatusFailed {
			t.Fatalf("persisted outcomes mismatch: %+v", persisted)
		}
	})
}

// TestFlow_ThreadsBatch_PreflightDisabledActionsAndQuotaHeadroom verifies
// disabled_actions blocking a sub-op and BucketReplies headroom enforcement.
func TestFlow_ThreadsBatch_PreflightDisabledActionsAndQuotaHeadroom(t *testing.T) {
	clk := testkit.FixedClock(time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC))
	db := testkit.NewDB(t)
	ledger := quota.NewLedger(db.DB, clk, testkit.SeqIDGen(), quota.Limits{
		domain.BucketReplies: 1,
	})

	intent := domain.ThreadsBatchReplyActionsIntent{
		Account: "acct_th_1",
		Actions: []domain.ThreadsBatchReplyAction{
			{Op: domain.ThreadsBatchOpHide, ReplyID: "r1"},
			{Op: domain.ThreadsBatchOpReply, PostID: "p1", Text: "reply 1"},
			{Op: domain.ThreadsBatchOpReply, PostID: "p1", Text: "reply 2"},
		},
	}

	// 1. disabled_actions blocks threads_hide_reply -> CodePolicyViolation.
	_, err := publish.PreflightThreadsBatch(context.Background(), intent, publish.ThreadsBatchPreflightOptions{
		AccountID: "acct_th_1",
		IsActionDisabled: func(toolName string) bool {
			return toolName == "threads_hide_reply"
		},
	})
	if err == nil {
		t.Fatalf("expected CodePolicyViolation, got nil")
	}
	de, ok := errs.As(err)
	if !ok || de.Code != errs.CodePolicyViolation {
		t.Fatalf("err = %v, want CodePolicyViolation", err)
	}

	// 2. Quota limit is 1, batch needs 2 replies -> CodeQuotaExceeded.
	_, err = publish.PreflightThreadsBatch(context.Background(), intent, publish.ThreadsBatchPreflightOptions{
		AccountID:  "acct_th_1",
		QuotaUsage: ledger,
	})
	if err == nil {
		t.Fatalf("expected CodeQuotaExceeded, got nil")
	}
	de, ok = errs.As(err)
	if !ok || de.Code != errs.CodeQuotaExceeded {
		t.Fatalf("err = %v, want CodeQuotaExceeded", err)
	}
}

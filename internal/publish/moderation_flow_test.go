package publish_test

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

func replyHideStatus(t testing.TB, e *testEnv, postID, replyID string) string {
	t.Helper()
	conv, err := e.api.Conversation(context.Background(), metafake.OneAccountToken, postID, threads.PageOptions{Limit: 100})
	if err != nil {
		t.Fatalf("Conversation(%s): %v", postID, err)
	}
	for _, r := range conv.Replies {
		if r.ID == replyID {
			return r.HideStatus
		}
	}
	t.Fatalf("reply %s not found in Conversation(%s)", replyID, postID)
	return ""
}

// T-10-01-2
// FR-073 AC1
func TestFlow_HideReply_Approved_HiddenOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{seed: "post-with-thread"})

		// Hide r_0002.
		_, approval := prepareAndApprove(t, e, domain.HideReplyIntent{ReplyID: "r_0002"})
		op, err := e.exec.Execute(context.Background(), approval)
		if err != nil || op.Phase != domain.PUBLISHED {
			t.Fatalf("Execute hide_reply: phase=%s err=%v", op.Phase, err)
		}
		if n := countCalls(e.mf.Inspect().Calls(), "threads_create"); n != 0 {
			t.Errorf("hide_reply created %d containers, want 0", n)
		}
		if st := replyHideStatus(t, e, "P1", "r_0002"); st != "HIDDEN" {
			t.Fatalf("r_0002 hide_status = %q, want HIDDEN", st)
		}

		// Unhide r_0002.
		_, approval2 := prepareAndApprove(t, e, domain.UnhideReplyIntent{ReplyID: "r_0002"})
		op2, err := e.exec.Execute(context.Background(), approval2)
		if err != nil || op2.Phase != domain.PUBLISHED {
			t.Fatalf("Execute unhide_reply: phase=%s err=%v", op2.Phase, err)
		}
		if st := replyHideStatus(t, e, "P1", "r_0002"); st == "HIDDEN" {
			t.Fatalf("r_0002 hide_status after unhide = %q, want NOT_HUSHED", st)
		}
	})
}

// T-10-01-3
// FR-073 AC1
func TestFlow_HideReply_DropAfterCommit_ReconciledHidden(t *testing.T) {
	t.Run("DropAfterCommit", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newTestEnv(t, envOpts{seed: "post-with-thread"})
			e.mf.Faults().Add(metafake.Fault{
				Kind:     metafake.DropAfterCommit,
				Endpoint: "manage_reply",
				Times:    1,
			})

			_, approval := prepareAndApprove(t, e, domain.HideReplyIntent{ReplyID: "r_0002"})
			op, err := e.exec.Execute(context.Background(), approval)
			if err != nil || op.Phase != domain.OUTCOME_UNKNOWN {
				t.Fatalf("Execute hide_reply: phase=%s err=%v, want OUTCOME_UNKNOWN", op.Phase, err)
			}

			reconciled, err := e.rec.ReconcileOne(context.Background(), op.ID)
			if err != nil || reconciled.Phase != domain.PUBLISHED {
				t.Fatalf("ReconcileOne hide_reply: phase=%s err=%v, want PUBLISHED", reconciled.Phase, err)
			}
			if st := replyHideStatus(t, e, "P1", "r_0002"); st != "HIDDEN" {
				t.Fatalf("r_0002 hide_status = %q, want HIDDEN", st)
			}
			if n := countCalls(e.mf.Inspect().Calls(), "manage_reply"); n < 1 || n > 2 {
				t.Errorf("manage_reply POST count = %d, want 1 or 2", n)
			}
		})
	})

	t.Run("TimeoutBeforeCommit_RetriesOnce", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newTestEnv(t, envOpts{seed: "post-with-thread"})
			e.mf.Faults().Add(metafake.Fault{
				Kind:     metafake.Timeout,
				Endpoint: "manage_reply",
				Times:    1,
			})

			_, approval := prepareAndApprove(t, e, domain.HideReplyIntent{ReplyID: "r_0002"})
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			op, err := e.exec.Execute(ctx, approval)
			if err != nil || op.Phase != domain.OUTCOME_UNKNOWN {
				t.Fatalf("Execute hide_reply timeout: phase=%s err=%v, want OUTCOME_UNKNOWN", op.Phase, err)
			}

			reconciled, err := e.rec.ReconcileOne(context.Background(), op.ID)
			if err != nil || reconciled.Phase != domain.PUBLISHED {
				t.Fatalf("ReconcileOne hide_reply timeout: phase=%s err=%v, want PUBLISHED", reconciled.Phase, err)
			}
			if st := replyHideStatus(t, e, "P1", "r_0002"); st != "HIDDEN" {
				t.Fatalf("r_0002 hide_status = %q, want HIDDEN", st)
			}
			if n := countCalls(e.mf.Inspect().Calls(), "manage_reply"); n != 2 {
				t.Errorf("manage_reply POST count = %d, want 2 (1 timed out + 1 retry)", n)
			}
		})
	})
}

// T-10-02-2
// FR-074 AC1, FR-074 AC2
func TestFlow_DeletePost_Approved_DeletesBucketCommitted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{seed: "post-with-thread"})
		_, approval := prepareAndApprove(t, e, domain.DeletePostIntent{PostID: "P1"})

		op, err := e.exec.Execute(context.Background(), approval)
		if err != nil || op.Phase != domain.PUBLISHED {
			t.Fatalf("Execute delete_post: phase=%s err=%v", op.Phase, err)
		}
		if n := countCalls(e.mf.Inspect().Calls(), "threads_create"); n != 0 {
			t.Errorf("delete_post created %d containers, want 0", n)
		}
		for _, p := range e.mf.Inspect().Posts(metafake.OneAccountID) {
			if p.ID == "P1" {
				t.Fatalf("P1 still present in metafake after delete")
			}
		}

		usage, err := e.ledger.Usage(context.Background(), e.acct.ID, domain.BucketDeletes)
		if err != nil {
			t.Fatalf("Usage(deletes): %v", err)
		}
		if usage.Used != 1 {
			t.Errorf("deletes usage = %d, want 1", usage.Used)
		}
		var state string
		if err := e.db.SQL().QueryRow(`SELECT state FROM quota_ledger WHERE op_id = ?`, op.ID).Scan(&state); err != nil {
			t.Fatalf("query quota_ledger: %v", err)
		}
		if state != "committed" {
			t.Errorf("quota state = %q, want committed", state)
		}
	})
}

// T-10-02-3
// FR-074 AC2
func TestFlow_DeletePost_BucketExhausted_QuotaExceeded(t *testing.T) {
	clk := testkit.FixedClock(testkit.T0)
	e := newTestEnv(t, envOpts{seed: "post-with-thread", clk: clk})
	ctx := context.Background()

	// Seed 100 committed deletes rows at T0..T0+99m.
	for i := 0; i < 100; i++ {
		clk.Set(testkit.T0.Add(time.Duration(i) * time.Minute))
		resID, err := e.ledger.Reserve(ctx, e.acct.ID, domain.BucketDeletes, fmt.Sprintf("op_del_%03d", i))
		if err != nil {
			t.Fatalf("Reserve delete %d: %v", i, err)
		}
		if err := e.ledger.Commit(ctx, resID); err != nil {
			t.Fatalf("Commit delete %d: %v", i, err)
		}
	}

	// Attempt to reserve a 101st delete at T0+2h -> quota_exceeded with resets_at = T0+24h.
	clk.Set(testkit.T0.Add(2 * time.Hour))
	_, err := e.guard.Reserve(ctx, e.acct.ID, domain.BucketDeletes, "op_del_101")
	de, ok := errs.As(err)
	if !ok || de.Code != errs.CodeQuotaExceeded {
		t.Fatalf("Guard.Reserve 101st delete err = %v, want quota_exceeded", err)
	}
	if bucket, _ := de.Details["bucket"].(string); bucket != string(domain.BucketDeletes) {
		t.Errorf("details.bucket = %q, want deletes", bucket)
	}
	wantResetsAt := testkit.T0.Add(24 * time.Hour).Format(time.RFC3339)
	if resetsAt, _ := de.Details["resets_at"].(string); resetsAt != wantResetsAt {
		t.Errorf("details.resets_at = %q, want %q", resetsAt, wantResetsAt)
	}
}

// T-10-02-4
// FR-074 AC2
func TestFlow_DeletePost_Rejected_ReservationReleased(t *testing.T) {
	clk := testkit.FixedClock(testkit.T0)
	e := newTestEnv(t, envOpts{seed: "post-with-thread", clk: clk})
	ctx := context.Background()

	op, err := e.opsSvc.Prepare(ctx, ops.PrepareInput{
		Principal: testPrincipal,
		AccountID: e.acct.ID,
		Intent:    domain.DeletePostIntent{PostID: "P1"},
		Preview:   "delete P1",
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if _, err := e.ledger.Reserve(ctx, e.acct.ID, domain.BucketDeletes, op.ID); err != nil {
		t.Fatalf("Reserve: %v", err)
	}

	rejected, err := e.opsSvc.Reject(ctx, op.ID, testPrincipal)
	if err != nil || rejected.Phase != domain.CANCELLED {
		t.Fatalf("Reject: phase=%s err=%v, want CANCELLED", rejected.Phase, err)
	}
	count, err := e.ledger.Count(ctx, e.acct.ID, domain.BucketDeletes, clk.Now())
	if err != nil {
		t.Fatalf("Count: %v", err)
	}
	if count != 0 {
		t.Errorf("deletes count after reject = %d, want 0", count)
	}
}

// T-10-02-5
// FR-074 AC2, FR-042 AC2
func TestFlow_DeletePost_DropAfterCommit_ReconciledDeletedOnce(t *testing.T) {
	t.Run("DropAfterCommit", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newTestEnv(t, envOpts{seed: "post-with-thread"})
			e.mf.Faults().Add(metafake.Fault{
				Kind:     metafake.DropAfterCommit,
				Endpoint: "delete",
				Times:    1,
			})

			_, approval := prepareAndApprove(t, e, domain.DeletePostIntent{PostID: "P1"})
			op, err := e.exec.Execute(context.Background(), approval)
			if err != nil || op.Phase != domain.OUTCOME_UNKNOWN {
				t.Fatalf("Execute delete: phase=%s err=%v, want OUTCOME_UNKNOWN", op.Phase, err)
			}

			reconciled, err := e.rec.ReconcileOne(context.Background(), op.ID)
			if err != nil || reconciled.Phase != domain.PUBLISHED {
				t.Fatalf("ReconcileOne delete: phase=%s err=%v, want PUBLISHED", reconciled.Phase, err)
			}
			for _, p := range e.mf.Inspect().Posts(metafake.OneAccountID) {
				if p.ID == "P1" {
					t.Fatalf("P1 still exists after reconciled delete")
				}
			}
			if n := countCalls(e.mf.Inspect().Calls(), "delete"); n < 1 || n > 2 {
				t.Errorf("DELETE call count = %d, want 1..2", n)
			}
			usage, _ := e.ledger.Usage(context.Background(), e.acct.ID, domain.BucketDeletes)
			if usage.Used != 1 {
				t.Errorf("deletes usage = %d, want 1 committed", usage.Used)
			}
		})
	})

	t.Run("TimeoutBeforeCommit_RetriesOnce", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newTestEnv(t, envOpts{seed: "post-with-thread"})
			e.mf.Faults().Add(metafake.Fault{
				Kind:     metafake.Timeout,
				Endpoint: "delete",
				Times:    1,
			})

			_, approval := prepareAndApprove(t, e, domain.DeletePostIntent{PostID: "P1"})
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			op, err := e.exec.Execute(ctx, approval)
			if err != nil || op.Phase != domain.OUTCOME_UNKNOWN {
				t.Fatalf("Execute delete timeout: phase=%s err=%v, want OUTCOME_UNKNOWN", op.Phase, err)
			}

			reconciled, err := e.rec.ReconcileOne(context.Background(), op.ID)
			if err != nil || reconciled.Phase != domain.PUBLISHED {
				t.Fatalf("ReconcileOne delete timeout: phase=%s err=%v, want PUBLISHED", reconciled.Phase, err)
			}
			for _, p := range e.mf.Inspect().Posts(metafake.OneAccountID) {
				if p.ID == "P1" {
					t.Fatalf("P1 still exists after reconciled delete")
				}
			}
			if n := countCalls(e.mf.Inspect().Calls(), "delete"); n != 2 {
				t.Errorf("DELETE call count = %d, want 2", n)
			}
		})
	})
}

// T-10-03-2
// FR-075 AC1
func TestFlow_ReviewPendingReply_ApproveAndIgnore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{seed: "post-with-pending-replies"})
		ctx := context.Background()

		// Approve pr_0001.
		_, approveApproval := prepareAndApprove(t, e, domain.ReviewReplyIntent{
			ReplyID: "pr_0001",
			Action:  "approve",
		})
		op1, err := e.exec.Execute(ctx, approveApproval)
		if err != nil || op1.Phase != domain.PUBLISHED || op1.Kind != string(domain.KindReviewReply) {
			t.Fatalf("Execute review approve: phase=%s kind=%s err=%v", op1.Phase, op1.Kind, err)
		}

		replies, err := e.api.Replies(ctx, metafake.OneAccountToken, "P1", threads.PageOptions{Limit: 100})
		if err != nil {
			t.Fatalf("Replies(P1): %v", err)
		}
		foundApproved := false
		for _, r := range replies.Replies {
			if r.ID == "pr_0001" {
				foundApproved = true
			}
		}
		if !foundApproved {
			t.Errorf("pr_0001 not found in Replies(P1) after approve: %+v", replies.Replies)
		}

		// Ignore pr_0002.
		_, ignoreApproval := prepareAndApprove(t, e, domain.ReviewReplyIntent{
			ReplyID: "pr_0002",
			Action:  "ignore",
		})
		op2, err := e.exec.Execute(ctx, ignoreApproval)
		if err != nil || op2.Phase != domain.PUBLISHED {
			t.Fatalf("Execute review ignore: phase=%s err=%v", op2.Phase, err)
		}

		ignored, err := e.api.PendingReplies(ctx, metafake.OneAccountToken, "P1", threads.PageOptions{Limit: 100, Status: "ignored"})
		if err != nil {
			t.Fatalf("PendingReplies(ignored): %v", err)
		}
		foundIgnored := false
		for _, pr := range ignored.Replies {
			if pr.ID == "pr_0002" {
				foundIgnored = true
			}
		}
		if !foundIgnored {
			t.Errorf("pr_0002 not found in ignored pending replies: %+v", ignored.Replies)
		}
	})
}

// T-10-03-8
// FR-075 AC1, FR-042 AC2
func TestFlow_ReviewPendingReply_DropAfterCommit_Reconciled(t *testing.T) {
	t.Run("approve", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newTestEnv(t, envOpts{seed: "post-with-pending-replies"})
			e.mf.Faults().Add(metafake.Fault{
				Kind:     metafake.DropAfterCommit,
				Endpoint: "manage_pending_reply",
				Times:    1,
			})

			_, approval := prepareAndApprove(t, e, domain.ReviewReplyIntent{
				ReplyID: "pr_0001",
				Action:  "approve",
			})
			op, err := e.exec.Execute(context.Background(), approval)
			if err != nil || op.Phase != domain.OUTCOME_UNKNOWN {
				t.Fatalf("Execute review approve: phase=%s err=%v, want OUTCOME_UNKNOWN", op.Phase, err)
			}

			reconciled, err := e.rec.ReconcileOne(context.Background(), op.ID)
			if err != nil || reconciled.Phase != domain.PUBLISHED {
				t.Fatalf("ReconcileOne review approve: phase=%s err=%v, want PUBLISHED", reconciled.Phase, err)
			}
			if n := countCalls(e.mf.Inspect().Calls(), "manage_pending_reply"); n != 1 {
				t.Errorf("manage_pending_reply POST count = %d, want 1 (state verified via read)", n)
			}
		})
	})

	t.Run("ignore", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newTestEnv(t, envOpts{seed: "post-with-pending-replies"})
			e.mf.Faults().Add(metafake.Fault{
				Kind:     metafake.DropAfterCommit,
				Endpoint: "manage_pending_reply",
				Times:    1,
			})

			_, approval := prepareAndApprove(t, e, domain.ReviewReplyIntent{
				ReplyID: "pr_0002",
				Action:  "ignore",
			})
			op, err := e.exec.Execute(context.Background(), approval)
			if err != nil || op.Phase != domain.OUTCOME_UNKNOWN {
				t.Fatalf("Execute review ignore: phase=%s err=%v, want OUTCOME_UNKNOWN", op.Phase, err)
			}

			reconciled, err := e.rec.ReconcileOne(context.Background(), op.ID)
			if err != nil || reconciled.Phase != domain.PUBLISHED {
				t.Fatalf("ReconcileOne review ignore: phase=%s err=%v, want PUBLISHED", reconciled.Phase, err)
			}
			if n := countCalls(e.mf.Inspect().Calls(), "manage_pending_reply"); n != 1 {
				t.Errorf("manage_pending_reply POST count = %d, want 1 (state verified via read)", n)
			}
		})
	})
}

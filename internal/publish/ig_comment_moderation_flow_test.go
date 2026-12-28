package publish_test

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/publish"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

// T-17-03-2
// FR-114 AC1
func TestFlow_IGCommentDelete_DropAfterCommit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newIGCommentsTestEnv(t)
		e.mf.Faults().Add(metafake.Fault{
			Kind:     metafake.DropAfterCommit,
			Endpoint: metafake.EndpointIGCommentDelete,
			Times:    1,
		})

		_, approval := prepareAndApproveIGIntent(t, e, domain.IGCommentDelete{
			AccountID: domain.AccountID(e.acct.ID),
			CommentID: "igc_002",
		})

		op, err := e.exec.Execute(context.Background(), approval)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if op.Phase != domain.OUTCOME_UNKNOWN {
			t.Fatalf("phase after DropAfterCommit = %s, want OUTCOME_UNKNOWN", op.Phase)
		}

		reconciled, err := e.rec.ReconcileOne(context.Background(), op.ID)
		if err != nil {
			t.Fatalf("ReconcileOne: %v", err)
		}
		if reconciled.Phase != domain.PUBLISHED {
			t.Fatalf("reconciled phase = %s, want PUBLISHED", reconciled.Phase)
		}

		// Assert comment is gone and exactly one DELETE was sent (never a second DELETE).
		for _, cm := range e.mf.Inspect().IGComments(metafake.IGBusinessMediaID) {
			if cm.ID == "igc_002" {
				t.Errorf("comment igc_002 still present after delete")
			}
		}
		delCalls := 0
		for _, c := range e.mf.Inspect().Calls() {
			if c.Endpoint == metafake.EndpointIGCommentDelete {
				delCalls++
			}
		}
		if delCalls != 1 {
			t.Errorf("ig_comment_delete calls = %d, want 1", delCalls)
		}
	})
}

// T-17-03-3
// FR-114 AC1
func TestFlow_IGCommentDelete_AlreadyAbsentIsSuccess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newIGCommentsTestEnv(t)

		_, approval := prepareAndApproveIGIntent(t, e, domain.IGCommentDelete{
			AccountID: domain.AccountID(e.acct.ID),
			CommentID: "igc_002",
		})

		// Remove igc_002 out-of-band after prepare/approve, before Execute.
		e.mf.DeleteIGComment("igc_002")

		op, err := e.exec.Execute(context.Background(), approval)
		if err != nil {
			t.Fatalf("Execute on already-absent comment returned error: %v", err)
		}
		if op.Phase != domain.PUBLISHED {
			t.Fatalf("phase = %s, want PUBLISHED", op.Phase)
		}
		res := publish.ParseIGCommentDeleteResult(op)
		if !res.AlreadyAbsent {
			t.Errorf("already_absent = false, want true")
		}
	})
}

// T-17-03-4
// FR-114 AC1
func TestFlow_IGCommentHide_TimeoutReconcilesFromState(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newIGCommentsTestEnv(t)
		e.mf.Faults().Add(metafake.Fault{
			Kind:     metafake.Timeout,
			Endpoint: metafake.EndpointIGCommentHide,
			Times:    1,
			Commit:   true,
		})

		_, approval := prepareAndApproveIGIntent(t, e, domain.IGCommentHide{
			AccountID: domain.AccountID(e.acct.ID),
			CommentID: "igc_002",
			Hide:      true,
		})

		op, err := e.exec.Execute(context.Background(), approval)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if op.Phase != domain.OUTCOME_UNKNOWN {
			t.Fatalf("phase after Timeout = %s, want OUTCOME_UNKNOWN", op.Phase)
		}

		reconciled, err := e.rec.ReconcileOne(context.Background(), op.ID)
		if err != nil {
			t.Fatalf("ReconcileOne: %v", err)
		}
		if reconciled.Phase != domain.PUBLISHED {
			t.Fatalf("reconciled phase = %s, want PUBLISHED", reconciled.Phase)
		}

		// Assert comment is hidden and no second HideComment call was needed.
		found := false
		for _, cm := range e.mf.Inspect().IGComments(metafake.IGBusinessMediaID) {
			if cm.ID == "igc_002" {
				found = true
				if !cm.Hidden {
					t.Errorf("igc_002.Hidden = false, want true")
				}
			}
		}
		if !found {
			t.Fatalf("igc_002 not found in metafake comments")
		}
		hideCalls := 0
		for _, c := range e.mf.Inspect().Calls() {
			if c.Endpoint == metafake.EndpointIGCommentHide {
				hideCalls++
			}
		}
		if hideCalls != 1 {
			t.Errorf("ig_comment_hide calls = %d, want 1", hideCalls)
		}
	})
}

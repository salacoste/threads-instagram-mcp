package publish_test

import (
	"bytes"
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/publish"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

func newIGCommentsTestEnv(t testing.TB) *igTestEnv {
	t.Helper()
	e := newIGTestEnv(t, igEnvOpts{
		seed:     "ig-business-with-comments",
		skipSeed: true,
	})
	ctx := context.Background()
	now := e.clk.Now().UTC()
	acct, err := e.accounts.UpsertAccount(ctx, accounts.UpsertAccountParams{
		PrincipalID:    testPrincipal,
		Platform:       accounts.PlatformInstagram,
		MetaUserID:     metafake.IGBusinessAccountID,
		Handle:         metafake.IGUnifiedUsername,
		AuthProfile:    string(domain.AuthUnified),
		Status:         accounts.StatusActive,
		GrantExpiresAt: now.Add(365 * 24 * time.Hour),
	})
	if err != nil {
		t.Fatalf("UpsertAccount(igb_1): %v", err)
	}
	if err := e.tokens.Put(ctx, accounts.Token{
		AccountID:   acct.ID,
		Kind:        accounts.TokenKindLongLived,
		Value:       metafake.IGUnifiedToken,
		ExpiresAt:   now.Add(365 * 24 * time.Hour),
		RefreshedAt: now,
		Scopes: []string{
			"instagram_basic",
			"instagram_content_publish",
			"instagram_manage_comments",
			"instagram_manage_insights",
		},
		Source: accounts.TokenSourceImported,
	}); err != nil {
		t.Fatalf("TokenStore.Put(igb_1): %v", err)
	}
	e.acct = acct
	return e
}

func prepareAndApproveIGIntent(t testing.TB, e *igTestEnv, intent domain.Intent) (domain.Operation, confirm.Approval) {
	t.Helper()
	ctx := context.Background()
	op, err := e.opsSvc.Prepare(ctx, ops.PrepareInput{
		Principal: testPrincipal,
		AccountID: e.acct.ID,
		Intent:    intent,
		Preview:   "preview " + string(intent.Kind()),
	})
	if err != nil {
		t.Fatalf("ops.Prepare(%s): %v", intent.Kind(), err)
	}
	var approval confirm.Approval
	if ops.KindClass(intent.Kind()) == confirm.ClassDestructive {
		g := confirm.NewGate(bytes.Repeat([]byte{0x42}, 32))
		meta := confirm.OpMeta{
			ID:        op.ID,
			Digest:    op.PayloadDigest,
			Principal: op.PrincipalID,
			Preview:   op.PreviewText,
			ExpiresAt: op.ExpiresAt,
		}
		in := confirm.GateInput{
			Class:     confirm.ClassDestructive,
			Caps:      confirm.Caps{MRTRForm: true},
			Era:       confirm.EraModern,
			Transport: confirm.TransportStdio,
			Mode:      confirm.ModeLocal,
			Source:    confirm.SourceInteractive,
			Op:        meta,
			Now:       e.clk.Now().UTC(),
		}
		d1, ok := g.Decide(in).(confirm.NeedInput)
		if !ok {
			t.Fatalf("Gate round 1 did not return NeedInput")
		}
		in.RequestState = d1.RequestState
		in.Responses = &confirm.Responses{Decision: "approve"}
		d2, ok := g.Decide(in).(confirm.Proceed)
		if !ok {
			t.Fatalf("Gate round 2 did not return Proceed")
		}
		approval = d2.Approval
	} else {
		approval = testkit.ApproveViaToolCode(t, e.codes, op)
	}
	approved, err := e.opsSvc.Approve(ctx, approval)
	if err != nil {
		t.Fatalf("ops.Approve(%s): %v", intent.Kind(), err)
	}
	return approved, approval
}

// T-17-02-3
// FR-114 AC1
// NFR-SAFE-2
func TestFlow_IGCommentReply_DropAfterCommit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newIGCommentsTestEnv(t)
		e.mf.Faults().Add(metafake.Fault{
			Kind:     metafake.DropAfterCommit,
			Endpoint: metafake.EndpointIGCommentRepliesCreate,
			Times:    1,
		})

		const replyText = "Thanks for commenting!"
		_, approval := prepareAndApproveIGIntent(t, e, domain.IGCommentReply{
			AccountID: domain.AccountID(e.acct.ID),
			CommentID: "igc_001",
			Text:      replyText,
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
		if reconciled.MediaID == "" {
			t.Errorf("reconciled MediaID (comment_id) is empty")
		}

		// Assert exactly one reply with replyText exists under igc_001 and only one create call was sent.
		var replies []metafake.IGComment
		for _, cm := range e.mf.Inspect().IGComments(metafake.IGBusinessMediaID) {
			if cm.ParentID == "igc_001" && cm.Text == replyText {
				replies = append(replies, cm)
			}
		}
		if len(replies) != 1 {
			t.Fatalf("matching replies under igc_001 = %d, want 1", len(replies))
		}
		if replies[0].ID != reconciled.MediaID {
			t.Errorf("reconciled comment_id = %q, want %q", reconciled.MediaID, replies[0].ID)
		}

		createCalls := 0
		for _, c := range e.mf.Inspect().Calls() {
			if c.Endpoint == metafake.EndpointIGCommentRepliesCreate {
				createCalls++
			}
		}
		if createCalls != 1 {
			t.Errorf("ig_comment_replies_create calls = %d, want 1", createCalls)
		}
	})
}

// T-17-02-4
// FR-114 AC1
// NFR-SAFE-2
func TestFlow_IGCommentReply_TimeoutNotStored(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newIGCommentsTestEnv(t)
		e.mf.Faults().Add(metafake.Fault{
			Kind:     metafake.Timeout,
			Endpoint: metafake.EndpointIGCommentRepliesCreate,
			Times:    1,
			Commit:   false,
		})

		const replyText = "Never committed reply"
		_, approval := prepareAndApproveIGIntent(t, e, domain.IGCommentReply{
			AccountID: domain.AccountID(e.acct.ID),
			CommentID: "igc_001",
			Text:      replyText,
		})

		op, err := e.exec.Execute(context.Background(), approval)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if op.Phase != domain.OUTCOME_UNKNOWN {
			t.Fatalf("phase after Timeout = %s, want OUTCOME_UNKNOWN", op.Phase)
		}

		// Exhaust the reconcile window (DefaultReconcileMaxAttempts = 6).
		var cur domain.Operation
		for i := 0; i < publish.DefaultReconcileMaxAttempts; i++ {
			cur, err = e.rec.ReconcileOne(context.Background(), op.ID)
			if err != nil {
				t.Fatalf("ReconcileOne attempt %d: %v", i+1, err)
			}
			if cur.Phase == domain.FAILED {
				break
			}
		}
		if cur.Phase != domain.FAILED {
			t.Fatalf("phase after reconcile window = %s, want FAILED", cur.Phase)
		}

		// Assert zero replies were stored and only one create call was sent (no blind retry).
		for _, cm := range e.mf.Inspect().IGComments(metafake.IGBusinessMediaID) {
			if cm.ParentID == "igc_001" {
				t.Errorf("unexpected reply stored under igc_001: %+v", cm)
			}
		}
		createCalls := 0
		for _, c := range e.mf.Inspect().Calls() {
			if c.Endpoint == metafake.EndpointIGCommentRepliesCreate {
				createCalls++
			}
		}
		if createCalls != 1 {
			t.Errorf("ig_comment_replies_create calls = %d, want 1 (no blind retry)", createCalls)
		}
	})
}

// T-17-02-5
// FR-114 AC1
// NFR-SAFE-2
func TestReconcileMatcher_IGReplyByTextUserAndTime(t *testing.T) {
	publishingAt := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	const (
		accountHandle = "metafake_ig_biz"
		wantText      = "Thanks for asking!"
	)

	cases := []struct {
		name      string
		replies   []instagram.Comment
		wantMatch bool
		wantID    string
	}{
		{
			name: "exact-match",
			replies: []instagram.Comment{
				{ID: "r_1", Username: accountHandle, Text: wantText, Timestamp: publishingAt.Add(-30 * time.Second)},
			},
			wantMatch: true,
			wantID:    "r_1",
		},
		{
			name: "same-text-other-user",
			replies: []instagram.Comment{
				{ID: "r_2", Username: "foreign_user", Text: wantText, Timestamp: publishingAt.Add(5 * time.Second)},
			},
			wantMatch: false,
		},
		{
			name: "same-text-before-window",
			replies: []instagram.Comment{
				{ID: "r_3", Username: accountHandle, Text: wantText, Timestamp: publishingAt.Add(-61 * time.Second)},
			},
			wantMatch: false,
		},
		{
			name: "trailing-space-differs",
			replies: []instagram.Comment{
				{ID: "r_4", Username: accountHandle, Text: wantText + " ", Timestamp: publishingAt.Add(5 * time.Second)},
			},
			wantMatch: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := publish.MatchIGReply(tc.replies, accountHandle, wantText, publishingAt)
			if ok != tc.wantMatch {
				t.Fatalf("MatchIGReply = (%+v, %v), want match=%v", got, ok, tc.wantMatch)
			}
			if tc.wantMatch && got.ID != tc.wantID {
				t.Errorf("matched ID = %q, want %q", got.ID, tc.wantID)
			}
		})
	}
}

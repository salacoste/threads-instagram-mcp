package domain

import "testing"

func TestIGBatchCommentActionsIntent_DigestAndPredicates(t *testing.T) {
	base := IGBatchCommentActionsIntent{
		Account: "ig_acct_1",
		Actions: []IGBatchCommentAction{
			{Op: IGBatchOpReply, CommentID: "c1", Text: "thanks!"},
			{Op: IGBatchOpHide, CommentID: "c2"},
		},
		DryRun: false,
	}

	if base.Kind() != KindIGBatchCommentActions {
		t.Fatalf("Kind() = %q, want %q", base.Kind(), KindIGBatchCommentActions)
	}
	if base.HasDestructive() {
		t.Fatalf("HasDestructive() = true, want false")
	}
	if base.HasPrivateReply() {
		t.Fatalf("HasPrivateReply() = true, want false")
	}

	d1, err := base.PayloadDigest()
	if err != nil || d1 == "" {
		t.Fatalf("PayloadDigest() = (%q, %v), want non-empty digest", d1, err)
	}

	// DryRun must not affect canonical digest.
	dry := base
	dry.DryRun = true
	dDry, err := dry.PayloadDigest()
	if err != nil {
		t.Fatalf("PayloadDigest(dry) err = %v", err)
	}
	if d1 != dDry {
		t.Fatalf("DryRun changed digest: %s vs %s", d1, dDry)
	}

	// Action order sensitivity.
	reordered := IGBatchCommentActionsIntent{
		Account: "ig_acct_1",
		Actions: []IGBatchCommentAction{
			{Op: IGBatchOpHide, CommentID: "c2"},
			{Op: IGBatchOpReply, CommentID: "c1", Text: "thanks!"},
		},
	}
	dReordered, err := reordered.PayloadDigest()
	if err != nil {
		t.Fatalf("PayloadDigest(reordered) err = %v", err)
	}
	if d1 == dReordered {
		t.Fatalf("reordered actions produced identical digest %s", d1)
	}

	// HasDestructive & HasPrivateReply detection.
	withDelete := IGBatchCommentActionsIntent{
		Account: "ig_acct_1",
		Actions: []IGBatchCommentAction{
			{Op: IGBatchOpReply, CommentID: "c1", Text: "hi"},
			{Op: IGBatchOpDelete, CommentID: "c2"},
		},
	}
	if !withDelete.HasDestructive() {
		t.Fatalf("HasDestructive() = false, want true")
	}
	if withDelete.HasPrivateReply() {
		t.Fatalf("HasPrivateReply() = true, want false")
	}

	withDM := IGBatchCommentActionsIntent{
		Account: "ig_acct_1",
		Actions: []IGBatchCommentAction{
			{Op: IGBatchOpPrivateReply, CommentID: "c3", Text: "DM sent"},
		},
	}
	if withDM.HasDestructive() {
		t.Fatalf("HasDestructive() = true, want false")
	}
	if !withDM.HasPrivateReply() {
		t.Fatalf("HasPrivateReply() = false, want true")
	}
}

func TestThreadsBatchReplyActionsIntent_Digest(t *testing.T) {
	base := ThreadsBatchReplyActionsIntent{
		Account: "th_acct_1",
		Actions: []ThreadsBatchReplyAction{
			{Op: ThreadsBatchOpHide, ReplyID: "r1"},
			{Op: ThreadsBatchOpApprovePending, ReplyID: "r2"},
			{Op: ThreadsBatchOpReply, PostID: "p1", Text: "hello"},
		},
	}

	if base.Kind() != KindThreadsBatchReplyActions {
		t.Fatalf("Kind() = %q, want %q", base.Kind(), KindThreadsBatchReplyActions)
	}

	d1, err := base.PayloadDigest()
	if err != nil || d1 == "" {
		t.Fatalf("PayloadDigest() = (%q, %v), want non-empty digest", d1, err)
	}

	dry := base
	dry.DryRun = true
	dDry, err := dry.PayloadDigest()
	if err != nil {
		t.Fatalf("PayloadDigest(dry) err = %v", err)
	}
	if d1 != dDry {
		t.Fatalf("DryRun changed digest: %s vs %s", d1, dDry)
	}

	// Mutating text changes digest.
	changed := ThreadsBatchReplyActionsIntent{
		Account: "th_acct_1",
		Actions: []ThreadsBatchReplyAction{
			{Op: ThreadsBatchOpHide, ReplyID: "r1"},
			{Op: ThreadsBatchOpApprovePending, ReplyID: "r2"},
			{Op: ThreadsBatchOpReply, PostID: "p1", Text: "hello!"},
		},
	}
	dChanged, err := changed.PayloadDigest()
	if err != nil {
		t.Fatalf("PayloadDigest(changed) err = %v", err)
	}
	if d1 == dChanged {
		t.Fatalf("mutated text produced identical digest %s", d1)
	}
}

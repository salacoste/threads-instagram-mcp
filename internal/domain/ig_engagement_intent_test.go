package domain_test

import (
	"encoding/hex"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
)

func TestIGEngagementIntents_DigestAndKind(t *testing.T) {
	t.Run("IGPrivateReply", func(t *testing.T) {
		a := domain.IGPrivateReply{
			AccountID: "acct_1",
			CommentID: "igc_001",
			Text:      "Check your DMs!",
		}
		aCopy := a
		if a.Kind() != domain.KindIGPrivateReply {
			t.Fatalf("Kind() = %q, want %q", a.Kind(), domain.KindIGPrivateReply)
		}
		if d := a.Digest(); d == ([32]byte{}) {
			t.Fatalf("Digest() returned zero hash")
		} else if d != aCopy.Digest() {
			t.Fatalf("identical IGPrivateReply produced different digests")
		}
		hexSum, err := domain.PayloadDigest(a)
		if err != nil {
			t.Fatalf("PayloadDigest: %v", err)
		}
		d := a.Digest()
		if hexSum != hex.EncodeToString(d[:]) {
			t.Errorf("PayloadDigest = %s, want %s", hexSum, hex.EncodeToString(d[:]))
		}
		// Must differ from IGCommentReply with identical fields.
		commentReply := domain.IGCommentReply{
			AccountID: a.AccountID,
			CommentID: a.CommentID,
			Text:      a.Text,
		}
		if a.Digest() == commentReply.Digest() {
			t.Errorf("IGPrivateReply digest collided with IGCommentReply digest")
		}
		if a.Digest() == (domain.IGPrivateReply{AccountID: "acct_1", CommentID: "igc_002", Text: a.Text}).Digest() {
			t.Errorf("changing CommentID did not change digest")
		}
		if a.Digest() == (domain.IGPrivateReply{AccountID: "acct_1", CommentID: "igc_001", Text: "Other"}).Digest() {
			t.Errorf("changing Text did not change digest")
		}
	})

	t.Run("IGToggleComments", func(t *testing.T) {
		en := domain.IGToggleComments{AccountID: "acct_1", MediaID: "igm_1", CommentEnabled: true}
		dis := domain.IGToggleComments{AccountID: "acct_1", MediaID: "igm_1", CommentEnabled: false}
		if en.Kind() != domain.KindIGToggleComments {
			t.Fatalf("Kind() = %q, want %q", en.Kind(), domain.KindIGToggleComments)
		}
		if en.Digest() == ([32]byte{}) || dis.Digest() == ([32]byte{}) {
			t.Fatalf("Digest() returned zero hash")
		}
		if en.Digest() == dis.Digest() {
			t.Errorf("CommentEnabled true vs false produced identical digests")
		}
		if en.Digest() == (domain.IGToggleComments{AccountID: "acct_1", MediaID: "igm_2", CommentEnabled: true}).Digest() {
			t.Errorf("changing MediaID did not change digest")
		}
	})

	t.Run("IGDeleteMedia", func(t *testing.T) {
		a := domain.IGDeleteMedia{AccountID: "acct_1", MediaID: "igm_1"}
		b := domain.IGDeleteMedia{AccountID: "acct_1", MediaID: "igm_2"}
		if a.Kind() != domain.KindIGDeleteMedia {
			t.Fatalf("Kind() = %q, want %q", a.Kind(), domain.KindIGDeleteMedia)
		}
		if a.Digest() == ([32]byte{}) {
			t.Fatalf("Digest() returned zero hash")
		}
		if a.Digest() == b.Digest() {
			t.Errorf("changing MediaID did not change digest")
		}
	})

	t.Run("IGCollabRespond", func(t *testing.T) {
		acc := domain.IGCollabRespond{AccountID: "acct_1", MediaID: "igm_1", Accept: true}
		dec := domain.IGCollabRespond{AccountID: "acct_1", MediaID: "igm_1", Accept: false}
		if acc.Kind() != domain.KindIGCollabRespond {
			t.Fatalf("Kind() = %q, want %q", acc.Kind(), domain.KindIGCollabRespond)
		}
		if acc.Digest() == ([32]byte{}) || dec.Digest() == ([32]byte{}) {
			t.Fatalf("Digest() returned zero hash")
		}
		if acc.Digest() == dec.Digest() {
			t.Errorf("Accept true vs false produced identical digests")
		}
	})
}

func TestIGEngagementKinds_Transitions(t *testing.T) {
	kinds := []domain.Kind{
		domain.KindIGPrivateReply,
		domain.KindIGToggleComments,
		domain.KindIGDeleteMedia,
		domain.KindIGCollabRespond,
	}
	for _, k := range kinds {
		if k.NeedsContainer() {
			t.Errorf("%s.NeedsContainer() = true, want false", k)
		}
		if !domain.CanTransitionFor(k, domain.APPROVED, domain.PUBLISHING) {
			t.Errorf("CanTransitionFor(%s, APPROVED, PUBLISHING) = false, want true", k)
		}
		if domain.CanTransitionFor(k, domain.APPROVED, domain.CONTAINER_CREATED) {
			t.Errorf("CanTransitionFor(%s, APPROVED, CONTAINER_CREATED) = true, want false", k)
		}
	}
}

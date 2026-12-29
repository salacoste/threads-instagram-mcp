package domain_test

import (
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
)

func TestIGDMSetProfileIntent_CanonicalDigest(t *testing.T) {
	base := domain.IGDMSetProfileIntent{
		AccountID: "acct_1",
		Account:   "creator",
		IceBreakers: []domain.IGDMIceBreaker{
			{Question: "Do you ship worldwide?", Payload: "SHIP_INFO"},
		},
		PersistentMenu: []domain.IGDMPersistentMenuItem{
			{Type: "postback", Title: "Support", Payload: "SUPPORT"},
			{Type: "web_url", Title: "Shop", URL: "https://example.com/shop"},
		},
		Clear: []string{"ice_breakers"},
	}

	if base.Kind() != domain.KindIGDMSetProfile {
		t.Fatalf("Kind() = %q, want %q", base.Kind(), domain.KindIGDMSetProfile)
	}

	d1, err := base.PayloadDigest()
	if err != nil {
		t.Fatalf("PayloadDigest: %v", err)
	}
	dTop, err := domain.PayloadDigest(base)
	if err != nil {
		t.Fatalf("domain.PayloadDigest: %v", err)
	}
	if d1 != dTop || d1 == "" {
		t.Fatalf("digest mismatch: method=%q top=%q", d1, dTop)
	}

	// DryRun is excluded from canonical digest.
	withDryRun := base
	withDryRun.DryRun = true
	dDry, err := withDryRun.PayloadDigest()
	if err != nil {
		t.Fatalf("PayloadDigest(DryRun): %v", err)
	}
	if dDry != d1 {
		t.Errorf("DryRun changed digest: got %q, want %q", dDry, d1)
	}

	// Changing ice breaker payload must change digest.
	mutated := base
	mutated.IceBreakers = []domain.IGDMIceBreaker{
		{Question: "Do you ship worldwide?", Payload: "SHIP_INFO_V2"},
	}
	dMut, err := mutated.PayloadDigest()
	if err != nil {
		t.Fatalf("PayloadDigest(mutated): %v", err)
	}
	if dMut == d1 {
		t.Errorf("mutating ice_breakers did not change digest")
	}

	// Changing menu order must change digest.
	reordered := base
	reordered.PersistentMenu = []domain.IGDMPersistentMenuItem{
		base.PersistentMenu[1],
		base.PersistentMenu[0],
	}
	dReord, err := reordered.PayloadDigest()
	if err != nil {
		t.Fatalf("PayloadDigest(reordered): %v", err)
	}
	if dReord == d1 {
		t.Errorf("reordering persistent_menu did not change digest")
	}
}

func TestIGDMRichSendIntent_CanonicalDigest(t *testing.T) {
	plain := domain.IGDMSend{
		AccountID:      "acct_1",
		ThreadID:       "igconv_1",
		RecipientIGSID: "igsid_1",
		Text:           "Hello!",
	}
	richPlain := domain.IGDMRichSendIntent{
		AccountID:      "acct_1",
		ThreadID:       "igconv_1",
		RecipientIGSID: "igsid_1",
		Text:           "Hello!",
	}

	if richPlain.HasRichFields() {
		t.Errorf("HasRichFields() = true for plain intent, want false")
	}
	if richPlain.Kind() != domain.KindIGDMSend {
		t.Fatalf("Kind() = %q, want %q", richPlain.Kind(), domain.KindIGDMSend)
	}

	dPlain, err := domain.PayloadDigest(plain)
	if err != nil {
		t.Fatalf("PayloadDigest(plain): %v", err)
	}
	dRichPlain, err := richPlain.PayloadDigest()
	if err != nil {
		t.Fatalf("PayloadDigest(richPlain): %v", err)
	}
	if dPlain != dRichPlain {
		t.Errorf("plain vs richPlain digest mismatch: %q != %q", dPlain, dRichPlain)
	}

	withQR := richPlain
	withQR.QuickReplies = []domain.IGDMQuickReply{{Title: "Yes", Payload: "YES"}}
	if !withQR.HasRichFields() {
		t.Errorf("HasRichFields() = false with QuickReplies")
	}
	dQR, _ := withQR.PayloadDigest()
	if dQR == dPlain {
		t.Errorf("QuickReplies did not change digest")
	}

	withReply := richPlain
	withReply.ReplyToMID = "mid_123"
	dReply, _ := withReply.PayloadDigest()
	if dReply == dPlain {
		t.Errorf("ReplyToMID did not change digest")
	}

	withReaction := richPlain
	withReaction.Reaction = &domain.IGDMReaction{Action: "react", MID: "mid_123", Emoji: "❤️"}
	dReact, _ := withReaction.PayloadDigest()
	if dReact == dPlain {
		t.Errorf("Reaction did not change digest")
	}

	withMedia := richPlain
	withMedia.MediaAttachment = &domain.IGDMMediaAttachment{Type: "image", URL: "https://cdn.example.com/pic.jpg"}
	dMedia, _ := withMedia.PayloadDigest()
	if dMedia == dPlain {
		t.Errorf("MediaAttachment did not change digest")
	}

	// Ensure DryRun is ignored in digest.
	withMediaDry := withMedia
	withMediaDry.DryRun = true
	dMediaDry, _ := withMediaDry.PayloadDigest()
	if dMediaDry != dMedia {
		t.Errorf("DryRun changed rich send digest: %q != %q", dMediaDry, dMedia)
	}
}

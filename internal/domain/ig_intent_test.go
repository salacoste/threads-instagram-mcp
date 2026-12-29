package domain_test

import (
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
)

// T-16-06-4
// FR-112 AC1
func TestIGPostIntent_DigestOrderSensitive(t *testing.T) {
	itemA := domain.MediaRef{
		StagedID: "sm_001",
		Kind:     domain.MediaKindImage,
		SHA256:   "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	}
	itemB := domain.MediaRef{
		StagedID: "sm_002",
		Kind:     domain.MediaKindImage,
		SHA256:   "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
	}

	inAB := domain.IGPostIntent{
		IGKind:  domain.IGKindCarousel,
		Caption: "ordered carousel",
		Items:   []domain.MediaRef{itemA, itemB},
	}
	inABCopy := domain.IGPostIntent{
		IGKind:  domain.IGKindCarousel,
		Caption: "ordered carousel",
		Items:   []domain.MediaRef{itemA, itemB},
	}
	inBA := domain.IGPostIntent{
		IGKind:  domain.IGKindCarousel,
		Caption: "ordered carousel",
		Items:   []domain.MediaRef{itemB, itemA},
	}

	dAB := inAB.Digest()
	if dAB == ([32]byte{}) {
		t.Fatalf("Digest() returned zero hash")
	}
	if dAB != inABCopy.Digest() {
		t.Errorf("identical IGPostIntent produced different digests: %x vs %x", dAB, inABCopy.Digest())
	}

	hexAB, err := domain.PayloadDigest(inAB)
	if err != nil {
		t.Fatalf("PayloadDigest(inAB): %v", err)
	}
	if hexAB != hex.EncodeToString(dAB[:]) {
		t.Errorf("PayloadDigest = %s, want hex(Digest()) = %s", hexAB, hex.EncodeToString(dAB[:]))
	}

	dBA := inBA.Digest()
	if dBA == dAB {
		t.Errorf("swapping two carousel children did not change digest (%x)", dAB)
	}

	// Mutating kind, caption, alt_text, share_to_feed, cover, or item hash changes digest.
	shareTrue := true
	shareFalse := false
	variants := []struct {
		name   string
		intent domain.IGPostIntent
	}{
		{
			name: "different_ig_kind",
			intent: domain.IGPostIntent{
				IGKind:  domain.IGKindImage,
				Caption: inAB.Caption,
				Items:   inAB.Items,
			},
		},
		{
			name: "different_caption",
			intent: domain.IGPostIntent{
				IGKind:  inAB.IGKind,
				Caption: "ordered carousel!",
				Items:   inAB.Items,
			},
		},
		{
			name: "different_alt_text",
			intent: domain.IGPostIntent{
				IGKind:  inAB.IGKind,
				Caption: inAB.Caption,
				AltText: "alt text",
				Items:   inAB.Items,
			},
		},
		{
			name: "share_to_feed_true",
			intent: domain.IGPostIntent{
				IGKind:      inAB.IGKind,
				Caption:     inAB.Caption,
				Items:       inAB.Items,
				ShareToFeed: &shareTrue,
			},
		},
		{
			name: "share_to_feed_false",
			intent: domain.IGPostIntent{
				IGKind:      inAB.IGKind,
				Caption:     inAB.Caption,
				Items:       inAB.Items,
				ShareToFeed: &shareFalse,
			},
		},
		{
			name: "with_cover",
			intent: domain.IGPostIntent{
				IGKind:  inAB.IGKind,
				Caption: inAB.Caption,
				Items:   inAB.Items,
				Cover:   &itemA,
			},
		},
		{
			name: "different_item_sha256",
			intent: domain.IGPostIntent{
				IGKind:  inAB.IGKind,
				Caption: inAB.Caption,
				Items: []domain.MediaRef{
					{StagedID: itemA.StagedID, Kind: itemA.Kind, SHA256: "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"},
					itemB,
				},
			},
		},
	}

	seen := map[[32]byte]string{dAB: "base", dBA: "swapped"}
	for _, tc := range variants {
		d := tc.intent.Digest()
		if prev, dup := seen[d]; dup {
			t.Errorf("variant %s collided with %s (%x)", tc.name, prev, d)
		}
		seen[d] = tc.name
	}

	// Verify Kind and container FSM behavior.
	if inAB.Kind() != domain.KindIGPublish {
		t.Errorf("Kind() = %q, want %q", inAB.Kind(), domain.KindIGPublish)
	}
	if !domain.KindIGPublish.NeedsContainer() {
		t.Errorf("KindIGPublish.NeedsContainer() = false, want true")
	}
	if !domain.CanTransitionFor(domain.KindIGPublish, domain.APPROVED, domain.CONTAINER_CREATED) {
		t.Errorf("CanTransitionFor(ig_publish, APPROVED, CONTAINER_CREATED) = false, want true")
	}
	if domain.CanTransitionFor(domain.KindIGPublish, domain.APPROVED, domain.PUBLISHING) {
		t.Errorf("CanTransitionFor(ig_publish, APPROVED, PUBLISHING) = true, want false")
	}
}

func TestIGPostIntent_CreatorParityDigest(t *testing.T) {
	base := domain.IGPostIntent{
		IGKind:  domain.IGKindImage,
		Caption: "v1.0.3 baseline",
		AltText: "alt",
		Items: []domain.MediaRef{
			{StagedID: "sm_001", Kind: domain.MediaKindImage, SHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
		},
	}

	// Verify v1.0.3 JSON omits all new optional fields so existing digests are byte-identical.
	raw, err := json.Marshal(base)
	if err != nil {
		t.Fatalf("json.Marshal(base): %v", err)
	}
	for _, omitted := range []string{
		"trial_params",
		"collaborators",
		"user_tags",
		"item_alt_texts",
		"item_user_tags",
		"location_id",
		"thumb_offset",
		"is_ai_generated",
		"is_paid_partnership",
		"branded_content_sponsor_ids",
		"audio_configuration",
		"first_comment",
		"schedule_at",
		"dry_run",
	} {
		if strings.Contains(string(raw), omitted) {
			t.Errorf("baseline JSON unexpectedly contains %q: %s", omitted, string(raw))
		}
	}

	// DryRun must not alter the canonical payload digest.
	baseDry := base
	baseDry.DryRun = true
	if base.Digest() != baseDry.Digest() {
		t.Errorf("DryRun=true altered payload digest: %x vs %x", base.Digest(), baseDry.Digest())
	}

	offset := 1000
	audioVol := 80
	videoVol := 20
	schedAt := time.Date(2026, 7, 1, 15, 0, 0, 0, time.UTC)
	variants := []struct {
		name   string
		mutate func(*domain.IGPostIntent)
	}{
		{"trial_params", func(i *domain.IGPostIntent) { i.TrialParams = &domain.IGTrialParams{GraduationStrategy: "MANUAL"} }},
		{"collaborators", func(i *domain.IGPostIntent) { i.Collaborators = []string{"alice"} }},
		{"user_tags", func(i *domain.IGPostIntent) { i.UserTags = []domain.IGUserTag{{Username: "alice", X: 0.5, Y: 0.5}} }},
		{"item_alt_texts", func(i *domain.IGPostIntent) { i.ItemAltTexts = map[int]string{0: "slide alt"} }},
		{"item_user_tags", func(i *domain.IGPostIntent) {
			i.ItemUserTags = map[int][]domain.IGUserTag{0: {{Username: "bob", X: 0.2, Y: 0.8}}}
		}},
		{"location_id", func(i *domain.IGPostIntent) { i.LocationID = "12345" }},
		{"thumb_offset", func(i *domain.IGPostIntent) { i.ThumbOffset = &offset }},
		{"is_ai_generated", func(i *domain.IGPostIntent) { i.IsAIGenerated = true }},
		{"is_paid_partnership", func(i *domain.IGPostIntent) { i.IsPaidPartnership = true }},
		{"branded_content_sponsor_ids", func(i *domain.IGPostIntent) { i.BrandedContentSponsorIDs = []string{"999"} }},
		{"audio_configuration_id_only", func(i *domain.IGPostIntent) {
			i.AudioConfiguration = &domain.IGAudioConfig{AudioID: "audio_123"}
		}},
		{"audio_configuration_with_volumes", func(i *domain.IGPostIntent) {
			i.AudioConfiguration = &domain.IGAudioConfig{AudioID: "audio_123", AudioVolume: &audioVol, VideoVolume: &videoVol}
		}},
		{"first_comment", func(i *domain.IGPostIntent) { i.FirstComment = "Link in bio!" }},
		{"schedule_at", func(i *domain.IGPostIntent) { i.ScheduleAt = &schedAt }},
	}

	seen := map[[32]byte]string{base.Digest(): "base"}
	for _, tc := range variants {
		in := base
		tc.mutate(&in)
		d := in.Digest()
		if prev, dup := seen[d]; dup {
			t.Errorf("variant %s collided with %s (%x)", tc.name, prev, d)
		}
		seen[d] = tc.name
	}
}

package domain_test

import (
	"encoding/hex"
	"testing"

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

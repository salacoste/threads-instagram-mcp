package domain_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
)

// T-05-01-4
// FR-030 AC1
func TestPayloadDigest_CanonicalAndSensitive(t *testing.T) {
	jsonBytes, err := os.ReadFile(filepath.Join("testdata", "digest_post.json"))
	if err != nil {
		t.Fatalf("reading golden json: %v", err)
	}
	shaBytes, err := os.ReadFile(filepath.Join("testdata", "digest_post.sha256"))
	if err != nil {
		t.Fatalf("reading golden sha256: %v", err)
	}
	wantHex := strings.TrimSpace(string(shaBytes))
	if len(wantHex) != 64 {
		t.Fatalf("golden sha256 has length %d, want 64", len(wantHex))
	}

	var goldenIntent domain.PostIntent
	if err := json.Unmarshal(jsonBytes, &goldenIntent); err != nil {
		t.Fatalf("unmarshaling golden json into PostIntent: %v", err)
	}
	gotHex, err := domain.PayloadDigest(goldenIntent)
	if err != nil {
		t.Fatalf("PayloadDigest(goldenIntent) error: %v", err)
	}
	if gotHex != wantHex {
		t.Errorf("PayloadDigest(goldenIntent) = %q, want %q", gotHex, wantHex)
	}
	aliasHex, err := domain.Digest(goldenIntent)
	if err != nil {
		t.Fatalf("Digest(goldenIntent) error: %v", err)
	}
	if aliasHex != gotHex {
		t.Errorf("Digest(goldenIntent) = %q, want %q", aliasHex, gotHex)
	}

	// Two JSON encodings with different key insertion orders and whitespace produce equal intents and identical digests.
	rawA := `{
		"topic_tag": "golang",
		"text": "Hello Threads! 🌍 & welcome",
		"reply_control": "everyone",
		"media_kind": "image",
		"media": [{"url": "https://media.example.com/a.jpg", "staged_id": "med_01", "kind": "image", "alt_text": "sunset"}],
		"account": "@alice"
	}`
	rawB := `{"account":"@alice","media":[{"alt_text":"sunset","kind":"image","staged_id":"med_01","url":"https://media.example.com/a.jpg"}],"media_kind":"image","reply_control":"everyone","text":"Hello Threads! 🌍 & welcome","topic_tag":"golang"}`

	var intentA, intentB domain.PostIntent
	if err := json.Unmarshal([]byte(rawA), &intentA); err != nil {
		t.Fatalf("unmarshal A: %v", err)
	}
	if err := json.Unmarshal([]byte(rawB), &intentB); err != nil {
		t.Fatalf("unmarshal B: %v", err)
	}
	if !reflect.DeepEqual(intentA, intentB) {
		t.Fatalf("unmarshaled intents differ: %+v vs %+v", intentA, intentB)
	}
	digestA, err := domain.PayloadDigest(intentA)
	if err != nil {
		t.Fatalf("PayloadDigest(intentA): %v", err)
	}
	digestB, err := domain.PayloadDigest(intentB)
	if err != nil {
		t.Fatalf("PayloadDigest(intentB): %v", err)
	}
	if digestA != digestB || digestA != wantHex {
		t.Errorf("digests mismatch: A=%q B=%q want=%q", digestA, digestB, wantHex)
	}

	// Sensitivity: any change in text, media ref, or kind must change the digest.
	base := goldenIntent
	baseDigest := gotHex

	mutatedText := base
	mutatedText.Text = "Hello Threads! 🌍 & welcomf"
	if d, err := domain.PayloadDigest(mutatedText); err != nil || d == baseDigest {
		t.Errorf("mutating 1 rune of Text did not change digest (err=%v, d=%q)", err, d)
	}

	mutatedMedia := base
	mutatedMedia.Media = append([]domain.MediaRef(nil), base.Media...)
	mutatedMedia.Media[0].AltText = "sunrise"
	if d, err := domain.PayloadDigest(mutatedMedia); err != nil || d == baseDigest {
		t.Errorf("mutating MediaRef did not change digest (err=%v, d=%q)", err, d)
	}

	mutatedQuote := base
	mutatedQuote.QuotePostID = "post_999"
	if d, err := domain.PayloadDigest(mutatedQuote); err != nil || d == baseDigest {
		t.Errorf("setting QuotePostID (kind quote) did not change digest (err=%v, d=%q)", err, d)
	}

	mutatedReply := domain.ReplyIntent{
		ReplyTo: "post_1",
		Text:    base.Text,
	}
	if d, err := domain.PayloadDigest(mutatedReply); err != nil || d == baseDigest {
		t.Errorf("ReplyIntent digest collided with PostIntent (err=%v, d=%q)", err, d)
	}

	// Distinct zero/minimal intents of each kind have distinct digests because "kind" is included.
	kinds := []domain.Intent{
		domain.PostIntent{},
		domain.ReplyIntent{},
		domain.RepostIntent{},
		domain.ChainIntent{},
		domain.DisconnectIntent{},
	}
	seenDigests := make(map[string]bool, len(kinds))
	for _, in := range kinds {
		d, err := domain.PayloadDigest(in)
		if err != nil {
			t.Fatalf("PayloadDigest(%T) error: %v", in, err)
		}
		if len(d) != 64 {
			t.Errorf("PayloadDigest(%T) len = %d, want 64", in, len(d))
		}
		if seenDigests[d] {
			t.Errorf("digest collision across empty intents for %T: %q", in, d)
		}
		seenDigests[d] = true
	}

	if _, err := domain.PayloadDigest(nil); err == nil {
		t.Errorf("PayloadDigest(nil) succeeded, want error")
	}
	var typedNil *domain.PostIntent
	if _, err := domain.PayloadDigest(typedNil); err == nil {
		t.Errorf("PayloadDigest((*PostIntent)(nil)) succeeded, want error")
	}
}

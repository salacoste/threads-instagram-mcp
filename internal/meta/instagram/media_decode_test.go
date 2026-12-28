package instagram_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
)

func loadFixtureBody(t *testing.T, rel string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "fixtures", "instagram", filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("read fixture %s: %v", rel, err)
	}
	var env struct {
		Body json.RawMessage `json:"body"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("unmarshal fixture %s: %v", rel, err)
	}
	return env.Body
}

// T-16-04-1
// FR-111 AC1
func TestDecodeMedia_FieldsAndMissingMediaURL(t *testing.T) {
	t.Run("page1-with-fields-and-after", func(t *testing.T) {
		page, err := instagram.DecodeMedia(loadFixtureBody(t, "media_list_page1.json"))
		if err != nil {
			t.Fatalf("DecodeMedia(page1): %v", err)
		}
		if len(page.Items) != 1 {
			t.Fatalf("len(Items) = %d, want 1", len(page.Items))
		}
		it := page.Items[0]
		if it.ID != "17900000000010001" || it.MediaType != "IMAGE" || it.MediaProductType != "FEED" {
			t.Errorf("unexpected item identity/type: %+v", it)
		}
		if it.Caption != "Sample IG post" || it.MediaURL == "" || it.ThumbnailURL == "" || it.Permalink == "" {
			t.Errorf("missing expected fields: %+v", it)
		}
		if it.Timestamp.IsZero() {
			t.Errorf("Timestamp is zero")
		}
		if page.After != "AFTER_CURSOR" {
			t.Errorf("After = %q, want AFTER_CURSOR", page.After)
		}
	})

	t.Run("reel-without-media-url", func(t *testing.T) {
		page, err := instagram.DecodeMedia(loadFixtureBody(t, "media_list_reel_no_media_url.json"))
		if err != nil {
			t.Fatalf("DecodeMedia(reel_no_media_url): %v", err)
		}
		if len(page.Items) != 1 {
			t.Fatalf("len(Items) = %d, want 1", len(page.Items))
		}
		it := page.Items[0]
		if it.ID != "17900000000010099" || it.MediaProductType != "REELS" {
			t.Errorf("unexpected reel item: %+v", it)
		}
		if it.MediaURL != "" {
			t.Errorf("MediaURL = %q, want empty string", it.MediaURL)
		}
		if it.ThumbnailURL == "" {
			t.Errorf("ThumbnailURL should still be populated")
		}
		if page.After != "" {
			t.Errorf("After = %q, want empty on single page without paging.next", page.After)
		}
	})
}

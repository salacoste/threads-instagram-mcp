package tools_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

func requireInvalidArg(t *testing.T, err error, wantField string) *errs.Error {
	t.Helper()
	if err == nil {
		t.Fatalf("expected invalid_argument error on field %q, got nil", wantField)
	}
	e, ok := errs.As(err)
	if !ok {
		t.Fatalf("expected *errs.Error, got %T: %v", err, err)
	}
	if e.Code != errs.CodeInvalidArgument {
		t.Fatalf("code = %q, want %q", e.Code, errs.CodeInvalidArgument)
	}
	gotField, _ := e.Details["field"].(string)
	if gotField != wantField {
		t.Fatalf("details.field = %q, want %q (err=%v)", gotField, wantField, e)
	}
	return e
}

// T-07-01-2
// FR-040 AC2
func TestParsePost_TextLimitBoundary(t *testing.T) {
	// Use a ZWJ family emoji (1 grapheme, 7 codepoints, 11 UTF-16 units) repeated
	// to ensure the boundary is enforced via tools.TextLen.
	unit := "\U0001F468\u200D\U0001F469\u200D\U0001F467\u200D\U0001F466"
	okText := strings.Repeat(unit, 500)
	if tools.TextLen(okText) != 500 {
		t.Fatalf("setup: TextLen(okText) = %d, want 500", tools.TextLen(okText))
	}

	intent, err := tools.ParsePost(tools.PostDTO{Text: okText})
	if err != nil {
		t.Fatalf("ParsePost(500 graphemes) unexpected error: %v", err)
	}
	if intent.Text != okText {
		t.Fatalf("intent.Text mismatch")
	}
	if intent.MediaKind != domain.MediaKindText {
		t.Fatalf("intent.MediaKind = %q, want %q", intent.MediaKind, domain.MediaKindText)
	}

	tooLong := strings.Repeat(unit, 501)
	_, err = tools.ParsePost(tools.PostDTO{Text: tooLong})
	e := requireInvalidArg(t, err, "text")
	if gotLimit, _ := e.Details["limit"].(int); gotLimit != 500 {
		t.Fatalf("details.limit = %v, want 500", e.Details["limit"])
	}
}

// T-07-01-3
// FR-040 AC2
func TestParsePost_LinkLimit(t *testing.T) {
	t.Run("5_unique_ok", func(t *testing.T) {
		dto := tools.PostDTO{
			Text:           "See https://a.example/1 https://b.example/2 https://c.example/3 https://d.example/4",
			LinkAttachment: "https://e.example/5",
		}
		if _, err := tools.ParsePost(dto); err != nil {
			t.Fatalf("5 unique links unexpected error: %v", err)
		}
	})

	t.Run("6_unique_rejected", func(t *testing.T) {
		dto := tools.PostDTO{
			Text:           "See https://a.example/1 https://b.example/2 https://c.example/3 https://d.example/4 https://e.example/5",
			LinkAttachment: "https://f.example/6",
		}
		_, err := tools.ParsePost(dto)
		e := requireInvalidArg(t, err, "text")
		if gotLimit, _ := e.Details["limit"].(int); gotLimit != 5 {
			t.Fatalf("details.limit = %v, want 5", e.Details["limit"])
		}
	})

	t.Run("5_unique_plus_duplicates_ok", func(t *testing.T) {
		dto := tools.PostDTO{
			Text:           "https://a.example/1 https://a.example/1 https://b.example/2 https://c.example/3 https://d.example/4 https://e.example/5",
			LinkAttachment: "https://b.example/2",
		}
		if _, err := tools.ParsePost(dto); err != nil {
			t.Fatalf("5 unique + duplicates unexpected error: %v", err)
		}
	})

	t.Run("case_variant_scheme_and_host_deduped", func(t *testing.T) {
		dto := tools.PostDTO{
			Text:           "HTTPS://A.EXAMPLE/path https://a.example/path https://b.example/2 https://c.example/3 https://d.example/4",
			LinkAttachment: "https://e.example/5",
		}
		if _, err := tools.ParsePost(dto); err != nil {
			t.Fatalf("case-variant host unexpected error: %v", err)
		}
	})

	t.Run("case_variant_path_distinct", func(t *testing.T) {
		dto := tools.PostDTO{
			Text:           "https://a.example/Path https://a.example/path https://b.example/2 https://c.example/3 https://d.example/4",
			LinkAttachment: "https://e.example/5",
		}
		_, err := tools.ParsePost(dto)
		e := requireInvalidArg(t, err, "text")
		if gotLimit, _ := e.Details["limit"].(int); gotLimit != 5 {
			t.Fatalf("details.limit = %v, want 5", e.Details["limit"])
		}
	})
}

// T-07-01-4
// FR-040 AC2
func TestParsePost_MediaCountAndKind(t *testing.T) {
	makeImages := func(n int) []tools.MediaDTO {
		out := make([]tools.MediaDTO, n)
		for i := range n {
			out[i] = tools.MediaDTO{
				URL:  fmt.Sprintf("https://cdn.example/img-%d.jpg", i),
				Kind: "image",
			}
		}
		return out
	}

	cases := []struct {
		name      string
		dto       tools.PostDTO
		wantKind  domain.MediaKind
		wantField string
	}{
		{
			name:     "0_media_text",
			dto:      tools.PostDTO{Text: "hello"},
			wantKind: domain.MediaKindText,
		},
		{
			name:     "1_image",
			dto:      tools.PostDTO{Media: makeImages(1)},
			wantKind: domain.MediaKindImage,
		},
		{
			name: "1_video",
			dto: tools.PostDTO{
				Media: []tools.MediaDTO{{URL: "https://cdn.example/clip.mp4", Kind: "video"}},
			},
			wantKind: domain.MediaKindVideo,
		},
		{
			name:     "2_items_carousel",
			dto:      tools.PostDTO{Media: makeImages(2)},
			wantKind: domain.MediaKindCarousel,
		},
		{
			name:     "20_items_carousel",
			dto:      tools.PostDTO{Media: makeImages(20)},
			wantKind: domain.MediaKindCarousel,
		},
		{
			name:      "21_items_rejected",
			dto:       tools.PostDTO{Media: makeImages(21)},
			wantField: "media",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			intent, err := tools.ParsePost(tc.dto)
			if tc.wantField != "" {
				requireInvalidArg(t, err, tc.wantField)
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if intent.MediaKind != tc.wantKind {
				t.Fatalf("MediaKind = %q, want %q", intent.MediaKind, tc.wantKind)
			}
		})
	}
}

// T-07-01-5
// FR-040 AC2
func TestParsePost_MutualExclusion(t *testing.T) {
	t.Run("quote_and_reply", func(t *testing.T) {
		_, err := tools.ParsePost(tools.PostDTO{
			Text:        "both",
			QuotePostID: "post_1",
			ReplyTo:     "post_2",
		})
		requireInvalidArg(t, err, "quote_post_id")
	})

	t.Run("media_and_carousel", func(t *testing.T) {
		img := tools.MediaDTO{URL: "https://cdn.example/a.jpg", Kind: "image"}
		_, err := tools.ParsePost(tools.PostDTO{
			Media:    []tools.MediaDTO{img},
			Carousel: []tools.MediaDTO{img, img},
		})
		requireInvalidArg(t, err, "carousel")
	})

	t.Run("alt_text_without_media", func(t *testing.T) {
		_, err := tools.ParsePost(tools.PostDTO{
			Text:    "hello",
			AltText: "a cat",
		})
		requireInvalidArg(t, err, "alt_text")
	})
}

// T-07-01-6
// FR-040 AC2
func TestParsePost_DigestStable(t *testing.T) {
	raw1 := `{"text":"Hello world","account":"main","dry_run":true,"media":[{"kind":"image","url":"https://cdn.example/1.jpg","alt_text":"photo"}]}`
	raw2 := `{
		"dry_run": true,
		"media": [
			{
				"alt_text": "photo",
				"url": "https://cdn.example/1.jpg",
				"kind": "image"
			}
		],
		"account": "main",
		"text": "Hello world"
	}`

	var dto1, dto2 tools.PostDTO
	if err := json.Unmarshal([]byte(raw1), &dto1); err != nil {
		t.Fatalf("unmarshal raw1: %v", err)
	}
	if err := json.Unmarshal([]byte(raw2), &dto2); err != nil {
		t.Fatalf("unmarshal raw2: %v", err)
	}

	intent1, err := tools.ParsePost(dto1)
	if err != nil {
		t.Fatalf("ParsePost(dto1): %v", err)
	}
	intent2, err := tools.ParsePost(dto2)
	if err != nil {
		t.Fatalf("ParsePost(dto2): %v", err)
	}

	if !reflect.DeepEqual(intent1, intent2) {
		t.Fatalf("intents differ:\n1=%+v\n2=%+v", intent1, intent2)
	}

	d1, err := domain.Digest(intent1)
	if err != nil {
		t.Fatalf("Digest(intent1): %v", err)
	}
	d2, err := domain.Digest(intent2)
	if err != nil {
		t.Fatalf("Digest(intent2): %v", err)
	}
	if d1 == "" || d1 != d2 {
		t.Fatalf("digests differ or empty: %q vs %q", d1, d2)
	}

	// Setting any Wave 7B field must change the canonical digest.
	intentWithFlags, err := tools.ParsePost(tools.PostDTO{
		Text:                     "Hello world",
		Account:                  "main",
		DryRun:                   true,
		Media:                    []tools.MediaDTO{{Kind: "image", URL: "https://cdn.example/1.jpg", AltText: "photo"}},
		CrossreshareToIG:         true,
		CrossreshareToIGDarkMode: true,
		AllowlistedCountryCodes:  []string{"US", "CA"},
	})
	if err != nil {
		t.Fatalf("ParsePost(with flags): %v", err)
	}
	d3, err := domain.Digest(intentWithFlags)
	if err != nil {
		t.Fatalf("Digest(intentWithFlags): %v", err)
	}
	if d3 == d1 {
		t.Fatalf("expected digest to change when crossreshare/geo-gating flags are set")
	}
}

package tools_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

type stubMediaLookup struct {
	staged map[string]media.LookupInfo
	urls   map[string]media.LookupInfo
}

func (s stubMediaLookup) LookupStaged(id string) (media.LookupInfo, error) {
	if info, ok := s.staged[id]; ok {
		return info, nil
	}
	return media.LookupInfo{}, errs.New(errs.CodeNotFound, "staged media not found", errs.WithDetails{"staged_media_id": id})
}

func (s stubMediaLookup) LookupURL(rawURL string) (media.LookupInfo, error) {
	if info, ok := s.urls[rawURL]; ok {
		return info, nil
	}
	return media.LookupInfo{URL: rawURL, ContentType: ""}, nil
}

func makeStubIGLookup() stubMediaLookup {
	jpegHead := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10}
	pngHead := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}
	gifHead := []byte("GIF89a\x01\x00\x01\x00")

	staged := map[string]media.LookupInfo{
		"sm_jpg": {
			ID:          "sm_jpg",
			URL:         "https://media.example.test/ok.jpg",
			ContentType: "image/jpeg",
			Head:        jpegHead,
			SHA256:      "1111111111111111111111111111111111111111111111111111111111111111",
			Width:       640,
			Height:      480,
		},
		"sm_png": {
			ID:          "sm_png",
			URL:         "https://media.example.test/bad.png",
			ContentType: "image/png",
			Head:        pngHead,
			SHA256:      "2222222222222222222222222222222222222222222222222222222222222222",
			Width:       1080,
			Height:      1350,
		},
		"sm_gif": {
			ID:          "sm_gif",
			URL:         "https://media.example.test/anim.gif",
			ContentType: "image/gif",
			Head:        gifHead,
			SHA256:      "3333333333333333333333333333333333333333333333333333333333333333",
			Width:       16,
			Height:      16,
		},
		"sm_vid_30s": {
			ID:          "sm_vid_30s",
			URL:         "https://media.example.test/reel.mp4",
			ContentType: "video/mp4",
			Format:      media.FormatMP4,
			VideoCodec:  media.CodecH264,
			AudioCodec:  media.CodecAAC,
			Duration:    30 * time.Second,
			Bytes:       2 << 20,
			SHA256:      "4444444444444444444444444444444444444444444444444444444444444444",
			Width:       1080,
			Height:      1920,
		},
		"sm_vid_15s": {
			ID:          "sm_vid_15s",
			URL:         "https://media.example.test/story.mp4",
			ContentType: "video/mp4",
			Format:      media.FormatMP4,
			VideoCodec:  media.CodecH264,
			AudioCodec:  media.CodecAAC,
			Duration:    15 * time.Second,
			Bytes:       1 << 20,
			SHA256:      "5555555555555555555555555555555555555555555555555555555555555555",
			Width:       1080,
			Height:      1920,
		},
		"sm_vid_61s": {
			ID:          "sm_vid_61s",
			URL:         "https://media.example.test/too_long_story.mp4",
			ContentType: "video/mp4",
			Format:      media.FormatMP4,
			VideoCodec:  media.CodecH264,
			AudioCodec:  media.CodecAAC,
			Duration:    61 * time.Second,
			Bytes:       4 << 20,
			SHA256:      "6666666666666666666666666666666666666666666666666666666666666666",
		},
		"sm_vid_2s": {
			ID:          "sm_vid_2s",
			URL:         "https://media.example.test/too_short_reel.mp4",
			ContentType: "video/mp4",
			Format:      media.FormatMP4,
			VideoCodec:  media.CodecH264,
			AudioCodec:  media.CodecAAC,
			Duration:    2 * time.Second,
			Bytes:       512 << 10,
			SHA256:      "7777777777777777777777777777777777777777777777777777777777777777",
		},
		"sm_vid_avi": {
			ID:          "sm_vid_avi",
			URL:         "https://media.example.test/bad.avi",
			ContentType: "video/x-msvideo",
			Format:      "avi",
			VideoCodec:  media.CodecH264,
			AudioCodec:  media.CodecAAC,
			Duration:    10 * time.Second,
			Bytes:       1 << 20,
			SHA256:      "8888888888888888888888888888888888888888888888888888888888888888",
		},
		"sm_vid_vp9": {
			ID:          "sm_vid_vp9",
			URL:         "https://media.example.test/bad_vp9.mp4",
			ContentType: "video/mp4",
			Format:      media.FormatMP4,
			VideoCodec:  media.CodecVP9,
			AudioCodec:  media.CodecAAC,
			Duration:    10 * time.Second,
			Bytes:       1 << 20,
			SHA256:      "9999999999999999999999999999999999999999999999999999999999999999",
		},
	}
	for i := 0; i < 25; i++ {
		id := fmt.Sprintf("sm_jpg_%02d", i)
		staged[id] = media.LookupInfo{
			ID:          id,
			URL:         fmt.Sprintf("https://media.example.test/c%02d.jpg", i),
			ContentType: "image/jpeg",
			Head:        jpegHead,
			SHA256:      fmt.Sprintf("%064x", i+10),
			Width:       640,
			Height:      480,
		}
	}

	return stubMediaLookup{
		staged: staged,
		urls: map[string]media.LookupInfo{
			"https://cdn.example.test/ok.jpg":  {URL: "https://cdn.example.test/ok.jpg", ContentType: "image/jpeg"},
			"https://cdn.example.test/bad.png": {URL: "https://cdn.example.test/bad.png", ContentType: "image/png"},
		},
	}
}

func makeCarouselJSON(n int) json.RawMessage {
	items := make([]map[string]any, n)
	for i := 0; i < n; i++ {
		items[i] = map[string]any{"staged_media_id": fmt.Sprintf("sm_jpg_%02d", i)}
	}
	b, _ := json.Marshal(map[string]any{
		"kind":    "carousel",
		"caption": fmt.Sprintf("carousel of %d", n),
		"media":   items,
	})
	return b
}

func repeatTokens(prefix string, n int) string {
	parts := make([]string, n)
	for i := 0; i < n; i++ {
		parts[i] = fmt.Sprintf("%s%d", prefix, i+1)
	}
	return strings.Join(parts, " ")
}

// T-16-06-1
// FR-112 AC1
func TestParseIGPublish_ImageAndCarousel(t *testing.T) {
	lookup := makeStubIGLookup()

	t.Run("image_1_jpeg_ok", func(t *testing.T) {
		raw := json.RawMessage(`{"kind":"image","caption":"sunset","alt_text":"orange sky","media":[{"staged_media_id":"sm_jpg"}]}`)
		in, err := tools.ParseIGPublish(raw, lookup)
		if err != nil {
			t.Fatalf("ParseIGPublish(1 JPEG): %v", err)
		}
		if in.IGKind != domain.IGKindImage || in.Kind() != domain.KindIGPublish {
			t.Errorf("kinds = (%q, %q), want (image, ig_publish)", in.IGKind, in.Kind())
		}
		if len(in.Items) != 1 || in.Items[0].StagedID != "sm_jpg" || in.Items[0].SHA256 == "" {
			t.Errorf("unexpected items: %+v", in.Items)
		}
		if in.Caption != "sunset" || in.AltText != "orange sky" {
			t.Errorf("unexpected caption/alt_text: %q / %q", in.Caption, in.AltText)
		}
	})

	t.Run("image_media_id_alias_ok", func(t *testing.T) {
		raw := json.RawMessage(`{"kind":"image","media":[{"media_id":"sm_jpg"}]}`)
		in, err := tools.ParseIGPublish(raw, lookup)
		if err != nil {
			t.Fatalf("ParseIGPublish(media_id alias): %v", err)
		}
		if len(in.Items) != 1 || in.Items[0].StagedID != "sm_jpg" {
			t.Errorf("unexpected items: %+v", in.Items)
		}
	})

	t.Run("image_url_jpeg_ok", func(t *testing.T) {
		raw := json.RawMessage(`{"kind":"image","media":[{"url":"https://cdn.example.test/ok.jpg"}]}`)
		in, err := tools.ParseIGPublish(raw, lookup)
		if err != nil {
			t.Fatalf("ParseIGPublish(url jpeg): %v", err)
		}
		if len(in.Items) != 1 || in.Items[0].URL != "https://cdn.example.test/ok.jpg" {
			t.Errorf("unexpected items: %+v", in.Items)
		}
	})

	mediaInvalidCases := []struct {
		name string
		raw  string
	}{
		{"image_png", `{"kind":"image","media":[{"staged_media_id":"sm_png"}]}`},
		{"image_gif", `{"kind":"image","media":[{"staged_media_id":"sm_gif"}]}`},
		{"image_url_png", `{"kind":"image","media":[{"url":"https://cdn.example.test/bad.png"}]}`},
		{"carousel_with_png_child", `{"kind":"carousel","media":[{"staged_media_id":"sm_jpg"},{"staged_media_id":"sm_png"}]}`},
	}
	for _, tc := range mediaInvalidCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tools.ParseIGPublish(json.RawMessage(tc.raw), lookup)
			de, ok := errs.As(err)
			if !ok {
				t.Fatalf("expected *errs.Error, got %v", err)
			}
			if de.Code != errs.CodeMediaInvalid {
				t.Errorf("code = %q, want %q", de.Code, errs.CodeMediaInvalid)
			}
			if de.Details["reason"] != "jpeg_only" {
				t.Errorf("details.reason = %v, want jpeg_only", de.Details["reason"])
			}
		})
	}

	t.Run("carousel_1_item_fails_min_2", func(t *testing.T) {
		_, err := tools.ParseIGPublish(makeCarouselJSON(1), lookup)
		de, ok := errs.As(err)
		if !ok || de.Code != errs.CodeInvalidArgument {
			t.Fatalf("err = %v, want invalid_argument", err)
		}
		if de.Details["min"] != 2 {
			t.Errorf("details.min = %v, want 2", de.Details["min"])
		}
	})

	t.Run("carousel_20_items_ok_ordered", func(t *testing.T) {
		in, err := tools.ParseIGPublish(makeCarouselJSON(20), lookup)
		if err != nil {
			t.Fatalf("ParseIGPublish(carousel 20): %v", err)
		}
		if in.IGKind != domain.IGKindCarousel || len(in.Items) != 20 {
			t.Fatalf("got kind=%q len=%d, want carousel len=20", in.IGKind, len(in.Items))
		}
		for i, it := range in.Items {
			want := fmt.Sprintf("sm_jpg_%02d", i)
			if it.StagedID != want {
				t.Errorf("item[%d].StagedID = %q, want %q", i, it.StagedID, want)
			}
		}
	})

	t.Run("carousel_21_items_fails_max_20", func(t *testing.T) {
		_, err := tools.ParseIGPublish(makeCarouselJSON(21), lookup)
		de, ok := errs.As(err)
		if !ok || de.Code != errs.CodeInvalidArgument {
			t.Fatalf("err = %v, want invalid_argument", err)
		}
		if de.Details["max"] != 20 {
			t.Errorf("details.max = %v, want 20", de.Details["max"])
		}
	})

	t.Run("caption_2200_ok_2201_fail", func(t *testing.T) {
		okRaw, _ := json.Marshal(map[string]any{
			"kind":    "image",
			"caption": strings.Repeat("a", 2200),
			"media":   []map[string]any{{"staged_media_id": "sm_jpg"}},
		})
		if _, err := tools.ParseIGPublish(okRaw, lookup); err != nil {
			t.Fatalf("caption 2200 failed: %v", err)
		}

		badRaw, _ := json.Marshal(map[string]any{
			"kind":    "image",
			"caption": strings.Repeat("a", 2201),
			"media":   []map[string]any{{"staged_media_id": "sm_jpg"}},
		})
		_, err := tools.ParseIGPublish(badRaw, lookup)
		de, ok := errs.As(err)
		if !ok || de.Code != errs.CodeInvalidArgument || de.Details["field"] != "caption" {
			t.Fatalf("caption 2201 = %v, want invalid_argument details.field=caption", err)
		}
	})

	t.Run("hashtags_30_ok_31_fail", func(t *testing.T) {
		okRaw, _ := json.Marshal(map[string]any{
			"kind":    "image",
			"caption": repeatTokens("#tag", 30),
			"media":   []map[string]any{{"staged_media_id": "sm_jpg"}},
		})
		if _, err := tools.ParseIGPublish(okRaw, lookup); err != nil {
			t.Fatalf("30 hashtags failed: %v", err)
		}

		badRaw, _ := json.Marshal(map[string]any{
			"kind":    "image",
			"caption": repeatTokens("#tag", 31),
			"media":   []map[string]any{{"staged_media_id": "sm_jpg"}},
		})
		_, err := tools.ParseIGPublish(badRaw, lookup)
		de, ok := errs.As(err)
		if !ok || de.Code != errs.CodeInvalidArgument || de.Details["field"] != "caption" {
			t.Fatalf("31 hashtags = %v, want invalid_argument details.field=caption", err)
		}
	})

	t.Run("mentions_20_ok_21_fail", func(t *testing.T) {
		okRaw, _ := json.Marshal(map[string]any{
			"kind":    "image",
			"caption": repeatTokens("@user", 20),
			"media":   []map[string]any{{"staged_media_id": "sm_jpg"}},
		})
		if _, err := tools.ParseIGPublish(okRaw, lookup); err != nil {
			t.Fatalf("20 mentions failed: %v", err)
		}

		badRaw, _ := json.Marshal(map[string]any{
			"kind":    "image",
			"caption": repeatTokens("@user", 21),
			"media":   []map[string]any{{"staged_media_id": "sm_jpg"}},
		})
		_, err := tools.ParseIGPublish(badRaw, lookup)
		de, ok := errs.As(err)
		if !ok || de.Code != errs.CodeInvalidArgument || de.Details["field"] != "caption" {
			t.Fatalf("21 mentions = %v, want invalid_argument details.field=caption", err)
		}
	})
}

// T-16-06-3
// FR-112 AC1
func FuzzParseIGPublish(f *testing.F) {
	lookup := makeStubIGLookup()
	seeds := [][]byte{
		[]byte(`{"kind":"image","media":[{"staged_media_id":"sm_jpg"}]}`),
		[]byte(`{"kind":"image","media":[{"staged_media_id":"sm_png"}]}`),
		[]byte(`{"kind":"image","media":[{"staged_media_id":"sm_gif"}]}`),
		[]byte(`{"kind":"carousel","media":[{"staged_media_id":"sm_jpg_00"},{"staged_media_id":"sm_jpg_01"}]}`),
		makeCarouselJSON(1),
		makeCarouselJSON(20),
		makeCarouselJSON(21),
		[]byte(`{"kind":"video","media":[{"staged_media_id":"sm_jpg"}]}`),
		[]byte(`{"kind":"reel","media":[{"staged_media_id":"sm_jpg"}]}`),
		[]byte(`{"kind":"story","media":[{"staged_media_id":"sm_jpg"}]}`),
		[]byte(`{}`),
		[]byte(`null`),
		[]byte(`not json`),
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		in, err := tools.ParseIGPublish(json.RawMessage(data), lookup)
		if err != nil {
			return
		}
		if in.Kind() != domain.KindIGPublish {
			t.Errorf("valid intent has Kind() = %q, want %q", in.Kind(), domain.KindIGPublish)
		}
		if len(in.Items) < 1 || len(in.Items) > 20 {
			t.Errorf("valid intent has %d items, want 1..20", len(in.Items))
		}
	})
}

// T-16-07-1
// FR-112 AC1
func TestParseIGPublish_VideoReelStory(t *testing.T) {
	lookup := makeStubIGLookup()

	t.Run("reel_ok_defaults_share_to_feed_and_cover", func(t *testing.T) {
		raw := json.RawMessage(`{"kind":"reel","caption":"my reel","cover_media_id":"sm_jpg","media":[{"staged_media_id":"sm_vid_30s"}]}`)
		in, err := tools.ParseIGPublish(raw, lookup)
		if err != nil {
			t.Fatalf("ParseIGPublish(reel): %v", err)
		}
		if in.IGKind != domain.IGKindReel {
			t.Errorf("IGKind = %q, want reel", in.IGKind)
		}
		if in.ShareToFeed == nil || !*in.ShareToFeed {
			t.Errorf("ShareToFeed = %v, want true by default", in.ShareToFeed)
		}
		if in.Cover == nil || in.Cover.StagedID != "sm_jpg" || in.Cover.Kind != domain.MediaKindImage {
			t.Errorf("Cover = %+v, want sm_jpg", in.Cover)
		}
		if len(in.Items) != 1 || in.Items[0].Kind != domain.MediaKindVideo || in.Items[0].StagedID != "sm_vid_30s" {
			t.Errorf("Items = %+v, want 1 video item sm_vid_30s", in.Items)
		}
	})

	t.Run("reel_share_to_feed_false_respected", func(t *testing.T) {
		raw := json.RawMessage(`{"kind":"reels","share_to_feed":false,"media":[{"staged_media_id":"sm_vid_30s"}]}`)
		in, err := tools.ParseIGPublish(raw, lookup)
		if err != nil {
			t.Fatalf("ParseIGPublish(reels false): %v", err)
		}
		if in.ShareToFeed == nil || *in.ShareToFeed {
			t.Errorf("ShareToFeed = %v, want false", in.ShareToFeed)
		}
	})

	t.Run("reel_cover_png_rejected", func(t *testing.T) {
		raw := json.RawMessage(`{"kind":"reel","cover_media_id":"sm_png","media":[{"staged_media_id":"sm_vid_30s"}]}`)
		_, err := tools.ParseIGPublish(raw, lookup)
		de, ok := errs.As(err)
		if !ok || de.Code != errs.CodeMediaInvalid || de.Details["reason"] != "jpeg_only" {
			t.Fatalf("err = %v, want media_invalid{reason=jpeg_only}", err)
		}
	})

	t.Run("video_ok_forces_share_to_feed_true", func(t *testing.T) {
		raw := json.RawMessage(`{"kind":"video","caption":"feed video","share_to_feed":false,"media":[{"staged_media_id":"sm_vid_30s"}]}`)
		in, err := tools.ParseIGPublish(raw, lookup)
		if err != nil {
			t.Fatalf("ParseIGPublish(video): %v", err)
		}
		if in.IGKind != domain.IGKindVideo {
			t.Errorf("IGKind = %q, want video", in.IGKind)
		}
		if in.ShareToFeed == nil || !*in.ShareToFeed {
			t.Errorf("ShareToFeed = %v, want forced true for kind=video", in.ShareToFeed)
		}
		if len(in.Items) != 1 || in.Items[0].Kind != domain.MediaKindVideo {
			t.Errorf("Items = %+v, want 1 video item", in.Items)
		}
	})

	t.Run("story_jpeg_ok", func(t *testing.T) {
		raw := json.RawMessage(`{"kind":"story","media":[{"staged_media_id":"sm_jpg"}]}`)
		in, err := tools.ParseIGPublish(raw, lookup)
		if err != nil {
			t.Fatalf("ParseIGPublish(story jpeg): %v", err)
		}
		if in.IGKind != domain.IGKindStory {
			t.Errorf("IGKind = %q, want story", in.IGKind)
		}
		if len(in.Items) != 1 || in.Items[0].Kind != domain.MediaKindImage {
			t.Errorf("Items = %+v, want 1 image item", in.Items)
		}
	})

	t.Run("story_video_ok", func(t *testing.T) {
		raw := json.RawMessage(`{"kind":"stories","media":[{"staged_media_id":"sm_vid_15s"}]}`)
		in, err := tools.ParseIGPublish(raw, lookup)
		if err != nil {
			t.Fatalf("ParseIGPublish(story video): %v", err)
		}
		if in.IGKind != domain.IGKindStory {
			t.Errorf("IGKind = %q, want story", in.IGKind)
		}
		if len(in.Items) != 1 || in.Items[0].Kind != domain.MediaKindVideo {
			t.Errorf("Items = %+v, want 1 video item", in.Items)
		}
	})

	t.Run("story_with_caption_fail", func(t *testing.T) {
		raw := json.RawMessage(`{"kind":"story","caption":"not allowed","media":[{"staged_media_id":"sm_jpg"}]}`)
		_, err := tools.ParseIGPublish(raw, lookup)
		de, ok := errs.As(err)
		if !ok || de.Code != errs.CodeInvalidArgument || de.Details["field"] != "caption" {
			t.Fatalf("err = %v, want invalid_argument{field=caption}", err)
		}
	})

	t.Run("story_with_2_items_fail", func(t *testing.T) {
		raw := json.RawMessage(`{"kind":"story","media":[{"staged_media_id":"sm_jpg"},{"staged_media_id":"sm_vid_15s"}]}`)
		_, err := tools.ParseIGPublish(raw, lookup)
		de, ok := errs.As(err)
		if !ok || de.Code != errs.CodeInvalidArgument || de.Details["field"] != "media" {
			t.Fatalf("err = %v, want invalid_argument{field=media}", err)
		}
	})

	t.Run("carousel_3_images_2_videos_ok", func(t *testing.T) {
		raw := json.RawMessage(`{
			"kind":"carousel",
			"caption":"mixed media",
			"media":[
				{"staged_media_id":"sm_jpg_00"},
				{"staged_media_id":"sm_vid_15s"},
				{"staged_media_id":"sm_jpg_01"},
				{"staged_media_id":"sm_vid_30s"},
				{"staged_media_id":"sm_jpg_02"}
			]
		}`)
		in, err := tools.ParseIGPublish(raw, lookup)
		if err != nil {
			t.Fatalf("ParseIGPublish(mixed carousel): %v", err)
		}
		if in.IGKind != domain.IGKindCarousel || len(in.Items) != 5 {
			t.Fatalf("got kind=%q len=%d, want carousel len=5", in.IGKind, len(in.Items))
		}
		wantKinds := []domain.MediaKind{
			domain.MediaKindImage,
			domain.MediaKindVideo,
			domain.MediaKindImage,
			domain.MediaKindVideo,
			domain.MediaKindImage,
		}
		for i, wantK := range wantKinds {
			if in.Items[i].Kind != wantK {
				t.Errorf("item[%d].Kind = %q, want %q", i, in.Items[i].Kind, wantK)
			}
		}
	})

	mediaInvalidCases := []struct {
		name       string
		raw        string
		wantReason string
	}{
		{"story_video_61s_fail", `{"kind":"story","media":[{"staged_media_id":"sm_vid_61s"}]}`, "duration"},
		{"reel_video_2s_fail", `{"kind":"reel","media":[{"staged_media_id":"sm_vid_2s"}]}`, "duration"},
		{"reel_avi_fail", `{"kind":"reel","media":[{"staged_media_id":"sm_vid_avi"}]}`, "container"},
		{"reel_vp9_fail", `{"kind":"reel","media":[{"staged_media_id":"sm_vid_vp9"}]}`, "codec"},
		{"carousel_video_61s_fail", `{"kind":"carousel","media":[{"staged_media_id":"sm_jpg"},{"staged_media_id":"sm_vid_61s"}]}`, "duration"},
	}
	for _, tc := range mediaInvalidCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tools.ParseIGPublish(json.RawMessage(tc.raw), lookup)
			de, ok := errs.As(err)
			if !ok || de.Code != errs.CodeMediaInvalid {
				t.Fatalf("err = %v, want *errs.Error(media_invalid)", err)
			}
			if got := de.Details["reason"]; got != tc.wantReason {
				t.Errorf("details.reason = %v, want %q", got, tc.wantReason)
			}
		})
	}
}

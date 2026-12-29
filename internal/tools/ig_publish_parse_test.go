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

func TestParseIGPublish_CreatorParityAndScheduling(t *testing.T) {
	lookup := makeStubIGLookup()
	baseNow := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	t.Run("reel_trial_params_and_thumb_offset_ok", func(t *testing.T) {
		raw := json.RawMessage(`{
			"kind":"reel",
			"caption":"trial reel",
			"media":[{"staged_media_id":"sm_vid_30s"}],
			"trial_params":{"graduation_strategy":"SS_PERFORMANCE"},
			"collaborators":["@alice","@@bob","charlie_1.x"],
			"location_id":"123456789",
			"thumb_offset":2500,
			"is_ai_generated":true,
			"is_paid_partnership":true,
			"branded_content_sponsor_ids":["111","222"],
			"dry_run":true
		}`)
		in, err := tools.ParseIGPublishAt(raw, lookup, baseNow)
		if err != nil {
			t.Fatalf("ParseIGPublishAt(trial reel): %v", err)
		}
		if in.TrialParams == nil || in.TrialParams.GraduationStrategy != "SS_PERFORMANCE" {
			t.Errorf("TrialParams = %+v, want SS_PERFORMANCE", in.TrialParams)
		}
		wantCollabs := []string{"alice", "bob", "charlie_1.x"}
		if len(in.Collaborators) != 3 || in.Collaborators[0] != wantCollabs[0] || in.Collaborators[1] != wantCollabs[1] || in.Collaborators[2] != wantCollabs[2] {
			t.Errorf("Collaborators = %v, want %v", in.Collaborators, wantCollabs)
		}
		if in.LocationID != "123456789" {
			t.Errorf("LocationID = %q, want 123456789", in.LocationID)
		}
		if in.ThumbOffset == nil || *in.ThumbOffset != 2500 {
			t.Errorf("ThumbOffset = %v, want 2500", in.ThumbOffset)
		}
		if !in.IsAIGenerated || !in.IsPaidPartnership {
			t.Errorf("compliance flags = (%v, %v), want (true, true)", in.IsAIGenerated, in.IsPaidPartnership)
		}
		if len(in.BrandedContentSponsorIDs) != 2 || in.BrandedContentSponsorIDs[0] != "111" || in.BrandedContentSponsorIDs[1] != "222" {
			t.Errorf("BrandedContentSponsorIDs = %v, want [111 222]", in.BrandedContentSponsorIDs)
		}
		if !in.DryRun {
			t.Errorf("DryRun = false, want true")
		}
	})

	t.Run("image_user_tags_ok", func(t *testing.T) {
		raw := json.RawMessage(`{
			"kind":"image",
			"media":[{"staged_media_id":"sm_jpg"}],
			"user_tags":[{"username":"@alice","x":0.0,"y":1.0},{"username":"bob.dev","x":0.5,"y":0.25}]
		}`)
		in, err := tools.ParseIGPublish(raw, lookup)
		if err != nil {
			t.Fatalf("ParseIGPublish(user_tags): %v", err)
		}
		if len(in.UserTags) != 2 || in.UserTags[0].Username != "alice" || in.UserTags[0].X != 0.0 || in.UserTags[0].Y != 1.0 {
			t.Errorf("UserTags = %+v", in.UserTags)
		}
	})

	t.Run("carousel_per_slide_alt_text_and_user_tags_ok", func(t *testing.T) {
		raw := json.RawMessage(`{
			"kind":"carousel",
			"caption":"mixed carousel",
			"collaborators":["@partner"],
			"is_ai_generated":true,
			"media":[
				{"staged_media_id":"sm_jpg_00","alt_text":"first slide","user_tags":[{"username":"@tag1","x":0.2,"y":0.8}]},
				{"staged_media_id":"sm_vid_15s"}
			]
		}`)
		in, err := tools.ParseIGPublish(raw, lookup)
		if err != nil {
			t.Fatalf("ParseIGPublish(carousel per-slide): %v", err)
		}
		if in.ItemAltTexts[0] != "first slide" || in.Items[0].AltText != "first slide" {
			t.Errorf("ItemAltTexts[0] = %q / Items[0].AltText = %q", in.ItemAltTexts[0], in.Items[0].AltText)
		}
		if len(in.ItemUserTags[0]) != 1 || in.ItemUserTags[0][0].Username != "tag1" {
			t.Errorf("ItemUserTags = %+v", in.ItemUserTags)
		}
	})

	t.Run("schedule_at_bounds", func(t *testing.T) {
		cases := []struct {
			name    string
			at      string
			wantErr bool
		}{
			{"exactly_2m_ok", baseNow.Add(2 * time.Minute).Format(time.RFC3339), false},
			{"1m59s_too_soon", baseNow.Add(1*time.Minute + 59*time.Second).Format(time.RFC3339), true},
			{"90d_ok", baseNow.Add(90 * 24 * time.Hour).Format(time.RFC3339), false},
			{"90d_plus_1s_too_far", baseNow.Add(90*24*time.Hour + time.Second).Format(time.RFC3339), true},
			{"bad_format", "not-a-timestamp", true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				raw, _ := json.Marshal(map[string]any{
					"kind":        "image",
					"media":       []map[string]any{{"staged_media_id": "sm_jpg"}},
					"schedule_at": tc.at,
				})
				in, err := tools.ParseIGPublishAt(raw, lookup, baseNow)
				if tc.wantErr {
					de, ok := errs.As(err)
					if !ok || de.Code != errs.CodeInvalidArgument {
						t.Fatalf("err = %v, want invalid_argument", err)
					}
					return
				}
				if err != nil {
					t.Fatalf("unexpected err: %v", err)
				}
				if in.ScheduleAt == nil {
					t.Fatalf("ScheduleAt = nil, want parsed timestamp")
				}
			})
		}
	})

	invalidCases := []struct {
		name string
		raw  string
	}{
		{"trial_params_on_image", `{"kind":"image","media":[{"staged_media_id":"sm_jpg"}],"trial_params":{"graduation_strategy":"MANUAL"}}`},
		{"trial_params_on_video", `{"kind":"video","media":[{"staged_media_id":"sm_vid_30s"}],"trial_params":{"graduation_strategy":"MANUAL"}}`},
		{"trial_params_bad_strategy", `{"kind":"reel","media":[{"staged_media_id":"sm_vid_30s"}],"trial_params":{"graduation_strategy":"AUTO"}}`},
		{"collaborators_on_story", `{"kind":"story","media":[{"staged_media_id":"sm_jpg"}],"collaborators":["alice"]}`},
		{"collaborators_max_4", `{"kind":"image","media":[{"staged_media_id":"sm_jpg"}],"collaborators":["a","b","c","d"]}`},
		{"collaborators_invalid_chars", `{"kind":"image","media":[{"staged_media_id":"sm_jpg"}],"collaborators":["bad handle!"]}`},
		{"user_tags_on_reel", `{"kind":"reel","media":[{"staged_media_id":"sm_vid_30s"}],"user_tags":[{"username":"alice","x":0.5,"y":0.5}]}`},
		{"user_tags_on_story", `{"kind":"story","media":[{"staged_media_id":"sm_jpg"}],"user_tags":[{"username":"alice","x":0.5,"y":0.5}]}`},
		{"user_tags_top_level_on_carousel", `{"kind":"carousel","media":[{"staged_media_id":"sm_jpg_00"},{"staged_media_id":"sm_jpg_01"}],"user_tags":[{"username":"alice","x":0.5,"y":0.5}]}`},
		{"user_tags_on_carousel_video_item", `{"kind":"carousel","media":[{"staged_media_id":"sm_jpg_00"},{"staged_media_id":"sm_vid_15s","user_tags":[{"username":"alice","x":0.5,"y":0.5}]}]}`},
		{"user_tags_x_out_of_range", `{"kind":"image","media":[{"staged_media_id":"sm_jpg"}],"user_tags":[{"username":"alice","x":1.1,"y":0.5}]}`},
		{"user_tags_y_negative", `{"kind":"image","media":[{"staged_media_id":"sm_jpg"}],"user_tags":[{"username":"alice","x":0.5,"y":-0.1}]}`},
		{"user_tags_missing_y", `{"kind":"image","media":[{"staged_media_id":"sm_jpg"}],"user_tags":[{"username":"alice","x":0.5}]}`},
		{"alt_text_on_carousel_video_item", `{"kind":"carousel","media":[{"staged_media_id":"sm_jpg_00"},{"staged_media_id":"sm_vid_15s","alt_text":"nope"}]}`},
		{"alt_text_on_story_item", `{"kind":"story","media":[{"staged_media_id":"sm_jpg","alt_text":"nope"}]}`},
		{"alt_text_exceeds_1000", fmt.Sprintf(`{"kind":"image","alt_text":%q,"media":[{"staged_media_id":"sm_jpg"}]}`, strings.Repeat("a", 1001))},
		{"carousel_alt_text_exceeds_1000", fmt.Sprintf(`{"kind":"carousel","media":[{"staged_media_id":"sm_jpg_00","alt_text":%q},{"staged_media_id":"sm_jpg_01"}]}`, strings.Repeat("a", 1001))},
		{"thumb_offset_negative", `{"kind":"reel","media":[{"staged_media_id":"sm_vid_30s"}],"thumb_offset":-1}`},
		{"thumb_offset_on_image", `{"kind":"image","media":[{"staged_media_id":"sm_jpg"}],"thumb_offset":0}`},
		{"thumb_offset_with_cover_media_id", `{"kind":"reel","media":[{"staged_media_id":"sm_vid_30s"}],"cover_media_id":"sm_jpg","thumb_offset":500}`},
		{"sponsors_without_paid_partnership", `{"kind":"image","media":[{"staged_media_id":"sm_jpg"}],"branded_content_sponsor_ids":["111"]}`},
		{"sponsors_max_3", `{"kind":"image","media":[{"staged_media_id":"sm_jpg"}],"is_paid_partnership":true,"branded_content_sponsor_ids":["1","2","3"]}`},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tools.ParseIGPublish(json.RawMessage(tc.raw), lookup)
			de, ok := errs.As(err)
			if !ok || de.Code != errs.CodeInvalidArgument {
				t.Fatalf("case %s: err = %v, want *errs.Error(invalid_argument)", tc.name, err)
			}
		})
	}

	t.Run("user_tags_max_20_ok_21_fail", func(t *testing.T) {
		makeTags := func(n int) []map[string]any {
			out := make([]map[string]any, n)
			for i := 0; i < n; i++ {
				out[i] = map[string]any{"username": fmt.Sprintf("user_%d", i), "x": 0.5, "y": 0.5}
			}
			return out
		}
		okRaw, _ := json.Marshal(map[string]any{
			"kind":      "image",
			"media":     []map[string]any{{"staged_media_id": "sm_jpg"}},
			"user_tags": makeTags(20),
		})
		if _, err := tools.ParseIGPublish(okRaw, lookup); err != nil {
			t.Fatalf("20 user_tags failed: %v", err)
		}
		badRaw, _ := json.Marshal(map[string]any{
			"kind":      "image",
			"media":     []map[string]any{{"staged_media_id": "sm_jpg"}},
			"user_tags": makeTags(21),
		})
		_, err := tools.ParseIGPublish(badRaw, lookup)
		de, ok := errs.As(err)
		if !ok || de.Code != errs.CodeInvalidArgument {
			t.Fatalf("21 user_tags err = %v, want invalid_argument", err)
		}
	})
}

func TestParseIGPublish_AudioConfigAndFirstComment(t *testing.T) {
	lookup := makeStubIGLookup()

	t.Run("reel_audio_config_and_first_comment_ok", func(t *testing.T) {
		raw := json.RawMessage(`{
			"kind":"reel",
			"caption":"new reel",
			"media":[{"staged_media_id":"sm_vid_30s"}],
			"audio_configuration":{"audio_id":"9988776655","audio_volume":80,"video_volume":20},
			"first_comment":"Drop a comment below!"
		}`)
		in, err := tools.ParseIGPublish(raw, lookup)
		if err != nil {
			t.Fatalf("ParseIGPublish(reel audio+comment): %v", err)
		}
		if in.AudioConfiguration == nil || in.AudioConfiguration.AudioID != "9988776655" {
			t.Fatalf("AudioConfiguration = %+v, want audio_id=9988776655", in.AudioConfiguration)
		}
		if in.AudioConfiguration.AudioVolume == nil || *in.AudioConfiguration.AudioVolume != 80 {
			t.Errorf("AudioVolume = %v, want 80", in.AudioConfiguration.AudioVolume)
		}
		if in.AudioConfiguration.VideoVolume == nil || *in.AudioConfiguration.VideoVolume != 20 {
			t.Errorf("VideoVolume = %v, want 20", in.AudioConfiguration.VideoVolume)
		}
		if in.FirstComment != "Drop a comment below!" {
			t.Errorf("FirstComment = %q", in.FirstComment)
		}
	})

	t.Run("first_comment_2200_runes_ok_2201_fail", func(t *testing.T) {
		okRaw, _ := json.Marshal(map[string]any{
			"kind":          "image",
			"media":         []map[string]any{{"staged_media_id": "sm_jpg"}},
			"first_comment": strings.Repeat("🔥", 2200),
		})
		if _, err := tools.ParseIGPublish(okRaw, lookup); err != nil {
			t.Fatalf("2200-rune first_comment failed: %v", err)
		}

		badRaw, _ := json.Marshal(map[string]any{
			"kind":          "image",
			"media":         []map[string]any{{"staged_media_id": "sm_jpg"}},
			"first_comment": strings.Repeat("🔥", 2201),
		})
		_, err := tools.ParseIGPublish(badRaw, lookup)
		de, ok := errs.As(err)
		if !ok || de.Code != errs.CodeInvalidArgument || de.Details["field"] != "first_comment" {
			t.Fatalf("2201-rune first_comment err = %v, want invalid_argument{field=first_comment}", err)
		}
	})

	invalidCases := []struct {
		name string
		raw  string
	}{
		{"audio_on_image", `{"kind":"image","media":[{"staged_media_id":"sm_jpg"}],"audio_configuration":{"audio_id":"123"}}`},
		{"audio_on_video", `{"kind":"video","media":[{"staged_media_id":"sm_vid_30s"}],"audio_configuration":{"audio_id":"123"}}`},
		{"audio_on_story", `{"kind":"story","media":[{"staged_media_id":"sm_vid_15s"}],"audio_configuration":{"audio_id":"123"}}`},
		{"audio_on_carousel", `{"kind":"carousel","media":[{"staged_media_id":"sm_jpg_00"},{"staged_media_id":"sm_jpg_01"}],"audio_configuration":{"audio_id":"123"}}`},
		{"audio_missing_id", `{"kind":"reel","media":[{"staged_media_id":"sm_vid_30s"}],"audio_configuration":{"audio_id":"  "}}`},
		{"audio_volume_negative", `{"kind":"reel","media":[{"staged_media_id":"sm_vid_30s"}],"audio_configuration":{"audio_id":"123","audio_volume":-1}}`},
		{"audio_volume_over_100", `{"kind":"reel","media":[{"staged_media_id":"sm_vid_30s"}],"audio_configuration":{"audio_id":"123","audio_volume":101}}`},
		{"video_volume_negative", `{"kind":"reel","media":[{"staged_media_id":"sm_vid_30s"}],"audio_configuration":{"audio_id":"123","video_volume":-1}}`},
		{"video_volume_over_100", `{"kind":"reel","media":[{"staged_media_id":"sm_vid_30s"}],"audio_configuration":{"audio_id":"123","video_volume":101}}`},
		{"first_comment_on_story", `{"kind":"story","media":[{"staged_media_id":"sm_jpg"}],"first_comment":"nope"}`},
		{"first_comment_blank", `{"kind":"image","media":[{"staged_media_id":"sm_jpg"}],"first_comment":"   "}`},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tools.ParseIGPublish(json.RawMessage(tc.raw), lookup)
			de, ok := errs.As(err)
			if !ok || de.Code != errs.CodeInvalidArgument {
				t.Fatalf("case %s: err = %v, want invalid_argument", tc.name, err)
			}
		})
	}
}

func TestParseIGSearchAudio(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		got, err := tools.ParseIGSearchAudio(nil)
		if err != nil {
			t.Fatalf("ParseIGSearchAudio(nil): %v", err)
		}
		if got.AudioType != "music" || got.Limit != 10 || got.SearchQuery != "" || got.Account != "" {
			t.Errorf("got = %+v", got)
		}
	})

	t.Run("explicit_original_sound", func(t *testing.T) {
		got, err := tools.ParseIGSearchAudio(map[string]any{
			"account":      " @creator ",
			"audio_type":   "ORIGINAL_SOUND",
			"search_query": " ambient ",
			"limit":        float64(25),
		})
		if err != nil {
			t.Fatalf("ParseIGSearchAudio: %v", err)
		}
		if got.Account != "@creator" || got.AudioType != "original_sound" || got.SearchQuery != "ambient" || got.Limit != 25 {
			t.Errorf("got = %+v", got)
		}
	})

	badCases := []struct {
		name string
		raw  map[string]any
	}{
		{"bad_audio_type", map[string]any{"audio_type": "sfx"}},
		{"limit_zero", map[string]any{"limit": 0}},
		{"limit_26", map[string]any{"limit": 26}},
		{"limit_float", map[string]any{"limit": 1.5}},
		{"unknown_field", map[string]any{"foo": "bar"}},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tools.ParseIGSearchAudio(tc.raw)
			de, ok := errs.As(err)
			if !ok || de.Code != errs.CodeInvalidArgument {
				t.Fatalf("case %s: err = %v, want invalid_argument", tc.name, err)
			}
		})
	}
}

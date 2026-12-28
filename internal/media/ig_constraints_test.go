package media

import (
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-16-06-2
// FR-112 AC1
func TestIGImageConstraint_JPEGOnly(t *testing.T) {
	testkit.NoNetwork(t)

	cases := []struct {
		name        string
		head        []byte
		contentType string
		wantErr     bool
	}{
		{
			name:        "jpeg_magic_bytes",
			head:        []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F'},
			contentType: "",
			wantErr:     false,
		},
		{
			name:        "jpeg_magic_with_content_type",
			head:        []byte{0xFF, 0xD8, 0xFF, 0xDB},
			contentType: "image/jpeg",
			wantErr:     false,
		},
		{
			name:        "png_magic_bytes_spoofed_jpeg_ct",
			head:        []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A},
			contentType: "image/jpeg",
			wantErr:     true,
		},
		{
			name:        "webp_magic_bytes",
			head:        []byte{'R', 'I', 'F', 'F', 0x24, 0x00, 0x00, 0x00, 'W', 'E', 'B', 'P'},
			contentType: "image/webp",
			wantErr:     true,
		},
		{
			name:        "gif_magic_bytes",
			head:        []byte("GIF89a\x01\x00\x01\x00"),
			contentType: "image/gif",
			wantErr:     true,
		},
		{
			name:        "truncated_head_bytes",
			head:        []byte{0xFF, 0xD8},
			contentType: "image/jpeg",
			wantErr:     true,
		},
		{
			name:        "prober_image_jpeg",
			head:        nil,
			contentType: "image/jpeg",
			wantErr:     false,
		},
		{
			name:        "prober_image_jpeg_with_param",
			head:        nil,
			contentType: "image/jpeg; charset=binary",
			wantErr:     false,
		},
		{
			name:        "prober_image_png",
			head:        nil,
			contentType: "image/png",
			wantErr:     true,
		},
		{
			name:        "prober_missing_content_type",
			head:        nil,
			contentType: "",
			wantErr:     true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckIGImage(tc.head, tc.contentType)
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("CheckIGImage(%s) = %v, want nil", tc.name, err)
				}
				return
			}
			de, ok := errs.As(err)
			if !ok {
				t.Fatalf("CheckIGImage(%s) = %v, want *errs.Error", tc.name, err)
			}
			if de.Code != errs.CodeMediaInvalid {
				t.Errorf("code = %q, want %q", de.Code, errs.CodeMediaInvalid)
			}
			if got := de.Details["reason"]; got != "jpeg_only" {
				t.Errorf("details.reason = %v, want %q", got, "jpeg_only")
			}
		})
	}
}

// T-16-07-2
// FR-112 AC1
func TestIGVideoConstraints_ByKind(t *testing.T) {
	testkit.NoNetwork(t)

	okProbe := func() VideoProbe {
		return VideoProbe{
			Container:  "mp4",
			VideoCodec: "h264",
			AudioCodec: "aac",
			Duration:   15 * time.Second,
			Size:       1024,
		}
	}

	cases := []struct {
		name       string
		kind       domain.IGKind
		role       IGRole
		probe      VideoProbe
		wantReason string
	}{
		{
			name:  "story_1s_ok",
			kind:  domain.IGKindStory,
			role:  IGRoleStory,
			probe: func() VideoProbe { p := okProbe(); p.Duration = 1 * time.Second; return p }(),
		},
		{
			name:       "story_0s_fail",
			kind:       domain.IGKindStory,
			role:       IGRoleStory,
			probe:      func() VideoProbe { p := okProbe(); p.Duration = 0; return p }(),
			wantReason: "duration",
		},
		{
			name:  "story_60s_ok",
			kind:  domain.IGKindStory,
			role:  IGRoleStory,
			probe: func() VideoProbe { p := okProbe(); p.Duration = 60 * time.Second; return p }(),
		},
		{
			name:       "story_61s_fail",
			kind:       domain.IGKindStory,
			role:       IGRoleStory,
			probe:      func() VideoProbe { p := okProbe(); p.Duration = 61 * time.Second; return p }(),
			wantReason: "duration",
		},
		{
			name:  "reel_3s_ok",
			kind:  domain.IGKindReel,
			role:  IGRoleSingle,
			probe: func() VideoProbe { p := okProbe(); p.Duration = 3 * time.Second; return p }(),
		},
		{
			name:       "reel_2s_fail",
			kind:       domain.IGKindReel,
			role:       IGRoleSingle,
			probe:      func() VideoProbe { p := okProbe(); p.Duration = 2 * time.Second; return p }(),
			wantReason: "duration",
		},
		{
			name:  "reel_15m_ok",
			kind:  domain.IGKindReel,
			role:  IGRoleSingle,
			probe: func() VideoProbe { p := okProbe(); p.Duration = 15 * time.Minute; return p }(),
		},
		{
			name:       "reel_15m1s_fail",
			kind:       domain.IGKindReel,
			role:       IGRoleSingle,
			probe:      func() VideoProbe { p := okProbe(); p.Duration = 15*time.Minute + time.Second; return p }(),
			wantReason: "duration",
		},
		{
			name:  "video_mov_hevc_ok",
			kind:  domain.IGKindVideo,
			role:  IGRoleSingle,
			probe: VideoProbe{Container: "MOV", VideoCodec: "HEVC", AudioCodec: "AAC", Duration: 30 * time.Second, Size: 2048},
		},
		{
			name:  "carousel_3s_ok",
			kind:  domain.IGKindCarousel,
			role:  IGRoleCarouselItem,
			probe: func() VideoProbe { p := okProbe(); p.Duration = 3 * time.Second; return p }(),
		},
		{
			name:       "carousel_2s_fail",
			kind:       domain.IGKindCarousel,
			role:       IGRoleCarouselItem,
			probe:      func() VideoProbe { p := okProbe(); p.Duration = 2 * time.Second; return p }(),
			wantReason: "duration",
		},
		{
			name:  "carousel_60s_ok",
			kind:  domain.IGKindCarousel,
			role:  IGRoleCarouselItem,
			probe: func() VideoProbe { p := okProbe(); p.Duration = 60 * time.Second; return p }(),
		},
		{
			name:       "carousel_61s_fail",
			kind:       domain.IGKindCarousel,
			role:       IGRoleCarouselItem,
			probe:      func() VideoProbe { p := okProbe(); p.Duration = 61 * time.Second; return p }(),
			wantReason: "duration",
		},
		{
			name:       "avi_container_fail",
			kind:       domain.IGKindReel,
			role:       IGRoleSingle,
			probe:      func() VideoProbe { p := okProbe(); p.Container = "avi"; return p }(),
			wantReason: "container",
		},
		{
			name:       "vp9_codec_fail",
			kind:       domain.IGKindReel,
			role:       IGRoleSingle,
			probe:      func() VideoProbe { p := okProbe(); p.VideoCodec = "vp9"; return p }(),
			wantReason: "codec",
		},
		{
			name:       "aac_missing_fail",
			kind:       domain.IGKindReel,
			role:       IGRoleSingle,
			probe:      func() VideoProbe { p := okProbe(); p.AudioCodec = ""; return p }(),
			wantReason: "codec",
		},
		{
			name:       "mp3_audio_fail",
			kind:       domain.IGKindReel,
			role:       IGRoleSingle,
			probe:      func() VideoProbe { p := okProbe(); p.AudioCodec = "mp3"; return p }(),
			wantReason: "codec",
		},
		{
			name:  "reel_1gib_ok",
			kind:  domain.IGKindReel,
			role:  IGRoleSingle,
			probe: func() VideoProbe { p := okProbe(); p.Size = MaxIGReelVideoBytes; return p }(),
		},
		{
			name:       "reel_1gib_plus_1_fail",
			kind:       domain.IGKindReel,
			role:       IGRoleSingle,
			probe:      func() VideoProbe { p := okProbe(); p.Size = MaxIGReelVideoBytes + 1; return p }(),
			wantReason: "size",
		},
		{
			name:  "story_100mib_ok",
			kind:  domain.IGKindStory,
			role:  IGRoleStory,
			probe: func() VideoProbe { p := okProbe(); p.Size = MaxIGStoryCarouselVideoBytes; return p }(),
		},
		{
			name:       "story_100mib_plus_1_fail",
			kind:       domain.IGKindStory,
			role:       IGRoleStory,
			probe:      func() VideoProbe { p := okProbe(); p.Size = MaxIGStoryCarouselVideoBytes + 1; return p }(),
			wantReason: "size",
		},
		{
			name:       "carousel_100mib_plus_1_fail",
			kind:       domain.IGKindCarousel,
			role:       IGRoleCarouselItem,
			probe:      func() VideoProbe { p := okProbe(); p.Size = MaxIGStoryCarouselVideoBytes + 1; return p }(),
			wantReason: "size",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckIGVideo(tc.kind, tc.role, tc.probe)
			if tc.wantReason == "" {
				if err != nil {
					t.Fatalf("CheckIGVideo(%s) = %v, want nil", tc.name, err)
				}
				return
			}
			de, ok := errs.As(err)
			if !ok {
				t.Fatalf("CheckIGVideo(%s) = %v, want *errs.Error", tc.name, err)
			}
			if de.Code != errs.CodeMediaInvalid {
				t.Errorf("code = %q, want %q", de.Code, errs.CodeMediaInvalid)
			}
			if got := de.Details["reason"]; got != tc.wantReason {
				t.Errorf("details.reason = %v, want %q", got, tc.wantReason)
			}
		})
	}
}

package tools

import (
	"encoding/json"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

func TestMediaPrepCatalog_Entries(t *testing.T) {
	entries := MediaPrepCatalog()
	if len(entries) != 2 {
		t.Fatalf("MediaPrepCatalog len = %d, want 2", len(entries))
	}
	for _, e := range entries {
		if e.Toolset != ToolsetMediaPrep {
			t.Errorf("%s toolset = %q, want %q", e.Name, e.Toolset, ToolsetMediaPrep)
		}
		if e.Class != ClassLocal {
			t.Errorf("%s class = %q, want %q", e.Name, e.Class, ClassLocal)
		}
	}
}

func TestParseMediaPrepareVideoArgs(t *testing.T) {
	tests := []struct {
		name       string
		raw        string
		remoteMode bool
		wantErr    bool
		wantTarget string
		wantAspect string
	}{
		{
			name:       "defaults for ig_reel",
			raw:        `{"path":"/tmp/clip.mov"}`,
			wantTarget: "ig_reel",
			wantAspect: "pad_blur",
		},
		{
			name:       "defaults for threads_video",
			raw:        `{"path":"/tmp/clip.mp4","target":"threads_video"}`,
			wantTarget: "threads_video",
			wantAspect: "preserve",
		},
		{
			name:       "explicit crop and fast_remux",
			raw:        `{"path":"/tmp/clip.mp4","target":"ig_story","aspect_mode":"crop","fast_remux":true,"auto_stage":true}`,
			wantTarget: "ig_story",
			wantAspect: "crop",
		},
		{
			name:       "remote mode hard block",
			raw:        `{"path":"/tmp/clip.mp4"}`,
			remoteMode: true,
			wantErr:    true,
		},
		{
			name:    "missing path",
			raw:     `{"target":"ig_reel"}`,
			wantErr: true,
		},
		{
			name:    "invalid target",
			raw:     `{"path":"/tmp/clip.mp4","target":"youtube_short"}`,
			wantErr: true,
		},
		{
			name:    "invalid aspect_mode",
			raw:     `{"path":"/tmp/clip.mp4","aspect_mode":"stretch"}`,
			wantErr: true,
		},
		{
			name:    "unknown field rejected",
			raw:     `{"path":"/tmp/clip.mp4","raw_ffmpeg_flags":"-f lavfi"}`,
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseMediaPrepareVideoArgs(json.RawMessage(tc.raw), tc.remoteMode)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				e, ok := errs.As(err)
				if !ok || e.Code != errs.CodeInvalidArgument {
					t.Fatalf("expected CodeInvalidArgument, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.Target != tc.wantTarget {
				t.Errorf("Target = %q, want %q", got.Target, tc.wantTarget)
			}
			if got.AspectMode != tc.wantAspect {
				t.Errorf("AspectMode = %q, want %q", got.AspectMode, tc.wantAspect)
			}
		})
	}
}

func TestParseMediaExtractCoverArgs(t *testing.T) {
	tests := []struct {
		name         string
		raw          string
		remoteMode   bool
		wantErr      bool
		wantStrategy string
		wantMaxW     int
	}{
		{
			name:         "defaults",
			raw:          `{"path":"/tmp/reel.mp4"}`,
			wantStrategy: "offset",
			wantMaxW:     1080,
		},
		{
			name:         "middle strategy with max_width",
			raw:          `{"path":"/tmp/reel.mp4","strategy":"middle","max_width":720}`,
			wantStrategy: "middle",
			wantMaxW:     720,
		},
		{
			name:       "remote mode hard block",
			raw:        `{"path":"/tmp/reel.mp4"}`,
			remoteMode: true,
			wantErr:    true,
		},
		{
			name:    "invalid strategy",
			raw:     `{"path":"/tmp/reel.mp4","strategy":"random"}`,
			wantErr: true,
		},
		{
			name:    "negative timestamp",
			raw:     `{"path":"/tmp/reel.mp4","timestamp_ms":-1}`,
			wantErr: true,
		},
		{
			name:    "max_width out of bounds",
			raw:     `{"path":"/tmp/reel.mp4","max_width":4096}`,
			wantErr: true,
		},
		{
			name:         "valid contact_sheet_count 4",
			raw:          `{"path":"/tmp/reel.mp4","contact_sheet_count":4}`,
			wantStrategy: "offset",
			wantMaxW:     1080,
		},
		{
			name:         "valid contact_sheet_count 6",
			raw:          `{"path":"/tmp/reel.mp4","contact_sheet_count":6,"output_path":"sheet.jpg"}`,
			wantStrategy: "offset",
			wantMaxW:     1080,
		},
		{
			name:    "contact_sheet_count below 4 rejected",
			raw:     `{"path":"/tmp/reel.mp4","contact_sheet_count":3}`,
			wantErr: true,
		},
		{
			name:    "contact_sheet_count above 6 rejected",
			raw:     `{"path":"/tmp/reel.mp4","contact_sheet_count":7}`,
			wantErr: true,
		},
		{
			name:    "contact_sheet_count mutually exclusive with auto_stage",
			raw:     `{"path":"/tmp/reel.mp4","contact_sheet_count":4,"auto_stage":true}`,
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseMediaExtractCoverArgs(json.RawMessage(tc.raw), tc.remoteMode)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				e, ok := errs.As(err)
				if !ok || e.Code != errs.CodeInvalidArgument {
					t.Fatalf("expected CodeInvalidArgument, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.Strategy != tc.wantStrategy {
				t.Errorf("Strategy = %q, want %q", got.Strategy, tc.wantStrategy)
			}
			if got.MaxWidth != tc.wantMaxW {
				t.Errorf("MaxWidth = %d, want %d", got.MaxWidth, tc.wantMaxW)
			}
		})
	}
}

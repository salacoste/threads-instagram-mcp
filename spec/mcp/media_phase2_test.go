package mcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/analytics/pdf"
	"github.com/salacoste/threads-instagram-mcp/internal/media/transcode"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

func TestMCP_Wave12_MediaPhase2_ContactSheet_BrandYAML_Typst_And_HWFallback(t *testing.T) {
	t.Run("contact_sheet_4_frames_and_mutual_exclusion_with_auto_stage", func(t *testing.T) {
		exportDir := t.TempDir()
		binDir := t.TempDir()
		fixtureJPG, err := filepath.Abs("../../testdata/fixtures/media/320x320.jpg")
		if err != nil {
			t.Fatalf("abs jpg fixture: %v", err)
		}
		fakeFFprobe := filepath.Join(binDir, "ffprobe")
		if err := os.WriteFile(fakeFFprobe, []byte(`#!/bin/sh
cat <<'EOF'
{
  "format": { "format_name": "mov,mp4", "duration": "8.000", "size": "12000", "bit_rate": "1500000" },
  "streams": [{ "codec_type": "video", "codec_name": "h264", "pix_fmt": "yuv420p", "width": 1080, "height": 1920, "avg_frame_rate": "30/1", "r_frame_rate": "30/1" }]
}
EOF
`), 0o700); err != nil {
			t.Fatalf("write fake ffprobe: %v", err)
		}
		fakeFFmpeg := filepath.Join(binDir, "ffmpeg")
		ffmpegScript := fmt.Sprintf(`#!/bin/sh
for arg in "$@"; do
  case "$arg" in
    -version) echo "ffmpeg version 7.1.0"; exit 0 ;;
    -encoders) echo " V..... libx264 H.264"; echo " A..... aac AAC"; exit 0 ;;
  esac
done
out=""
for arg in "$@"; do out="$arg"; done
cp %q "$out"
exit 0
`, fixtureJPG)
		if err := os.WriteFile(fakeFFmpeg, []byte(ffmpegScript), 0o700); err != nil {
			t.Fatalf("write fake ffmpeg: %v", err)
		}

		realCLI := transcode.NewTranscoder(transcode.Config{
			Mode:        "local",
			FFmpegPath:  fakeFFmpeg,
			FFprobePath: fakeFFprobe,
			WorkDir:     t.TempDir(),
		})
		ts := newServer(t,
			withWave2(),
			withMetafakeSeed("one-account"),
			withToolsets(tools.ToolsetMediaPrep, "ops"),
			withTranscoder(realCLI),
			withMediaKitDir(exportDir),
		)
		c := connect(t, ts, eraModern, tpStdio)

		// 1. Mutual exclusion: contact_sheet_count + auto_stage=true must be rejected.
		badRes := c.call("media_extract_cover", map[string]any{
			"path":                "../../testdata/fixtures/media/ok_h264_5s.mp4",
			"contact_sheet_count": 4,
			"auto_stage":          true,
		})
		if !badRes.IsError {
			t.Fatal("expected error when contact_sheet_count is combined with auto_stage=true")
		}
		if errObj, _ := structured(t, badRes)["error"].(map[string]any); errObj["kind"] != "invalid_argument" {
			t.Errorf("error.kind = %v, want invalid_argument", errObj["kind"])
		}

		// 2. Valid 4-frame contact sheet writes baseline JPEG into confined export dir.
		okRes := c.call("media_extract_cover", map[string]any{
			"path":                "../../testdata/fixtures/media/ok_h264_5s.mp4",
			"contact_sheet_count": 4,
			"output_path":         "sheet_4.jpg",
		})
		if okRes.IsError {
			t.Fatalf("media_extract_cover(contact_sheet_count=4) failed: %+v", okRes.StructuredContent)
		}
		out := structured(t, okRes)
		if out["phase"] != "COMPLETED" {
			t.Errorf("phase = %v, want COMPLETED", out["phase"])
		}
		if int(out["contact_sheet_count"].(float64)) != 4 {
			t.Errorf("contact_sheet_count = %v, want 4", out["contact_sheet_count"])
		}
		if int(out["columns"].(float64)) != 2 || int(out["rows"].(float64)) != 2 {
			t.Errorf("grid = %vx%v, want 2x2", out["columns"], out["rows"])
		}
		tiles, _ := out["tiles"].([]any)
		if len(tiles) != 4 {
			t.Errorf("tiles len = %d, want 4", len(tiles))
		}
		writtenPath, _ := out["output_path"].(string)
		rawJPG, err := os.ReadFile(writtenPath)
		if err != nil || !bytes.HasPrefix(rawJPG, []byte{0xFF, 0xD8, 0xFF}) {
			t.Fatalf("expected valid JPEG at %q: err=%v len=%d", writtenPath, err, len(rawJPG))
		}
	})

	t.Run("media_kit_yaml_defaults_and_remote_font_override_block", func(t *testing.T) {
		cfgDir := t.TempDir()
		yamlContent := `accent_hex: "#1E3A8A"
tagline: "Persisted Studio Tagline"
contact_email: "partners@example.com"
website_url: "https://studio.example.com"
page_size: "Letter"
rate_card:
  - deliverable: "IG Reel"
    price: "$2,500"
`
		if err := os.WriteFile(filepath.Join(cfgDir, pdf.MediaKitConfigFilename), []byte(yamlContent), 0o600); err != nil {
			t.Fatalf("write media-kit.yaml: %v", err)
		}

		// Local mode loads media-kit.yaml defaults and renders PDF successfully.
		tsLocal := newServer(t,
			withWave2(),
			withMetafakeSeed("one-account"),
			withToolsets("insights", "accounts", "ops"),
			withConfigDir(cfgDir),
		)
		tsLocal.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, tsLocal.clk.Now().Add(30*24*time.Hour), allThreadsScopes())
		cLocal := connect(t, tsLocal, eraModern, tpStdio)

		mkRes := cLocal.call("analytics_media_kit", map[string]any{
			"creator_name": "Example Creator",
			"format":       "pdf",
		})
		if mkRes.IsError {
			t.Fatalf("analytics_media_kit(format=pdf) with media-kit.yaml failed: %+v", mkRes.StructuredContent)
		}
		mkOut := structured(t, mkRes)
		uri, _ := mkOut["pdf_resource_uri"].(string)
		if !strings.HasPrefix(uri, "threads-instagram-mcp://media-kit/") {
			t.Fatalf("unexpected pdf_resource_uri %q", uri)
		}
		readRes, err := cLocal.cs.ReadResource(opCtx(t), &mcp.ReadResourceParams{URI: uri})
		if err != nil || len(readRes.Contents) == 0 || !bytes.HasPrefix(readRes.Contents[0].Blob, []byte("%PDF-")) {
			t.Fatalf("ReadResource(%s) did not return valid PDF: err=%v", uri, err)
		}

		// Remote mode hard-blocks brand.font_override_path.
		tsRemote := newServer(t,
			withWave2(),
			withMode("remote"),
			withPublicURL("https://mcp.example.test"),
			withMetafakeSeed("one-account"),
			withToolsets("insights", "accounts", "ops"),
		)
		tsRemote.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, tsRemote.clk.Now().Add(30*24*time.Hour), allThreadsScopes())
		cRemote := connect(t, tsRemote, eraModern, tpStdio)

		blocked := cRemote.call("analytics_media_kit", map[string]any{
			"creator_name": "Example Creator",
			"format":       "pdf",
			"brand": map[string]any{
				"font_override_path": "/etc/fonts/custom.ttf",
			},
		})
		if !blocked.IsError {
			t.Fatal("expected brand.font_override_path to be hard-blocked in remote mode")
		}
		if errObj, _ := structured(t, blocked)["error"].(map[string]any); errObj["kind"] != "invalid_argument" {
			t.Errorf("error.kind = %v, want invalid_argument", errObj["kind"])
		}
	})

	t.Run("typst_renderer_adversarial_json_containment", func(t *testing.T) {
		binDir := t.TempDir()
		captureDir := t.TempDir()
		fakeTypst := filepath.Join(binDir, "typst")
		script := fmt.Sprintf(`#!/bin/sh
set -e
cp template.typ %q/template.typ
cp data.json %q/data.json
cat <<'EOF' > out.pdf
%%PDF-1.7
1 0 obj << /Type /Page >> endobj
%%%%EOF
EOF
`, captureDir, captureDir)
		if err := os.WriteFile(fakeTypst, []byte(script), 0o700); err != nil {
			t.Fatalf("write fake typst: %v", err)
		}

		const adversarialPayload = `#read("/etc/passwd") #eval("1+1")`
		renderer := pdf.NewTypstRenderer(pdf.TypstConfig{
			TypstPath: fakeTypst,
			Mode:      "local",
			WorkDir:   t.TempDir(),
		})

		ts := newServer(t,
			withWave2(),
			withMetafakeSeed("one-account"),
			withToolsets("insights", "accounts", "ops"),
			withPDFRenderer(renderer),
		)
		ts.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, ts.clk.Now().Add(30*24*time.Hour), allThreadsScopes())
		c := connect(t, ts, eraModern, tpStdio)

		res := c.call("analytics_media_kit", map[string]any{
			"creator_name": adversarialPayload,
			"format":       "pdf",
			"brand": map[string]any{
				"tagline": adversarialPayload,
			},
		})
		if res.IsError {
			t.Fatalf("analytics_media_kit(typst) failed: %+v", res.StructuredContent)
		}

		tplBytes, err := os.ReadFile(filepath.Join(captureDir, "template.typ"))
		if err != nil {
			t.Fatalf("read captured template.typ: %v", err)
		}
		if bytes.Contains(tplBytes, []byte("/etc/passwd")) || bytes.Contains(tplBytes, []byte("#eval")) {
			t.Fatalf("adversarial payload leaked into template.typ!")
		}
		dataBytes, err := os.ReadFile(filepath.Join(captureDir, "data.json"))
		if err != nil {
			t.Fatalf("read captured data.json: %v", err)
		}
		var parsed map[string]any
		if err := json.Unmarshal(dataBytes, &parsed); err != nil {
			t.Fatalf("captured data.json invalid JSON: %v", err)
		}
		if !bytes.Contains(dataBytes, []byte("/etc/passwd")) {
			t.Fatalf("expected adversarial string safely JSON-encoded in data.json, got: %s", string(dataBytes))
		}
	})

	t.Run("hw_encoder_auto_fallback_to_libx264", func(t *testing.T) {
		binDir := t.TempDir()
		fixtureMP4, err := filepath.Abs("../../testdata/fixtures/media/ok_h264_5s.mp4")
		if err != nil {
			t.Fatalf("abs fixture: %v", err)
		}

		fakeFFprobe := filepath.Join(binDir, "ffprobe")
		ffprobeScript := `#!/bin/sh
cat <<'EOF'
{
  "format": {
    "format_name": "mov,mp4,m4a,3gp,3g2,mj2",
    "duration": "5.000",
    "size": "12000",
    "bit_rate": "1500000"
  },
  "streams": [
    {
      "codec_type": "video",
      "codec_name": "hevc",
      "profile": "Main",
      "pix_fmt": "yuv420p",
      "width": 1920,
      "height": 1080,
      "avg_frame_rate": "30/1",
      "r_frame_rate": "30/1"
    },
    {
      "codec_type": "audio",
      "codec_name": "aac",
      "sample_rate": "48000",
      "channels": 2
    }
  ]
}
EOF
`
		if err := os.WriteFile(fakeFFprobe, []byte(ffprobeScript), 0o700); err != nil {
			t.Fatalf("write fake ffprobe: %v", err)
		}

		fakeFFmpeg := filepath.Join(binDir, "ffmpeg")
		ffmpegScript := fmt.Sprintf(`#!/bin/sh
for arg in "$@"; do
  case "$arg" in
    -version)
      echo "ffmpeg version 7.1.0"
      exit 0
      ;;
    -encoders)
      echo " V..... libx264 libx264 H.264"
      echo " V..... h264_videotoolbox VideoToolbox H.264"
      echo " V..... h264_nvenc NVIDIA NVENC H.264"
      echo " A..... aac AAC"
      exit 0
      ;;
    h264_videotoolbox|h264_nvenc)
      echo "simulated hardware encoder failure" >&2
      exit 1
      ;;
  esac
done
# Extract final argument as output path and copy compliant MP4 fixture.
out=""
for arg in "$@"; do
  out="$arg"
done
cp %q "$out"
exit 0
`, fixtureMP4)
		if err := os.WriteFile(fakeFFmpeg, []byte(ffmpegScript), 0o700); err != nil {
			t.Fatalf("write fake ffmpeg: %v", err)
		}

		realCLI := transcode.NewTranscoder(transcode.Config{
			Mode:         "local",
			FFmpegPath:   fakeFFmpeg,
			FFprobePath:  fakeFFprobe,
			AllowHWAccel: true,
			WorkDir:      t.TempDir(),
		})
		ts := newServer(t,
			withWave2(),
			withNow(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)),
			withMetafakeSeed("one-account"),
			withToolsets(tools.ToolsetMediaPrep, "ops"),
			withTranscoder(realCLI),
			withFFmpegHWAccel("auto"),
		)
		c := connect(t, ts, eraModern, tpStdio)

		res := c.call("media_prepare_video", map[string]any{
			"path":   fixtureMP4,
			"target": "ig_reel",
		})
		if res.IsError {
			t.Fatalf("media_prepare_video HW fallback failed: %+v", res.StructuredContent)
		}
		out := structured(t, res)
		if out["encoder_used"] != "libx264" {
			t.Errorf("encoder_used = %v, want libx264", out["encoder_used"])
		}
		warnings, _ := out["warnings"].([]any)
		if len(warnings) == 0 {
			t.Errorf("expected non-fatal HW fallback warning, got none: %+v", out)
		}
		_ = context.Background()
	})
}

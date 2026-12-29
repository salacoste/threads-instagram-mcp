package mcp_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/media/transcode"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

type stubTranscoder struct {
	caps      transcode.Capabilities
	mp4Fixture string
	jpgFixture string
}

func (s *stubTranscoder) Capabilities(_ context.Context) transcode.Capabilities {
	return s.caps
}

func (s *stubTranscoder) Probe(_ context.Context, inputPath string) (transcode.ProbeInfo, error) {
	fi, err := os.Stat(inputPath)
	if err != nil {
		return transcode.ProbeInfo{}, err
	}
	return transcode.ProbeInfo{
		Source:        "ffprobe",
		Container:     "mov,mp4",
		VideoCodec:    "h264",
		AudioCodec:    "aac",
		Width:         1080,
		Height:        1920,
		DisplayWidth:  1080,
		DisplayHeight: 1920,
		FPS:           30,
		Duration:      5 * time.Second,
		SizeBytes:     fi.Size(),
		FastStart:     true,
	}, nil
}

func (s *stubTranscoder) NormalizeReels(_ context.Context, opts transcode.NormalizeOptions) (transcode.NormalizeResult, error) {
	raw, err := os.ReadFile(s.mp4Fixture)
	if err != nil {
		return transcode.NormalizeResult{}, err
	}
	tmpDir, err := os.MkdirTemp("", "spec-mp4-*")
	if err != nil {
		return transcode.NormalizeResult{}, err
	}
	outPath := filepath.Join(tmpDir, "prepared.mp4")
	if err := os.WriteFile(outPath, raw, 0o600); err != nil {
		_ = os.RemoveAll(tmpDir)
		return transcode.NormalizeResult{}, err
	}
	return transcode.NormalizeResult{
		OutputPath:  outPath,
		Action:      "transcoded",
		EncoderUsed: "libx264",
		SizeBytes:   int64(len(raw)),
		Elapsed:     42 * time.Millisecond,
		InputProbe:  transcode.ProbeInfo{Source: "ffprobe", VideoCodec: "hevc", DisplayWidth: 1920, DisplayHeight: 1080, Duration: 5 * time.Second},
		OutputProbe: transcode.ProbeInfo{Source: "ffprobe", VideoCodec: "h264", DisplayWidth: 1080, DisplayHeight: 1920, Duration: 5 * time.Second, FastStart: true},
		Cleanup:     func() error { return os.RemoveAll(tmpDir) },
	}, nil
}

func (s *stubTranscoder) ExtractCover(_ context.Context, opts transcode.CoverOptions) (transcode.CoverResult, error) {
	raw, err := os.ReadFile(s.jpgFixture)
	if err != nil {
		return transcode.CoverResult{}, err
	}
	tmpDir, err := os.MkdirTemp("", "spec-jpg-*")
	if err != nil {
		return transcode.CoverResult{}, err
	}
	outPath := filepath.Join(tmpDir, "cover.jpg")
	if err := os.WriteFile(outPath, raw, 0o600); err != nil {
		_ = os.RemoveAll(tmpDir)
		return transcode.CoverResult{}, err
	}
	return transcode.CoverResult{
		OutputPath:  outPath,
		Width:       640,
		Height:      480,
		SizeBytes:   int64(len(raw)),
		Quality:     2,
		TimestampMS: opts.Offset.Milliseconds(),
		Cleanup:     func() error { return os.RemoveAll(tmpDir) },
	}, nil
}

func TestMCP_Wave10_MediaPrep_ConvertToJPEG_And_MediaKitPDF(t *testing.T) {
	t.Run("default_startup_stays_27_and_excludes_media_prep", func(t *testing.T) {
		ts := newServer(t, withWave2(), withMetafakeSeed("one-account"))
		c := connect(t, ts, eraModern, tpStdio)
		names := c.listNames()
		if len(names) != 27 {
			t.Fatalf("default startup tools/list count = %d, want 27 (%v)", len(names), names)
		}
		if slices.Contains(names, "media_prepare_video") || slices.Contains(names, "media_extract_cover") {
			t.Fatalf("media.prep tools unexpectedly exposed in default startup: %v", names)
		}
		res := c.call("media_prepare_video", map[string]any{"path": "../../testdata/fixtures/media/ok_h264_5s.mp4", "dry_run": true})
		if !res.IsError {
			t.Fatal("media_prepare_video succeeded when media.prep toolset is disabled")
		}
		errObj, _ := structured(t, res)["error"].(map[string]any)
		if errObj["kind"] != "tool_disabled" {
			t.Errorf("error.kind = %v, want tool_disabled", errObj["kind"])
		}
	})

	t.Run("media_prepare_video_and_extract_cover_dry_run_noop_and_remote_block", func(t *testing.T) {
		exportDir := t.TempDir()
		tsNoop := newServer(t,
			withWave2(),
			withMetafakeSeed("one-account"),
			withToolsets("ops", "media", tools.ToolsetMediaPrep),
			withTranscoder(transcode.NewNoopTranscoder("not_found")),
			withMediaKitDir(exportDir),
		)
		cNoop := connect(t, tsNoop, eraModern, tpStdio)

		// server_diagnostics surfaces additive media_capabilities.
		diagRes := cNoop.call("server_diagnostics", map[string]any{})
		if diagRes.IsError {
			t.Fatalf("server_diagnostics error: %+v", diagRes.StructuredContent)
		}
		diag := structured(t, diagRes)
		mc, ok := diag["media_capabilities"].(map[string]any)
		if !ok {
			t.Fatalf("server_diagnostics missing media_capabilities: %+v", diag)
		}
		if mc["ffmpeg_available"] != false || mc["pdf_export"] != "builtin" {
			t.Errorf("unexpected media_capabilities: %+v", mc)
		}

		// dry_run succeeds with NoopTranscoder (BMFF fallback).
		dryVid := cNoop.call("media_prepare_video", map[string]any{
			"path":    "../../testdata/fixtures/media/ok_h264_5s.mp4",
			"target":  "ig_reel",
			"dry_run": true,
		})
		if dryVid.IsError {
			t.Fatalf("media_prepare_video dry_run failed: %+v", dryVid.StructuredContent)
		}
		dryVidBody := structured(t, dryVid)
		if dryVidBody["phase"] != "DRY_RUN" || dryVidBody["action"] != "validated_only" {
			t.Errorf("unexpected dry_run output: %+v", dryVidBody)
		}
		if hint, _ := dryVidBody["ffmpeg_command_hint"].(string); !strings.Contains(hint, "ffmpeg") {
			t.Errorf("missing ffmpeg_command_hint: %+v", dryVidBody)
		}

		// Live call with NoopTranscoder fails closed with unavailable.
		liveNoop := cNoop.call("media_prepare_video", map[string]any{
			"path": "../../testdata/fixtures/media/ok_h264_5s.mp4",
		})
		if !liveNoop.IsError {
			t.Fatal("expected unavailable error from NoopTranscoder")
		}
		if errObj, _ := structured(t, liveNoop)["error"].(map[string]any); errObj["kind"] != "unavailable" {
			t.Errorf("noop error.kind = %v, want unavailable", errObj["kind"])
		}

		// Cover dry_run succeeds with NoopTranscoder; live call fails closed.
		dryCov := cNoop.call("media_extract_cover", map[string]any{
			"path":         "../../testdata/fixtures/media/ok_h264_5s.mp4",
			"strategy":     "offset",
			"timestamp_ms": 1000,
			"dry_run":      true,
		})
		if dryCov.IsError || structured(t, dryCov)["phase"] != "DRY_RUN" {
			t.Fatalf("media_extract_cover dry_run failed: isError=%v body=%+v", dryCov.IsError, dryCov.StructuredContent)
		}
		liveCovNoop := cNoop.call("media_extract_cover", map[string]any{
			"path": "../../testdata/fixtures/media/ok_h264_5s.mp4",
		})
		if !liveCovNoop.IsError {
			t.Fatal("expected unavailable error from NoopTranscoder on extract_cover")
		}

		// Remote mode hard-blocks local paths before filesystem/subprocess execution (NFR-29-2).
		tsRemote := newServer(t,
			withWave2(),
			withMode("remote"),
			withPublicURL("https://mcp.example.test"),
			withToolsets("ops", "media", tools.ToolsetMediaPrep, tools.ToolsetInsights),
			withTranscoder(transcode.NewNoopTranscoder("remote_mode_disabled")),
		)
		cRemote := connect(t, tsRemote, eraModern, tpStdio)
		remRes := cRemote.call("media_prepare_video", map[string]any{
			"path":    "/etc/passwd",
			"dry_run": true,
		})
		if !remRes.IsError {
			t.Fatal("remote mode allowed local path in media_prepare_video")
		}
		if errObj, _ := structured(t, remRes)["error"].(map[string]any); errObj["kind"] != "invalid_argument" {
			t.Errorf("remote block error.kind = %v, want invalid_argument", errObj["kind"])
		}
		remDiag := structured(t, cRemote.call("server_diagnostics", map[string]any{}))
		if rmc, _ := remDiag["media_capabilities"].(map[string]any); rmc["disabled_reason"] != "remote_mode_disabled" {
			t.Errorf("remote media_capabilities = %+v, want disabled_reason=remote_mode_disabled", rmc)
		}
	})

	t.Run("media_prepare_video_extract_cover_and_stage_convert_to_jpeg", func(t *testing.T) {
		exportDir := t.TempDir()
		stub := &stubTranscoder{
			caps: transcode.Capabilities{
				Available:        true,
				FFmpegPath:       "/usr/bin/ffmpeg",
				FFprobePath:      "/usr/bin/ffprobe",
				FFmpegVersion:    "7.1",
				VideoEncoders:    []string{"libx264"},
				PreferredEncoder: "libx264",
				HasAAC:           true,
			},
			mp4Fixture: "../../testdata/fixtures/media/ok_h264_5s.mp4",
			jpgFixture: "../../testdata/fixtures/media/ok_640x480.jpg",
		}
		ts := newServer(t,
			withWave2(),
			withMetafakeSeed("one-account"),
			withToolsets("ops", "media", tools.ToolsetMediaPrep),
			withTranscoder(stub),
			withMediaKitDir(exportDir),
		)
		c := connect(t, ts, eraModern, tpStdio)

		// Live media_prepare_video with auto_stage + confined output_path.
		prepRes := c.call("media_prepare_video", map[string]any{
			"path":        "../../testdata/fixtures/media/ok_h264_5s.mp4",
			"target":      "ig_reel",
			"aspect_mode": "pad_blur",
			"output_path": "reels/normalized.mp4",
			"auto_stage":  true,
		})
		if prepRes.IsError {
			t.Fatalf("media_prepare_video failed: %+v", prepRes.StructuredContent)
		}
		prepBody := structured(t, prepRes)
		if prepBody["phase"] != "COMPLETED" || prepBody["staged_media_id"] == "" {
			t.Fatalf("unexpected media_prepare_video result: %+v", prepBody)
		}
		if _, err := os.Stat(filepath.Join(exportDir, "reels", "normalized.mp4")); err != nil {
			t.Fatalf("expected confined output MP4: %v", err)
		}

		// Live media_extract_cover with auto_stage + confined output_path.
		covRes := c.call("media_extract_cover", map[string]any{
			"path":         "../../testdata/fixtures/media/ok_h264_5s.mp4",
			"strategy":     "offset",
			"timestamp_ms": 1500,
			"output_path":  "covers/frame.jpg",
			"auto_stage":   true,
		})
		if covRes.IsError {
			t.Fatalf("media_extract_cover failed: %+v", covRes.StructuredContent)
		}
		covBody := structured(t, covRes)
		if covBody["phase"] != "COMPLETED" || covBody["staged_media_id"] == "" {
			t.Fatalf("unexpected media_extract_cover result: %+v", covBody)
		}
		if _, err := os.Stat(filepath.Join(exportDir, "covers", "frame.jpg")); err != nil {
			t.Fatalf("expected confined output cover JPEG: %v", err)
		}

		// Pure-Go PNG -> JPEG auto-conversion on media_stage(convert_to_jpeg=true).
		stageRes := c.call("media_stage", map[string]any{
			"path":            "../../testdata/fixtures/media/ok_1080x1350.png",
			"convert_to_jpeg": true,
		})
		if stageRes.IsError {
			t.Fatalf("media_stage(convert_to_jpeg=true) failed: %+v", stageRes.StructuredContent)
		}
		stageBody := structured(t, stageRes)
		if stageBody["content_type"] != "image/jpeg" {
			t.Errorf("content_type = %v, want image/jpeg", stageBody["content_type"])
		}
		if stageBody["converted_from"] != "image/png" {
			t.Errorf("converted_from = %v, want image/png", stageBody["converted_from"])
		}
	})

	t.Run("analytics_media_kit_pdf_and_binary_resource_read", func(t *testing.T) {
		exportDir := t.TempDir()
		activePrincipal := "principal_a"
		ts := newServer(t,
			withWave2(),
			withMetafakeSeed("one-account"),
			withToolsets("ops", "accounts", tools.ToolsetInsights),
			withMediaKitDir(exportDir),
			withPrincipalFunc(func(context.Context) string { return activePrincipal }),
		)
		ts.seedAccount(activePrincipal, metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, ts.clk.Now().Add(60*24*time.Hour), allThreadsScopes())

		c := connect(t, ts, eraModern, tpStdio)

		kitRes := c.call("analytics_media_kit", map[string]any{
			"creator_name": "Медиакит Studio",
			"format":       "pdf",
			"output_path":  "sponsor/deck-2026.pdf",
			"brand": map[string]any{
				"accent_hex":    "#1D4ED8",
				"tagline":       "Short-form tech & creator tutorials",
				"contact_email": "biz@example.com",
				"website_url":   "https://creator.example.com",
				"page_size":     "A4",
				"rate_card": []map[string]any{
					{"deliverable": "Dedicated Reel (9:16)", "price": "$2,500", "notes": "Includes 30-day usage"},
				},
			},
			"include_pdf_base64": true,
		})
		if kitRes.IsError {
			t.Fatalf("analytics_media_kit(format=pdf) failed: %+v", kitRes.StructuredContent)
		}
		body := structured(t, kitRes)
		uri, _ := body["pdf_resource_uri"].(string)
		if !strings.HasPrefix(uri, "threads-instagram-mcp://media-kit/") || !strings.HasSuffix(uri, ".pdf") {
			t.Fatalf("unexpected pdf_resource_uri = %q", uri)
		}
		if pages, _ := body["pdf_pages"].(float64); pages < 1 {
			t.Errorf("pdf_pages = %v, want >= 1", body["pdf_pages"])
		}
		if pdfBytes, _ := body["pdf_bytes"].(float64); pdfBytes <= 100 {
			t.Errorf("pdf_bytes = %v, want > 100", body["pdf_bytes"])
		}
		if sha, _ := body["pdf_sha256"].(string); len(sha) != 64 {
			t.Errorf("pdf_sha256 = %q, want 64 hex chars", sha)
		}
		if _, err := os.Stat(filepath.Join(exportDir, "sponsor", "deck-2026.pdf")); err != nil {
			t.Fatalf("confined exported PDF missing: %v", err)
		}

		// Read binary PDF blob via MCP resource template threads-instagram-mcp://media-kit/{id}.pdf.
		readRes, err := c.cs.ReadResource(opCtx(t), &mcp.ReadResourceParams{URI: uri})
		if err != nil {
			t.Fatalf("ReadResource(%s): %v", uri, err)
		}
		if len(readRes.Contents) != 1 {
			t.Fatalf("ReadResource contents len = %d, want 1", len(readRes.Contents))
		}
		item := readRes.Contents[0]
		if item.MIMEType != "application/pdf" {
			t.Errorf("resource MIMEType = %q, want application/pdf", item.MIMEType)
		}
		if !bytes.HasPrefix(item.Blob, []byte("%PDF-1.")) {
			t.Fatalf("resource Blob does not start with %%PDF-1. (len=%d)", len(item.Blob))
		}

		// Cross-principal read MUST fail (principal isolation).
		activePrincipal = "principal_b"
		if _, err := c.cs.ReadResource(opCtx(t), &mcp.ReadResourceParams{URI: uri}); err == nil {
			t.Fatal("principal_b was able to read principal_a's cached PDF resource")
		}
	})
}

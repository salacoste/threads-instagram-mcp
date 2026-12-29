package transcode

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

type fakeRunner struct {
	calls []runnerCall
	fn    func(ctx context.Context, bin string, args []string, onLine func(string)) ([]byte, []byte, error)
}

type runnerCall struct {
	bin  string
	args []string
}

func (f *fakeRunner) Run(ctx context.Context, bin string, args []string, onLine func(string)) ([]byte, []byte, error) {
	f.calls = append(f.calls, runnerCall{bin: bin, args: slices.Clone(args)})
	if f.fn != nil {
		return f.fn(ctx, bin, args, onLine)
	}
	return nil, nil, nil
}

func writeFakeExec(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("write fake exec %s: %v", name, err)
	}
	return p
}

func TestFFmpegCLI_Capabilities_PrecedenceAndAllowlist(t *testing.T) {
	binDir := t.TempDir()
	ffBin := writeFakeExec(t, binDir, "ffmpeg")
	fpBin := writeFakeExec(t, binDir, "ffprobe")

	fr := &fakeRunner{
		fn: func(_ context.Context, _ string, args []string, _ func(string)) ([]byte, []byte, error) {
			if slices.Contains(args, "-version") {
				return []byte("ffmpeg version n7.1.1 Copyright (c) 2000-2024\n"), nil, nil
			}
			if slices.Contains(args, "-encoders") {
				return []byte(`Encoders:
 V..... libx264              libx264 H.264 / AVC
 V..... h264_videotoolbox    VideoToolbox H.264 Encoder
 V..... libvpx               libvpx VP8 (not allowlisted)
 A..... aac                  AAC (Advanced Audio Coding)
 A..... libopus              libopus Opus
`), nil, nil
			}
			return nil, nil, nil
		},
	}

	cli := NewFFmpegCLI(Config{FFmpegPath: ffBin, AllowHWAccel: true})
	cli.runner = fr

	caps := cli.Capabilities(context.Background())
	if !caps.Available {
		t.Fatalf("expected Available=true, got %+v", caps)
	}
	if caps.FFmpegPath != ffBin || caps.FFprobePath != fpBin {
		t.Fatalf("paths = (%q, %q), want (%q, %q)", caps.FFmpegPath, caps.FFprobePath, ffBin, fpBin)
	}
	if caps.FFmpegVersion != "n7.1.1" {
		t.Fatalf("version = %q, want n7.1.1", caps.FFmpegVersion)
	}
	if !slices.Equal(caps.VideoEncoders, []string{"libx264", "h264_videotoolbox"}) {
		t.Fatalf("VideoEncoders = %v, want [libx264 h264_videotoolbox]", caps.VideoEncoders)
	}
	if !caps.HasAAC {
		t.Fatal("expected HasAAC=true")
	}
	if caps.PreferredEncoder != "h264_videotoolbox" {
		t.Fatalf("PreferredEncoder = %q, want h264_videotoolbox", caps.PreferredEncoder)
	}

	// Second call must hit sync.Once cache without invoking runner again.
	callsBefore := len(fr.calls)
	_ = cli.Capabilities(context.Background())
	if len(fr.calls) != callsBefore {
		t.Fatalf("expected sync.Once cache hit, got %d extra calls", len(fr.calls)-callsBefore)
	}
}

func TestFFmpegCLI_Capabilities_MissingAACUnavailable(t *testing.T) {
	binDir := t.TempDir()
	ffBin := writeFakeExec(t, binDir, "ffmpeg")
	_ = writeFakeExec(t, binDir, "ffprobe")

	fr := &fakeRunner{
		fn: func(_ context.Context, _ string, args []string, _ func(string)) ([]byte, []byte, error) {
			if slices.Contains(args, "-version") {
				return []byte("ffmpeg version 7.0\n"), nil, nil
			}
			return []byte(" V..... libx264 H.264\n"), nil, nil
		},
	}

	cli := NewFFmpegCLI(Config{FFmpegPath: ffBin})
	cli.runner = fr

	caps := cli.Capabilities(context.Background())
	if caps.Available {
		t.Fatalf("expected Available=false when AAC is missing, got %+v", caps)
	}
	if caps.DisabledReason != "missing_encoders" {
		t.Fatalf("DisabledReason = %q, want missing_encoders", caps.DisabledReason)
	}
}

func TestFFmpegCLI_Capabilities_RejectsRelativePath(t *testing.T) {
	cli := NewFFmpegCLI(Config{FFmpegPath: "./ffmpeg"})
	caps := cli.Capabilities(context.Background())
	if caps.Available || caps.DisabledReason != "not_found" {
		t.Fatalf("expected relative path rejected, got %+v", caps)
	}
}

func TestNewTranscoder_DisabledAndRemoteMode(t *testing.T) {
	tc1 := NewTranscoder(Config{FFmpegPath: "disabled"})
	c1 := tc1.Capabilities(context.Background())
	if c1.Available || c1.DisabledReason != "disabled_by_config" {
		t.Fatalf("disabled config = %+v", c1)
	}

	tc2 := NewTranscoder(Config{Mode: "remote"})
	c2 := tc2.Capabilities(context.Background())
	if c2.Available || c2.DisabledReason != "remote_mode_disabled" {
		t.Fatalf("remote mode = %+v", c2)
	}

	_, err := tc2.NormalizeReels(context.Background(), NormalizeOptions{InputPath: "/tmp/x.mp4"})
	e, ok := errs.As(err)
	if !ok || e.Code != errs.CodeUnavailable || e.Details["reason"] != "ffmpeg_unavailable" {
		t.Fatalf("expected CodeUnavailable(ffmpeg_unavailable), got %v", err)
	}
	if !strings.Contains(e.Hint, "ffmpeg") {
		t.Fatalf("expected install hint, got %q", e.Hint)
	}
}

func TestNoopTranscoder_ProbeBMFFFallback(t *testing.T) {
	mp4Path := filepath.Join(t.TempDir(), "sample.mp4")
	if err := os.WriteFile(mp4Path, buildMinimalMP4(true, true, 5), 0o600); err != nil {
		t.Fatalf("write sample mp4: %v", err)
	}

	noop := NewNoopTranscoder("not_found")
	info, err := noop.Probe(context.Background(), mp4Path)
	if err != nil {
		t.Fatalf("NoopTranscoder.Probe: %v", err)
	}
	if info.Source != "bmff_fallback" {
		t.Fatalf("Source = %q, want bmff_fallback", info.Source)
	}
	if info.Container != "mp4" || info.VideoCodec != "h264" || info.AudioCodec != "aac" {
		t.Fatalf("unexpected probe: %+v", info)
	}
	if !info.FastStart {
		t.Fatal("expected FastStart=true when moov precedes mdat")
	}
	if !info.HasEditList {
		t.Fatal("expected HasEditList=true when elst box is present")
	}
}

// buildMinimalMP4 constructs a valid ISO-BMFF MP4 byte slice accepted by media.Inspect
// with controllable faststart (moov before mdat) and optional elst box.
func buildMinimalMP4(fastStart, withElst bool, durationSec uint32) []byte {
	box := func(typ string, payload []byte) []byte {
		out := make([]byte, 8+len(payload))
		binary.BigEndian.PutUint32(out[0:4], uint32(len(out)))
		copy(out[4:8], typ)
		copy(out[8:], payload)
		return out
	}

	// ftyp: major="isom", minor=0, compat="mp42"
	ftypPayload := []byte("isom\x00\x00\x00\x00mp42")
	ftyp := box("ftyp", ftypPayload)

	// mvhd v0: version/flags(4) + create(4) + mod(4) + timescale(4) + duration(4) + ...
	mvhdPayload := make([]byte, 100)
	binary.BigEndian.PutUint32(mvhdPayload[12:16], 1000)
	binary.BigEndian.PutUint32(mvhdPayload[16:20], durationSec*1000)
	mvhd := box("mvhd", mvhdPayload)

	// Video tkhd v0: width=1080<<16 at [76:80], height=1920<<16 at [80:84]
	tkhdPayload := make([]byte, 84)
	binary.BigEndian.PutUint32(tkhdPayload[76:80], 1080<<16)
	binary.BigEndian.PutUint32(tkhdPayload[80:84], 1920<<16)
	tkhd := box("tkhd", tkhdPayload)

	// Video trak with avc1
	avc1 := box("avc1", make([]byte, 16))
	stsdVPayload := make([]byte, 8)
	binary.BigEndian.PutUint32(stsdVPayload[4:8], 1)
	stsdVPayload = append(stsdVPayload, avc1...)
	mdiaV := box("mdia", box("minf", box("stbl", box("stsd", stsdVPayload))))

	var trakVPayload []byte
	trakVPayload = append(trakVPayload, tkhd...)
	if withElst {
		elst := box("elst", make([]byte, 12))
		edts := box("edts", elst)
		trakVPayload = append(trakVPayload, edts...)
	}
	trakVPayload = append(trakVPayload, mdiaV...)
	trakV := box("trak", trakVPayload)

	// Audio trak with hdlr("soun") + mp4a
	hdlrA := make([]byte, 12)
	copy(hdlrA[8:12], "soun")
	mp4a := box("mp4a", make([]byte, 16))
	stsdAPayload := make([]byte, 8)
	binary.BigEndian.PutUint32(stsdAPayload[4:8], 1)
	stsdAPayload = append(stsdAPayload, mp4a...)
	mdiaAPayload := append(box("hdlr", hdlrA), box("minf", box("stbl", box("stsd", stsdAPayload)))...)
	trakA := box("trak", box("mdia", mdiaAPayload))

	var moovPayload []byte
	moovPayload = append(moovPayload, mvhd...)
	moovPayload = append(moovPayload, trakV...)
	moovPayload = append(moovPayload, trakA...)
	moov := box("moov", moovPayload)

	mdat := box("mdat", []byte{0x00, 0x01, 0x02, 0x03})

	var out []byte
	out = append(out, ftyp...)
	if fastStart {
		out = append(out, moov...)
		out = append(out, mdat...)
	} else {
		out = append(out, mdat...)
		out = append(out, moov...)
	}
	return out
}

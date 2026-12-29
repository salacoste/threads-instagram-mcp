package transcode

import (
	"context"
	"slices"
	"testing"
)

func TestDiagnosticsSummary_States(t *testing.T) {
	// Remote mode always reports remote_mode_disabled and builtin PDF.
	rem := DiagnosticsSummary(context.Background(), NewNoopTranscoder("not_found"), "remote")
	if rem.FFmpegAvailable || rem.DisabledReason != "remote_mode_disabled" || rem.PDFExport != "builtin" {
		t.Fatalf("unexpected remote diagnostics: %+v", rem)
	}

	// Nil transcoder reports not_found.
	nilInfo := DiagnosticsSummary(context.Background(), nil, "local")
	if nilInfo.FFmpegAvailable || nilInfo.DisabledReason != "not_found" || nilInfo.PDFExport != "builtin" {
		t.Fatalf("unexpected nil diagnostics: %+v", nilInfo)
	}

	// Available transcoder reports version and allowlisted encoders + aac.
	binDir := t.TempDir()
	ffBin := writeFakeExec(t, binDir, "ffmpeg")
	_ = writeFakeExec(t, binDir, "ffprobe")
	cli := NewFFmpegCLI(Config{FFmpegPath: ffBin})
	cli.runner = &fakeRunner{
		fn: func(_ context.Context, _ string, args []string, _ func(string)) ([]byte, []byte, error) {
			if slices.Contains(args, "-version") {
				return []byte("ffmpeg version 7.1\n"), nil, nil
			}
			return []byte(" V..... libx264 H.264\n A..... aac AAC\n"), nil, nil
		},
	}

	okInfo := DiagnosticsSummary(context.Background(), cli, "local")
	if !okInfo.FFmpegAvailable || !okInfo.FFprobeAvailable || okInfo.FFmpegVersion != "7.1" {
		t.Fatalf("unexpected available diagnostics: %+v", okInfo)
	}
	if !slices.Equal(okInfo.Encoders, []string{"libx264", "aac"}) {
		t.Fatalf("Encoders = %v, want [libx264 aac]", okInfo.Encoders)
	}
}

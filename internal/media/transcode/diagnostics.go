package transcode

import (
	"context"
	"strings"
)

// DiagnosticsInfo is the lightweight capability summary returned to server_diagnostics
// and doctor --check=media.
type DiagnosticsInfo struct {
	FFmpegAvailable  bool     `json:"ffmpeg_available"`
	FFprobeAvailable bool     `json:"ffprobe_available"`
	FFmpegVersion    string   `json:"ffmpeg_version,omitempty"`
	Encoders         []string `json:"encoders,omitempty"`
	PreferredEncoder string   `json:"preferred_encoder,omitempty"`
	DisabledReason   string   `json:"disabled_reason,omitempty"`
	PDFExport        string   `json:"pdf_export"`
}

// DiagnosticsSummary returns a safe, secret-free summary of transcoding and built-in PDF
// capabilities for server_diagnostics and doctor.
func DiagnosticsSummary(ctx context.Context, tc Transcoder, mode string) DiagnosticsInfo {
	if strings.EqualFold(strings.TrimSpace(mode), "remote") {
		return DiagnosticsInfo{
			FFmpegAvailable:  false,
			FFprobeAvailable: false,
			DisabledReason:   "remote_mode_disabled",
			PDFExport:        "builtin",
		}
	}
	if tc == nil {
		return DiagnosticsInfo{
			FFmpegAvailable:  false,
			FFprobeAvailable: false,
			DisabledReason:   "not_found",
			PDFExport:        "builtin",
		}
	}
	caps := tc.Capabilities(ctx)
	encs := make([]string, 0, len(caps.VideoEncoders)+1)
	encs = append(encs, caps.VideoEncoders...)
	if caps.HasAAC {
		encs = append(encs, "aac")
	}
	return DiagnosticsInfo{
		FFmpegAvailable:  caps.Available,
		FFprobeAvailable: caps.Available && caps.FFprobePath != "",
		FFmpegVersion:    caps.FFmpegVersion,
		Encoders:         encs,
		PreferredEncoder: caps.PreferredEncoder,
		DisabledReason:   caps.DisabledReason,
		PDFExport:        "builtin",
	}
}

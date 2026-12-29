package doctor_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/config"
	"github.com/salacoste/threads-instagram-mcp/internal/doctor"
	"github.com/salacoste/threads-instagram-mcp/internal/media/transcode"
)

var snakeCaseRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// T-15-04-6
// FR-101 AC1
func TestDoctorCodes_Golden(t *testing.T) {
	cat := doctor.Catalog()
	if len(cat) == 0 {
		t.Fatal("Catalog() must not be empty")
	}

	seen := make(map[string]struct{}, len(cat))
	for _, info := range cat {
		if !snakeCaseRe.MatchString(info.Code) {
			t.Errorf("code %q is not snake_case", info.Code)
		}
		if _, dup := seen[info.Code]; dup {
			t.Errorf("duplicate code %q in Catalog()", info.Code)
		}
		seen[info.Code] = struct{}{}
		if info.Check == "" {
			t.Errorf("code %q has empty Check", info.Code)
		}
		switch info.Severity {
		case doctor.StatusOK, doctor.StatusWarn, doctor.StatusFail, doctor.StatusSkip:
		default:
			t.Errorf("code %q has invalid severity %q", info.Code, info.Severity)
		}
		if info.FixTemplate == "" {
			t.Errorf("code %q has empty FixTemplate", info.Code)
		}
	}

	got := doctor.AllCodes()
	if !slices.IsSorted(got) {
		t.Fatalf("AllCodes() is not sorted: %v", got)
	}

	goldenPath := filepath.Join("..", "..", "spec", "testdata", "doctor_codes.golden.json")
	raw, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden %s: %v", goldenPath, err)
	}
	var want []string
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatalf("unmarshal golden %s: %v", goldenPath, err)
	}

	if !slices.Equal(got, want) {
		t.Fatalf("AllCodes() mismatch with %s:\ngot:  %v\nwant: %v", goldenPath, got, want)
	}
}

type fakeTranscoder struct {
	caps transcode.Capabilities
}

func (f fakeTranscoder) Capabilities(_ context.Context) transcode.Capabilities { return f.caps }
func (f fakeTranscoder) Probe(_ context.Context, _ string) (transcode.ProbeInfo, error) {
	return transcode.ProbeInfo{}, nil
}
func (f fakeTranscoder) NormalizeReels(_ context.Context, _ transcode.NormalizeOptions) (transcode.NormalizeResult, error) {
	return transcode.NormalizeResult{}, nil
}
func (f fakeTranscoder) ExtractCover(_ context.Context, _ transcode.CoverOptions) (transcode.CoverResult, error) {
	return transcode.CoverResult{}, nil
}

func TestDoctorMedia_FFmpegCapabilities(t *testing.T) {
	ctx := context.Background()

	t.Run("available", func(t *testing.T) {
		r := doctor.New(doctor.Deps{
			Config: config.Config{Mode: "local", LogLevel: "info"},
			Transcoder: fakeTranscoder{caps: transcode.Capabilities{
				Available:        true,
				FFmpegPath:       "/usr/bin/ffmpeg",
				FFprobePath:      "/usr/bin/ffprobe",
				FFmpegVersion:    "7.1",
				VideoEncoders:    []string{"libx264"},
				PreferredEncoder: "libx264",
				HasAAC:           true,
			}},
		})
		rep := r.Run(ctx, "media")
		if !rep.OK || rep.HasWarnings || rep.ExitCode() != 0 {
			t.Fatalf("expected OK without warnings, got %+v", rep)
		}
		found := false
		for _, c := range rep.Checks {
			if c.Code == doctor.CodeMediaFFmpegOK && c.Status == doctor.StatusOK {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected %s check in %+v", doctor.CodeMediaFFmpegOK, rep.Checks)
		}
	})

	t.Run("missing-non-fatal-warn", func(t *testing.T) {
		r := doctor.New(doctor.Deps{
			Config:     config.Config{Mode: "local", LogLevel: "info"},
			Transcoder: transcode.NewNoopTranscoder("not_found"),
		})
		rep := r.Run(ctx, "media")
		if !rep.OK || !rep.HasWarnings || rep.ExitCode() != 0 {
			t.Fatalf("expected non-fatal warning exit 0, got OK=%v HasWarnings=%v exit=%d checks=%+v", rep.OK, rep.HasWarnings, rep.ExitCode(), rep.Checks)
		}
		found := false
		for _, c := range rep.Checks {
			if c.Code == doctor.CodeMediaFFmpegMissing && c.Status == doctor.StatusWarn {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected %s warn check in %+v", doctor.CodeMediaFFmpegMissing, rep.Checks)
		}
	})
}

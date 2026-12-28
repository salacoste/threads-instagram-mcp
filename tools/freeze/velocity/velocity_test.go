package velocity_test

import (
	"bytes"
	"encoding/json"
	"math"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/tools/freeze/velocity"
)

func runVelocity(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := velocity.Run(args, strings.NewReader(""), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// T-01-12-1
// NFR-PROC-10
func TestVelocity_ComputesMetricsFromRunLogs(t *testing.T) {
	t.Run("three_runs", func(t *testing.T) {
		code, stdout, stderr := runVelocity(t, "--runs", filepath.Join("testdata", "three_runs"))
		if code != 0 {
			t.Fatalf("exit code = %d, want 0\nstdout: %s\nstderr: %s", code, stdout, stderr)
		}
		if stderr != "" {
			t.Fatalf("unexpected stderr: %q", stderr)
		}
		if !strings.Contains(stdout, `"never_green":[]`) {
			t.Fatalf("expected non-null empty never_green array in JSON, got:\n%s", stdout)
		}
		var rep velocity.Report
		if err := json.Unmarshal([]byte(stdout), &rep); err != nil {
			t.Fatalf("unmarshal stdout: %v\nstdout: %s", err, stdout)
		}
		if rep.Tests != 10 {
			t.Errorf("tests = %d, want 10", rep.Tests)
		}
		if rep.Iterations != 3 {
			t.Errorf("iterations = %d, want 3", rep.Iterations)
		}
		if rep.FirstTryGreen != 6 {
			t.Errorf("first_try_green = %d, want 6", rep.FirstTryGreen)
		}
		if math.Abs(rep.FirstTryRatio-0.6) > 1e-9 {
			t.Errorf("first_try_ratio = %v, want 0.6", rep.FirstTryRatio)
		}
		if len(rep.NeverGreen) != 0 {
			t.Errorf("never_green = %v, want empty", rep.NeverGreen)
		}
		if rep.WallRedToGreenS == nil || math.Abs(*rep.WallRedToGreenS-135.5) > 1e-9 {
			t.Errorf("wall_red_to_green_s = %v, want 135.5", rep.WallRedToGreenS)
		}
	})

	t.Run("never_green", func(t *testing.T) {
		code, stdout, stderr := runVelocity(t, "--runs", filepath.Join("testdata", "never_green"))
		if code != 1 {
			t.Fatalf("exit code = %d, want 1\nstdout: %s\nstderr: %s", code, stdout, stderr)
		}
		if stderr != "" {
			t.Fatalf("unexpected stderr: %q", stderr)
		}
		if !strings.Contains(stdout, `"wall_red_to_green_s":null`) {
			t.Fatalf("expected null wall_red_to_green_s in JSON, got:\n%s", stdout)
		}
		var rep velocity.Report
		if err := json.Unmarshal([]byte(stdout), &rep); err != nil {
			t.Fatalf("unmarshal stdout: %v\nstdout: %s", err, stdout)
		}
		if rep.Tests != 3 {
			t.Errorf("tests = %d, want 3", rep.Tests)
		}
		if rep.Iterations != 2 {
			t.Errorf("iterations = %d, want 2", rep.Iterations)
		}
		if rep.FirstTryGreen != 1 {
			t.Errorf("first_try_green = %d, want 1", rep.FirstTryGreen)
		}
		if rep.WallRedToGreenS != nil {
			t.Errorf("wall_red_to_green_s = %v, want nil", *rep.WallRedToGreenS)
		}
		if want := []string{"TestNeverPasses"}; !reflect.DeepEqual(rep.NeverGreen, want) {
			t.Errorf("never_green = %v, want %v", rep.NeverGreen, want)
		}
	})
}

// T-01-12-2
// NFR-PROC-10
func TestVelocity_NoRuns_Exit2(t *testing.T) {
	cases := []struct {
		name string
		dir  string
	}{
		{"empty_dir", t.TempDir()},
		{"missing_dir", filepath.Join(t.TempDir(), "does-not-exist")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runVelocity(t, "--runs", tc.dir)
			if code != 2 {
				t.Fatalf("exit code = %d, want 2\nstdout: %s\nstderr: %s", code, stdout, stderr)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, "no runs found") {
				t.Fatalf("stderr = %q, want substring %q", stderr, "no runs found")
			}
		})
	}
}

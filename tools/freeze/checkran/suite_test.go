package checkran_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/tools/freeze/checkran"
)

// T-18-01-4
// FR-120 AC1
func TestCheckRan_PgSuiteMatchesBaseline(t *testing.T) {
	baseline := filepath.Join("testdata", "sqlite_run.json")

	t.Run("missing", func(t *testing.T) {
		in, err := os.ReadFile(filepath.Join("testdata", "pg_run_missing.json"))
		if err != nil {
			t.Fatal(err)
		}
		var out, errb bytes.Buffer
		code := checkran.Run([]string{"--suite", "pg", "--baseline", baseline}, bytes.NewReader(in), &out, &errb)
		if code == 0 {
			t.Fatalf("exit code = 0, want non-zero when baseline test is missing\nstdout: %q\nstderr: %q", out.String(), errb.String())
		}
		if !strings.Contains(out.String(), "TestB") {
			t.Fatalf("stdout = %q, want missing test TestB named", out.String())
		}
	})

	t.Run("ok", func(t *testing.T) {
		in, err := os.ReadFile(filepath.Join("testdata", "pg_run_ok.json"))
		if err != nil {
			t.Fatal(err)
		}
		var out, errb bytes.Buffer
		code := checkran.Run([]string{"--suite", "pg", "--baseline", baseline}, bytes.NewReader(in), &out, &errb)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0\nstdout: %q\nstderr: %q", code, out.String(), errb.String())
		}
		if out.String() != "" {
			t.Fatalf("stdout = %q, want empty", out.String())
		}
	})

	t.Run("skipped-and-failed", func(t *testing.T) {
		stream := strings.Join([]string{
			`{"Time":"2026-12-01T00:00:00Z","Action":"start","Package":"example.com/m/internal/ops"}`,
			`{"Time":"2026-12-01T00:00:00Z","Action":"run","Package":"example.com/m/internal/ops","Test":"TestA"}`,
			`{"Time":"2026-12-01T00:00:00Z","Action":"skip","Package":"example.com/m/internal/ops","Test":"TestA","Elapsed":0}`,
			`{"Time":"2026-12-01T00:00:00Z","Action":"run","Package":"example.com/m/internal/ops","Test":"TestB"}`,
			`{"Time":"2026-12-01T00:00:00Z","Action":"fail","Package":"example.com/m/internal/ops","Test":"TestB","Elapsed":0}`,
			`{"Time":"2026-12-01T00:00:00Z","Action":"fail","Package":"example.com/m/internal/ops","Elapsed":0}`,
		}, "\n")
		var out, errb bytes.Buffer
		code := checkran.Run([]string{"--suite", "pg", "--baseline", baseline}, strings.NewReader(stream), &out, &errb)
		wantLines(t, code, out.String(), errb.String(),
			"SKIP example.com/m/internal/ops TestA",
			"FAIL example.com/m/internal/ops TestB",
		)
	})
}

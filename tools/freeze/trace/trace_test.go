package trace_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/tools/freeze/trace"
)

// run executes `freeze trace --wave 1 --repo testdata/<fixture>`. The fixture is a small repo with
// spec/trace/wave-1.txt, spec/FROZEN.lock (file list only; trace does not check hashes) and the
// frozen _test.go files the lock names.
func run(t *testing.T, fixture string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	args := []string{"--wave", "1", "--repo", filepath.Join("testdata", fixture)}
	code = trace.Run(args, strings.NewReader(""), &out, &errb)
	return code, out.String(), errb.String()
}

func hasLine(stdout, line string) bool {
	for _, l := range strings.Split(stdout, "\n") {
		if l == line {
			return true
		}
	}
	return false
}

// T-01-04-11
// NFR-PROC-6
func TestTrace_ReportsUncoveredUntaggedMalformed(t *testing.T) {
	// Wave file: FR-001 AC1, FR-001 AC2. Test files tag only FR-001 AC1; TestUntagged has no
	// `// T-` line; TestMalformed carries `// FR-01 AC1` on line 12 of a_test.go.
	code, stdout, stderr := run(t, "gaps")
	if code != 1 {
		t.Fatalf("exit code = %d, want 1\nstdout: %q\nstderr: %q", code, stdout, stderr)
	}
	for _, want := range []string{
		"UNCOVERED FR-001 AC2",
		"UNTAGGED internal/ops/a_test.go:TestUntagged",
		"MALFORMED internal/ops/a_test.go:12",
	} {
		if !hasLine(stdout, want) {
			t.Errorf("stdout has no line %q:\n%s", want, stdout)
		}
	}
	if hasLine(stdout, "UNCOVERED FR-001 AC1") {
		t.Errorf("FR-001 AC1 is covered by T-01-01-1 but was reported UNCOVERED:\n%s", stdout)
	}
}

// T-01-04-12
// NFR-PROC-6
func TestTrace_MatrixGolden(t *testing.T) {
	golden, err := os.ReadFile(filepath.Join("testdata", "trace.golden.txt"))
	if err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := run(t, "full")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout: %q\nstderr: %q", code, stdout, stderr)
	}
	if stdout != string(golden) {
		t.Fatalf("stdout differs from testdata/trace.golden.txt\n--- got ---\n%s\n--- want ---\n%s", stdout, golden)
	}
}

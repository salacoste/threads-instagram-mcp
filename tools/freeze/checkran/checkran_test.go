package checkran_test

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/tools/freeze/checkran"
)

// run builds a throwaway repo (go.mod for module example.com/m, plus spec/FROZEN.lock copied from
// testdata/lock-abx) and runs `freeze check-ran --lock <repo>/spec/FROZEN.lock` with the given
// go test -json stream on stdin. The module path is read from the go.mod next to the lock's repo.
func run(t *testing.T, stream string) (code int, stdout, stderr string) {
	t.Helper()
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.com/m\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lock, err := os.ReadFile(filepath.Join("testdata", "lock-abx"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, "spec"), 0o755); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(repo, "spec", "FROZEN.lock")
	if err := os.WriteFile(lockPath, lock, 0o644); err != nil {
		t.Fatal(err)
	}
	in, err := os.ReadFile(filepath.Join("testdata", stream))
	if err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	code = checkran.Run([]string{"--lock", lockPath}, bytes.NewReader(in), &out, &errb)
	return code, out.String(), errb.String()
}

// lines returns the non-empty lines of s, sorted.
func lines(s string) []string {
	var l []string
	for _, x := range strings.Split(s, "\n") {
		if x != "" {
			l = append(l, x)
		}
	}
	sort.Strings(l)
	return l
}

func wantLines(t *testing.T, code int, stdout, stderr string, want ...string) {
	t.Helper()
	if code != 1 {
		t.Fatalf("exit code = %d, want 1\nstdout: %q\nstderr: %q", code, stdout, stderr)
	}
	sort.Strings(want)
	got := lines(stdout)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("stdout lines =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// T-01-03-1
// FR-006 AC2
func TestCheckRan_AllLockedPass(t *testing.T) {
	code, stdout, stderr := run(t, "all-pass.jsonl")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout: %q\nstderr: %q", code, stdout, stderr)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
}

// T-01-03-2
// FR-006 AC2
func TestCheckRan_SkippedSubtestFails(t *testing.T) {
	code, stdout, stderr := run(t, "skip-subtest.jsonl")
	wantLines(t, code, stdout, stderr, "SKIP internal/ops TestB/x")
}

// T-01-03-3
// FR-006 AC2
func TestCheckRan_MissingFailedNoRun(t *testing.T) {
	cases := []struct {
		name   string
		stream string
		want   string
	}{
		{"missing", "missing.jsonl", "MISSING internal/ops TestA"},
		{"failed", "failed.jsonl", "FAIL internal/ops TestA"},
		{"pass-without-run", "pass-without-run.jsonl", "NORUN internal/ops TestA"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := run(t, tc.stream)
			wantLines(t, code, stdout, stderr, tc.want)
		})
	}
}

// T-01-03-4
// FR-006 AC2
func TestCheckRan_BuildFailureReportsPackage(t *testing.T) {
	code, stdout, stderr := run(t, "build-fail.jsonl")
	wantLines(t, code, stdout, stderr,
		"BUILD internal/ops",
		"MISSING internal/ops TestA",
		"MISSING internal/ops TestB",
		"MISSING internal/ops TestB/x",
	)
}

// T-01-03-5
// FR-006 AC2
func TestCheckRan_UnlockedTestsIgnored(t *testing.T) {
	// The stream also has TestExtra (pass) and TestOther (fail, which fails the package).
	// Neither is in the lock, so they must not change the result.
	code, stdout, stderr := run(t, "extra-tests.jsonl")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout: %q\nstderr: %q", code, stdout, stderr)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
}

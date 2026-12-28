package expectred_test

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/tools/freeze/expectred"
)

// run builds a throwaway repo (go.mod for module example.com/m, plus spec/FROZEN.lock copied from
// testdata/new.lock) and runs
//
//	freeze expect-red --base-lock testdata/base.lock --new-lock <repo>/spec/FROZEN.lock --exempt <exempt>
//
// with the skeleton's go test -json stream on stdin. exempt is a file name in testdata, or "" for an
// empty exempt file.
func run(t *testing.T, stream, exempt string) (code int, stdout, stderr string) {
	t.Helper()
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.com/m\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	newLock, err := os.ReadFile(filepath.Join("testdata", "new.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, "spec"), 0o755); err != nil {
		t.Fatal(err)
	}
	newPath := filepath.Join(repo, "spec", "FROZEN.lock")
	if err := os.WriteFile(newPath, newLock, 0o644); err != nil {
		t.Fatal(err)
	}
	exemptPath := filepath.Join(repo, "expect-red.exempt")
	exemptBody := "# empty\n"
	if exempt != "" {
		b, err := os.ReadFile(filepath.Join("testdata", exempt))
		if err != nil {
			t.Fatal(err)
		}
		exemptBody = string(b)
	}
	if err := os.WriteFile(exemptPath, []byte(exemptBody), 0o644); err != nil {
		t.Fatal(err)
	}
	in, err := os.ReadFile(filepath.Join("testdata", stream))
	if err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	args := []string{
		"--base-lock", filepath.Join("testdata", "base.lock"),
		"--new-lock", newPath,
		"--exempt", exemptPath,
	}
	code = expectred.Run(args, bytes.NewReader(in), &out, &errb)
	return code, out.String(), errb.String()
}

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

func wantFailure(t *testing.T, code int, stdout, stderr string, want ...string) {
	t.Helper()
	if code != 1 {
		t.Fatalf("exit code = %d, want 1\nstdout: %q\nstderr: %q", code, stdout, stderr)
	}
	sort.Strings(want)
	if got := lines(stdout); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("stdout lines =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// T-01-03-6
// FR-006 AC3
func TestExpectRed_AllNewTestsRed(t *testing.T) {
	// base-lock {A}, new-lock {A, N1, N2}. On the skeleton A passes (it is not new),
	// N1 fails and N2 panics (which the stream reports as fail).
	code, stdout, stderr := run(t, "skeleton-red.jsonl", "")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout: %q\nstderr: %q", code, stdout, stderr)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
}

// T-01-03-7
// FR-006 AC3
func TestExpectRed_GreenSkipMissingFail(t *testing.T) {
	cases := []struct {
		name   string
		stream string
		want   string
	}{
		{"green", "skeleton-n2-green.jsonl", "GREEN-ON-SKELETON internal/ops TestN2"},
		{"skip", "skeleton-n2-skip.jsonl", "SKIP internal/ops TestN2"},
		{"missing", "skeleton-n2-missing.jsonl", "MISSING internal/ops TestN2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := run(t, tc.stream, "")
			wantFailure(t, code, stdout, stderr, tc.want)
		})
	}
}

// T-01-03-8
// FR-006 AC3
func TestExpectRed_ExemptList(t *testing.T) {
	t.Run("exempt-honoured", func(t *testing.T) {
		// N2 passes on the skeleton, but `internal/ops TestN2 # import-graph rule` is exempt.
		code, stdout, stderr := run(t, "skeleton-n2-green.jsonl", "exempt-n2")
		if code != 0 {
			t.Fatalf("exit code = %d, want 0\nstdout: %q\nstderr: %q", code, stdout, stderr)
		}
		if stdout != "" {
			t.Fatalf("stdout = %q, want empty", stdout)
		}
	})
	t.Run("exempt-unknown", func(t *testing.T) {
		// TestA is in base-lock, so it is not a new test and cannot be exempt.
		code, stdout, stderr := run(t, "skeleton-red.jsonl", "exempt-not-new")
		wantFailure(t, code, stdout, stderr, "EXEMPT-UNKNOWN internal/ops TestA")
	})
}

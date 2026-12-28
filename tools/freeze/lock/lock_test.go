package lock_test

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/tools/freeze/lock"
)

// copyRepo copies testdata/repo into a fresh temp dir and returns it.
func copyRepo(t *testing.T) string {
	t.Helper()
	src := filepath.Join("testdata", "repo")
	dst := t.TempDir()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	return dst
}

// runLock runs `freeze lock --wave 0 --repo dir` and returns the lock it wrote.
func runLock(t *testing.T, dir string) []byte {
	t.Helper()
	var out, errb bytes.Buffer
	code := lock.Run([]string{"--wave", "0", "--repo", dir}, strings.NewReader(""), &out, &errb)
	if code != 0 {
		t.Fatalf("freeze lock exit code = %d, want 0\nstdout: %q\nstderr: %q", code, out.String(), errb.String())
	}
	b, err := os.ReadFile(filepath.Join(dir, "spec", "FROZEN.lock"))
	if err != nil {
		t.Fatalf("freeze lock did not write spec/FROZEN.lock: %v", err)
	}
	return b
}

// T-01-02-6
// FR-006 AC1
func TestLock_ExtractsTestNamesFromAST(t *testing.T) {
	got := string(runLock(t, copyRepo(t)))

	// Exactly one tests: line for the fixture package. It lists Test*, Fuzz* and literal t.Run
	// names, and nothing else: no helper, no Example, no non-literal t.Run, no testdata package,
	// no test file outside the frozen globs.
	const want = "tests:\n  internal/pkg: FuzzC, TestA, TestB, TestB/x\napisnap:\n"
	if !strings.Contains(got, want) {
		t.Fatalf("lock has no `tests:` section equal to\n%s\n--- got ---\n%s", want, got)
	}
	for _, banned := range []string{"helper", "ExampleThing", "dynamic", "TestInTestdata", "TestNotFrozen", "cmd/x"} {
		if strings.Contains(got, banned) {
			t.Errorf("lock mentions %q, which must not be listed:\n%s", banned, got)
		}
	}
}

// T-01-02-7
// FR-006 AC1
func TestLock_DeterministicSortedOutput(t *testing.T) {
	golden, err := os.ReadFile(filepath.Join("testdata", "FROZEN.lock.golden"))
	if err != nil {
		t.Fatal(err)
	}
	dir := copyRepo(t)
	first := runLock(t, dir)
	if !bytes.Equal(first, golden) {
		t.Fatalf("lock differs from testdata/FROZEN.lock.golden\n--- got ---\n%s\n--- want ---\n%s", first, golden)
	}
	// The second run sees spec/FROZEN.lock in the tree. It must not hash itself and must not
	// change a byte.
	second := runLock(t, dir)
	if !bytes.Equal(first, second) {
		t.Fatalf("second run differs from the first\n--- first ---\n%s\n--- second ---\n%s", first, second)
	}
}

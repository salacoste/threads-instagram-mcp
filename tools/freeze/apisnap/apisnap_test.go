package apisnap_test

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/tools/freeze/apisnap"
)

// copyMod copies testdata/mod into a fresh temp dir and returns it.
func copyMod(t *testing.T) string {
	t.Helper()
	src := filepath.Join("testdata", "mod")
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

// run runs `freeze apisnap <extra> -repo dir -pkgs seam`. -pkgs overrides the default seam list
// with packages relative to internal/.
func run(t *testing.T, dir string, extra ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	args := append(append([]string{}, extra...), "-repo", dir, "-pkgs", "seam")
	code = apisnap.Run(args, strings.NewReader(""), &out, &errb)
	return code, out.String(), errb.String()
}

func snapshotPath(dir string) string {
	return filepath.Join(dir, "contracts", "api", "internal_seam.txt")
}

// generate writes the snapshot and fails the test if the tool does not exit 0.
func generate(t *testing.T, dir string) []byte {
	t.Helper()
	code, stdout, stderr := run(t, dir)
	if code != 0 {
		t.Fatalf("apisnap exit code = %d, want 0\nstdout: %q\nstderr: %q", code, stdout, stderr)
	}
	b, err := os.ReadFile(snapshotPath(dir))
	if err != nil {
		t.Fatalf("apisnap did not write contracts/api/internal_seam.txt: %v", err)
	}
	return b
}

func edit(t *testing.T, dir, from, to string) {
	t.Helper()
	p := filepath.Join(dir, "internal", "seam", "seam.go")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), from) {
		t.Fatalf("test bug: %q not found in seam.go", from)
	}
	if err := os.WriteFile(p, []byte(strings.Replace(string(b), from, to, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
}

// T-01-04-1
// FR-006 AC4
func TestApisnap_GenerateDeterministic(t *testing.T) {
	golden, err := os.ReadFile(filepath.Join("testdata", "seam.golden.txt"))
	if err != nil {
		t.Fatal(err)
	}
	dir := copyMod(t)
	first := generate(t, dir)
	if !bytes.Equal(first, golden) {
		t.Fatalf("snapshot differs from testdata/seam.golden.txt\n--- got ---\n%s\n--- want ---\n%s", first, golden)
	}
	second := generate(t, dir)
	if !bytes.Equal(first, second) {
		t.Fatalf("second run differs from the first\n--- first ---\n%s\n--- second ---\n%s", first, second)
	}
}

// T-01-04-2
// FR-006 AC4
func TestApisnap_CheckFailsOnExportedChange(t *testing.T) {
	cases := []struct {
		name     string
		from, to string
		// wantDiff are lines the unified diff on stdout must contain.
		wantDiff []string
	}{
		{"param-type", "func F(a int) error", "func F(a int64) error",
			[]string{"-func F(a int) error", "+func F(a int64) error"}},
		{"removed-func", "func F(a int) error { return nil }", "",
			[]string{"-func F(a int) error"}},
		{"added-field", "X int\n", "X int\n\tZ int\n",
			[]string{"+field T.Z int"}},
		{"added-func", "// F is an exported function.", "func G() {}\n\n// F is an exported function.",
			[]string{"+func G()"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := copyMod(t)
			generate(t, dir) // the committed snapshot
			edit(t, dir, tc.from, tc.to)

			code, stdout, stderr := run(t, dir, "-check")
			if code != 1 {
				t.Fatalf("-check exit code = %d, want 1\nstdout: %q\nstderr: %q", code, stdout, stderr)
			}
			for _, w := range tc.wantDiff {
				if !strings.Contains(stdout, "\n"+w+"\n") {
					t.Errorf("diff has no line %q:\n%s", w, stdout)
				}
			}
		})
	}
}

// T-01-04-3
// FR-006 AC4
func TestApisnap_UnexportedChangeIgnored(t *testing.T) {
	dir := copyMod(t)
	generate(t, dir)
	edit(t, dir, "y int", "z int")                                                               // unexported field renamed
	edit(t, dir, "// F is an exported", "func helper() int { return 1 }\n\n// F is an exported") // new private func

	code, stdout, stderr := run(t, dir, "-check")
	if code != 0 {
		t.Fatalf("-check exit code = %d, want 0\nstdout: %q\nstderr: %q", code, stdout, stderr)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
}

// T-01-04-4
// FR-006 AC4
func TestApisnap_SeamPackageListExact(t *testing.T) {
	var out, errb bytes.Buffer
	code := apisnap.Run([]string{"-list"}, strings.NewReader(""), &out, &errb)
	if code != 0 {
		t.Fatalf("-list exit code = %d, want 0\nstderr: %q", code, errb.String())
	}
	want := strings.Join([]string{
		"internal/domain",
		"internal/errs",
		"internal/ops",
		"internal/confirm",
		"internal/publish",
		"internal/quota",
		"internal/media",
		"internal/meta/threads",
		"internal/meta/instagram",
		"internal/meta/instagram/dmwindow",
		"internal/store",
		"internal/clock",
		"internal/idgen",
		"internal/tools",
	}, "\n") + "\n"
	if out.String() != want {
		t.Fatalf("-list output =\n%s\nwant\n%s", out.String(), want)
	}
}

package gotestjson_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/tools/freeze/gotestjson"
)

const sampleTest = `package sample

import "testing"

func TestPass(t *testing.T) {}

func TestSkip(t *testing.T) { t.Skip("skipped on purpose") }

func TestFail(t *testing.T) { t.Fatal("failed on purpose") }

func TestSub(t *testing.T) {
	t.Run("ok", func(t *testing.T) {})
	t.Run("bad", func(t *testing.T) { t.Error("subtest failed on purpose") })
}
`

const brokenTest = `package broken

import "testing"

func TestNever(t *testing.T) { undefinedSymbol() }
`

// goTestJSON writes a module with one test file into a temp dir and returns the raw
// `go test -json` output. The test failures inside are expected, so a non-zero exit is ignored.
func goTestJSON(t *testing.T, module, file, body string) []byte {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module "+module+"\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "test", "-json", "-count=1", ".")
	cmd.Dir = dir
	out, _ := cmd.Output() // exit status 1 is expected (TestFail)
	if len(out) == 0 {
		t.Fatal("go test -json produced no output")
	}
	return out
}

// T-01-03-9
// FR-006 AC2
func TestParse_RealGoTestStream(t *testing.T) {
	t.Run("outcomes", func(t *testing.T) {
		const pkg = "example.com/sample"
		out := goTestJSON(t, pkg, "sample_test.go", sampleTest)
		s, err := gotestjson.Parse(bytes.NewReader(out))
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		want := []struct {
			name  string
			final gotestjson.Action
		}{
			{"TestPass", gotestjson.Pass},
			{"TestSkip", gotestjson.Skip},
			{"TestFail", gotestjson.Fail},
			{"TestSub", gotestjson.Fail}, // a failing subtest fails its parent
			{"TestSub/ok", gotestjson.Pass},
			{"TestSub/bad", gotestjson.Fail},
		}
		for _, w := range want {
			got := s.Test(pkg, w.name)
			if !got.Ran {
				t.Errorf("%s: no run event", w.name)
			}
			if got.Final != w.final {
				t.Errorf("%s: final = %q, want %q", w.name, got.Final, w.final)
			}
		}
		if got := s.Test(pkg, "TestNotInStream"); got.Ran || got.Final != "" {
			t.Errorf("unknown test = %+v, want the zero value", got)
		}
		if got := s.PackageResult(pkg); got != gotestjson.Fail {
			t.Errorf("package result = %q, want fail", got)
		}
		if s.BuildFailed(pkg) {
			t.Error("BuildFailed = true for a package that compiled")
		}
	})
	t.Run("build-failure", func(t *testing.T) {
		const pkg = "example.com/broken"
		out := goTestJSON(t, pkg, "broken_test.go", brokenTest)
		s, err := gotestjson.Parse(bytes.NewReader(out))
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if !s.BuildFailed(pkg) {
			t.Error("BuildFailed = false for a package that does not compile")
		}
		if got := s.Test(pkg, "TestNever"); got.Ran || got.Final != "" {
			t.Errorf("TestNever = %+v, want the zero value (it never ran)", got)
		}
	})
}

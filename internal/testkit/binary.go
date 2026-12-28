package testkit

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// mainPkg is the binary's main package, relative to the module root.
const mainPkg = "./cmd/threads-instagram-mcp"

// BuildBinary builds ./cmd/threads-instagram-mcp into a temp dir and returns its path.
// ldflags are joined with spaces and passed as -ldflags (for example "-X main.version=v1.2.3-test").
// The build runs from the module root, found with `go env GOMOD` from the test's working directory.
func BuildBinary(t testing.TB, ldflags ...string) string {
	t.Helper()
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("testkit.BuildBinary: go tool not found: %v", err)
	}
	root := moduleRoot(t, goBin)

	name := "threads-instagram-mcp"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	out := filepath.Join(t.TempDir(), name)

	args := []string{"build", "-o", out}
	if len(ldflags) > 0 {
		args = append(args, "-ldflags", strings.Join(ldflags, " "))
	}
	args = append(args, mainPkg)
	cmd := exec.Command(goBin, args...)
	cmd.Dir = root
	if combined, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("testkit.BuildBinary: go %s: %v\n%s", strings.Join(args, " "), err, combined)
	}
	return out
}

func moduleRoot(t testing.TB, goBin string) string {
	t.Helper()
	cmd := exec.Command(goBin, "env", "GOMOD")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	b, err := cmd.Output()
	if err != nil {
		t.Fatalf("testkit.BuildBinary: go env GOMOD: %v\n%s", err, stderr.Bytes())
	}
	gomod := strings.TrimSpace(string(b))
	if gomod == "" || gomod == "/dev/null" || gomod == "NUL" {
		t.Fatalf("testkit.BuildBinary: not inside a Go module (go env GOMOD = %q)", gomod)
	}
	return filepath.Dir(gomod)
}

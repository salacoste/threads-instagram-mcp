package cli_test

import (
	"bufio"
	"errors"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rogpeppe/go-internal/testscript"

	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// versionLdflags are the -X flags that scenarios reach through $BIN_V123.
const versionLdflags = "-X main.version=v1.2.3-test -X main.commit=abc1234"

// TestCLI runs every spec/cli/testdata/*.txtar scenario against the real binary (L6).
// Scenarios use $BIN (default build) and $BIN_V123 (built with versionLdflags), and the
// custom command "exitcode N prog args..." which runs prog and requires exit code N exactly.
func TestCLI(t *testing.T) {
	bin := testkit.BuildBinary(t)
	binV123 := testkit.BuildBinary(t, versionLdflags)
	fakeBin := filepath.Join(t.TempDir(), "threads-instagram-mcp-fake")
	buildFake := exec.Command("go", "build", "-o", fakeBin, "../../cmd/threads-instagram-mcp-fake")
	if out, err := buildFake.CombinedOutput(); err != nil {
		t.Fatalf("build fake binary: %v\n%s", err, out)
	}

	testscript.Run(t, testscript.Params{
		Dir: "testdata",
		Setup: func(env *testscript.Env) error {
			env.Setenv("BIN", bin)
			env.Setenv("BIN_V123", binV123)
			env.Setenv("FAKE_BIN", fakeBin)
			return nil
		},
		Cmds: map[string]func(ts *testscript.TestScript, neg bool, args []string){
			"exitcode":  cmdExitCode,
			"startfake": cmdStartFake,
		},
	})
}

// cmdStartFake implements: startfake ENV_VAR seed [seed...]
// It starts $FAKE_BIN with the given seed(s), waits for its http://127.0.0.1:<port> URL on stdout,
// stores it in ENV_VAR, and terminates the fake server when the script finishes.
func cmdStartFake(ts *testscript.TestScript, neg bool, args []string) {
	if neg {
		ts.Fatalf("startfake does not support negation")
	}
	if len(args) < 2 {
		ts.Fatalf("usage: startfake ENV_VAR seed [seed...]")
	}
	envVar := args[0]
	fakeBin := ts.Getenv("FAKE_BIN")
	cmdArgs := []string{"--addr=127.0.0.1:0"}
	for _, s := range args[1:] {
		cmdArgs = append(cmdArgs, "--seed="+s)
	}
	cmd := exec.Command(fakeBin, cmdArgs...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		ts.Fatalf("startfake stdout pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		ts.Fatalf("startfake start: %v", err)
	}
	ts.Defer(func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	})

	urlCh := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		if sc.Scan() {
			urlCh <- strings.TrimSpace(sc.Text())
		}
	}()
	select {
	case u := <-urlCh:
		ts.Setenv(envVar, u)
	case <-time.After(10 * time.Second):
		ts.Fatalf("startfake timed out waiting for fake URL")
	}
}

// cmdExitCode implements: exitcode N program [args...]
// It runs the program, leaves its stdout and stderr for the stdout/stderr commands, and fails
// unless the exit code is exactly N.
func cmdExitCode(ts *testscript.TestScript, neg bool, args []string) {
	if neg {
		ts.Fatalf("exitcode does not support negation")
	}
	if len(args) < 2 {
		ts.Fatalf("usage: exitcode N program [args...]")
	}
	want, err := strconv.Atoi(args[0])
	if err != nil {
		ts.Fatalf("exitcode: bad exit code %q", args[0])
	}
	got := 0
	if err := ts.Exec(args[1], args[2:]...); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			ts.Fatalf("exitcode: could not run %s: %v", args[1], err)
		}
		got = ee.ExitCode()
	}
	if got != want {
		ts.Fatalf("exit code = %d, want %d", got, want)
	}
}

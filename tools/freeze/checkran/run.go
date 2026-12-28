// Package checkran implements `freeze check-ran` (STORY-01-03, architecture section 14.5 check 2).
//
//	freeze check-ran --lock spec/FROZEN.lock < go-test.jsonl
//	freeze check-ran --suite pg --baseline sqlite-run.jsonl < pg-run.jsonl
//
// In lock mode it reads a `go test -json` stream on stdin and checks every `tests:` entry of the
// lock whose package appears in the stream. The module path comes from the nearest go.mod above
// the lock.
//
// In `--suite pg --baseline <file>` mode (STORY-18-01), it verifies that every passing L2-L5 test
// in the baseline stream (`internal/**`, `spec/mcp/**`, `spec/e2e/**`) also ran and passed in the
// stdin pg stream.
//
// One line per problem:
//
//	BUILD <pkg>            the package failed to build, or failed with no test events
//	MISSING <pkg> <Name>   no events for the test
//	SKIP <pkg> <Name>      the test skipped
//	FAIL <pkg> <Name>      the test failed, or ran and never finished
//	NORUN <pkg> <Name>     the test passed without a run event
//
// Exit code: 0 ok, 1 findings, 2 usage or internal error.
package checkran

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/tools/freeze/gotestjson"
	"github.com/salacoste/threads-instagram-mcp/tools/freeze/lockfile"
)

// Run executes the subcommand with the arguments that follow its name on the freeze command line.
// It returns the process exit code: 0 ok, 1 findings, 2 usage or internal error.
func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("freeze check-ran", flag.ContinueOnError)
	fs.SetOutput(stderr)
	lockPath := fs.String("lock", "spec/FROZEN.lock", "lock file")
	suite := fs.String("suite", "", "suite mode (\"pg\" checks against --baseline)")
	baselinePath := fs.String("baseline", "", "baseline go test -json stream for --suite pg")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "freeze check-ran: unexpected arguments %q\n", fs.Args())
		return 2
	}

	switch *suite {
	case "":
		if *baselinePath != "" {
			fmt.Fprintln(stderr, "freeze check-ran: --baseline requires --suite pg")
			return 2
		}
		return runLock(*lockPath, stdin, stdout, stderr)
	case "pg":
		if *baselinePath == "" {
			fmt.Fprintln(stderr, "freeze check-ran: --suite pg requires --baseline")
			return 2
		}
		return runPgSuite(*baselinePath, stdin, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "freeze check-ran: unsupported --suite %q\n", *suite)
		return 2
	}
}

func runLock(lockPath string, stdin io.Reader, stdout, stderr io.Writer) int {
	l, err := lockfile.ReadFile(lockPath)
	if err != nil {
		fmt.Fprintf(stderr, "freeze check-ran: %v\n", err)
		return 2
	}
	mod, err := lockfile.ModuleForLock(lockPath)
	if err != nil {
		fmt.Fprintf(stderr, "freeze check-ran: %v\n", err)
		return 2
	}
	s, err := gotestjson.Parse(stdin)
	if err != nil {
		fmt.Fprintf(stderr, "freeze check-ran: %v\n", err)
		return 2
	}
	findings := Check(l, mod, s)
	for _, f := range findings {
		fmt.Fprintln(stdout, f)
	}
	if len(findings) > 0 {
		return 1
	}
	return 0
}

func runPgSuite(baselinePath string, stdin io.Reader, stdout, stderr io.Writer) int {
	f, err := os.Open(baselinePath)
	if err != nil {
		fmt.Fprintf(stderr, "freeze check-ran: %v\n", err)
		return 2
	}
	defer f.Close()
	baseline, err := gotestjson.Parse(f)
	if err != nil {
		fmt.Fprintf(stderr, "freeze check-ran: baseline %s: %v\n", baselinePath, err)
		return 2
	}
	pgStream, err := gotestjson.Parse(stdin)
	if err != nil {
		fmt.Fprintf(stderr, "freeze check-ran: %v\n", err)
		return 2
	}
	findings, err := CheckPgSuite(baseline, pgStream)
	if err != nil {
		fmt.Fprintf(stderr, "freeze check-ran: %v\n", err)
		return 2
	}
	for _, finding := range findings {
		fmt.Fprintln(stdout, finding)
	}
	if len(findings) > 0 {
		return 1
	}
	return 0
}

// Check returns the findings for lock l against stream s, for module mod.
func Check(l *lockfile.Lock, mod string, s *gotestjson.Stream) []string {
	var out []string
	for _, p := range l.Tests {
		ip := lockfile.ImportPath(mod, p.Pkg)
		if !s.HasPackage(ip) {
			continue
		}
		if s.BuildFailed(ip) || (s.PackageResult(ip) == gotestjson.Fail && !s.HasTestEvents(ip)) {
			out = append(out, "BUILD "+p.Pkg)
		}
		for _, name := range p.Names {
			if kind := judge(s.Test(ip, name)); kind != "" {
				out = append(out, kind+" "+p.Pkg+" "+name)
			}
		}
	}
	return out
}

// CheckPgSuite compares every passing L2-L5 test in baseline against s.
func CheckPgSuite(baseline, s *gotestjson.Stream) ([]string, error) {
	var required []gotestjson.TestID
	for _, tid := range baseline.PassingTests() {
		if isPgSuitePackage(tid.Package) {
			required = append(required, tid)
		}
	}
	if len(required) == 0 {
		return nil, fmt.Errorf("baseline contains no passing L2-L5 tests")
	}

	var out []string
	buildChecked := map[string]bool{}
	for _, tid := range required {
		if !buildChecked[tid.Package] {
			buildChecked[tid.Package] = true
			if s.HasPackage(tid.Package) && (s.BuildFailed(tid.Package) || (s.PackageResult(tid.Package) == gotestjson.Fail && !s.HasTestEvents(tid.Package))) {
				out = append(out, "BUILD "+tid.Package)
			}
		}
		if kind := judge(s.Test(tid.Package, tid.Name)); kind != "" {
			out = append(out, kind+" "+tid.Package+" "+tid.Name)
		}
	}
	return out, nil
}

func isPgSuitePackage(pkg string) bool {
	if pkg == "internal" || strings.HasPrefix(pkg, "internal/") {
		return true
	}
	if strings.Contains(pkg, "/internal/") && !strings.Contains(pkg, "/spec/internal/") {
		return true
	}
	if strings.HasSuffix(pkg, "/internal") && !strings.HasSuffix(pkg, "/spec/internal") {
		return true
	}
	for _, suffix := range []string{"/spec/mcp", "/spec/e2e"} {
		if pkg == suffix[1:] || strings.HasPrefix(pkg, suffix[1:]+"/") ||
			strings.HasSuffix(pkg, suffix) || strings.Contains(pkg, suffix+"/") {
			return true
		}
	}
	return false
}

func judge(r gotestjson.TestResult) string {
	switch {
	case r.Final == gotestjson.Fail:
		return "FAIL"
	case r.Final == gotestjson.Skip:
		return "SKIP"
	case r.Final == gotestjson.Pass && !r.Ran:
		return "NORUN"
	case r.Final == gotestjson.Pass:
		return ""
	case r.Ran: // run event, no final event: the binary died mid-test
		return "FAIL"
	default:
		return "MISSING"
	}
}

// Package expectred implements `freeze expect-red` (STORY-01-03, architecture section 14.5 check 4).
//
//	freeze expect-red --base-lock <file> --new-lock <file> --exempt spec/expect-red.exempt < skeleton.jsonl
//
// New tests are the `tests:` entries of the new lock that the base lock does not have. On the
// skeleton every new test must end in fail (a panic shows up as fail). The module path comes from
// the nearest go.mod above the new lock. One line per problem, in lock order:
//
//	EXEMPT-UNKNOWN <pkg> <Name>     an exempt entry that is not a new test of the new lock
//	GREEN-ON-SKELETON <pkg> <Name>  the new test passed on the skeleton
//	SKIP <pkg> <Name>               the new test skipped
//	MISSING <pkg> <Name>            no final event for the new test
//
// The exempt file holds `<pkg> <TestName> # <reason>` lines; '#' lines and empty lines are ignored.
// Exit code: 0 ok, 1 findings, 2 usage or internal error.
package expectred

import (
	"bufio"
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
	fs := flag.NewFlagSet("freeze expect-red", flag.ContinueOnError)
	fs.SetOutput(stderr)
	basePath := fs.String("base-lock", "", "lock of the base branch (required)")
	newPath := fs.String("new-lock", "", "lock under review (required)")
	exemptPath := fs.String("exempt", "", "exempt list (required)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 || *basePath == "" || *newPath == "" || *exemptPath == "" {
		fmt.Fprintln(stderr, "usage: freeze expect-red --base-lock FILE --new-lock FILE --exempt FILE < go-test.jsonl")
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintf(stderr, "freeze expect-red: %v\n", err)
		return 2
	}
	base, err := lockfile.ReadFile(*basePath)
	if err != nil {
		return fail(err)
	}
	newLock, err := lockfile.ReadFile(*newPath)
	if err != nil {
		return fail(err)
	}
	mod, err := lockfile.ModuleForLock(*newPath)
	if err != nil {
		return fail(err)
	}
	exempt, err := readExempt(*exemptPath)
	if err != nil {
		return fail(err)
	}
	s, err := gotestjson.Parse(stdin)
	if err != nil {
		return fail(err)
	}
	findings := Check(base, newLock, exempt, mod, s)
	for _, f := range findings {
		fmt.Fprintln(stdout, f)
	}
	if len(findings) > 0 {
		return 1
	}
	return 0
}

// Check returns the findings for the new tests of newLock against the skeleton stream s.
func Check(base, newLock *lockfile.Lock, exempt []lockfile.Test, mod string, s *gotestjson.Stream) []string {
	old := map[lockfile.Test]bool{}
	for _, t := range base.TestList() {
		old[t] = true
	}
	fresh := map[lockfile.Test]bool{}
	var news []lockfile.Test
	for _, t := range newLock.TestList() {
		if !old[t] {
			fresh[t] = true
			news = append(news, t)
		}
	}
	var out []string
	skip := map[lockfile.Test]bool{}
	for _, e := range exempt {
		if !fresh[e] {
			out = append(out, "EXEMPT-UNKNOWN "+e.Pkg+" "+e.Name)
			continue
		}
		skip[e] = true
	}
	for _, t := range news {
		if skip[t] {
			continue
		}
		var kind string
		switch s.Test(lockfile.ImportPath(mod, t.Pkg), t.Name).Final {
		case gotestjson.Fail:
			continue
		case gotestjson.Pass:
			kind = "GREEN-ON-SKELETON"
		case gotestjson.Skip:
			kind = "SKIP"
		default:
			kind = "MISSING"
		}
		out = append(out, kind+" "+t.Pkg+" "+t.Name)
	}
	return out
}

// readExempt parses `<pkg> <TestName> # <reason>` lines. The reason is required.
func readExempt(path string) ([]lockfile.Test, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []lockfile.Test
	seen := map[lockfile.Test]bool{}
	sc := bufio.NewScanner(f)
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		entry, reason, ok := strings.Cut(line, "#")
		fields := strings.Fields(entry)
		if !ok || strings.TrimSpace(reason) == "" || len(fields) != 2 {
			return nil, fmt.Errorf("%s:%d: want `<pkg> <TestName> # <reason>`, got %q", path, n, line)
		}
		t := lockfile.Test{Pkg: fields[0], Name: fields[1]}
		if seen[t] {
			return nil, fmt.Errorf("%s:%d: duplicate entry %s %s", path, n, t.Pkg, t.Name)
		}
		seen[t] = true
		out = append(out, t)
	}
	return out, sc.Err()
}

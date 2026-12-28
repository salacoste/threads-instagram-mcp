// Package trace implements `freeze trace` (NFR-PROC-6): the matrix from a wave's FR ACs to the
// frozen tests that tag them.
//
// Usage:
//
//	freeze trace --wave N [--repo dir]
//
// Inputs: spec/trace/wave-N.txt (one "FR-xxx ACn" per line; blank lines and '#' comments ignored)
// and the _test.go files listed in the files: section of spec/FROZEN.lock. Each top-level
// Test or Fuzz func is tagged by the comment lines directly above it:
//
//	// T-NN-MM-k
//	// FR-xxx ACn[, FR-yyy ACm ...]   or   // NFR-<AREA>-n[, ...]
//
// Output on stdout, in this order:
//
//	FR-xxx ACn -> T-.., T-..      one line per covered wave AC, sorted by FR then AC number
//	UNCOVERED FR-xxx ACn           a wave AC that no test tags
//	UNTAGGED <file>:<func>         a test func without a T- line
//	MALFORMED <file>:<line>        a comment line that starts like a tag but does not parse
//
// Exit code 1 when any UNCOVERED, UNTAGGED or MALFORMED line is printed, 2 on usage or input errors.
package trace

import (
	"bufio"
	"bytes"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	reTestID = regexp.MustCompile(`^T-\d{2}-\d{2}-\d+$`)
	reFRAC   = regexp.MustCompile(`^FR-(\d{3}) AC(\d+)$`)
	reNFR    = regexp.MustCompile(`^NFR-[A-Z]+-\d+$`)
	// reTagLike matches comment text that claims to be a tag and therefore must parse.
	reTagLike = regexp.MustCompile(`^(T-\d|FR-|NFR-)`)
)

// ac is one FR acceptance criterion.
type ac struct {
	fr, n int
}

func (a ac) String() string { return fmt.Sprintf("FR-%03d AC%d", a.fr, a.n) }

func parseAC(s string) (ac, bool) {
	m := reFRAC.FindStringSubmatch(s)
	if m == nil {
		return ac{}, false
	}
	fr, _ := strconv.Atoi(m[1])
	n, err := strconv.Atoi(m[2])
	if err != nil {
		return ac{}, false
	}
	return ac{fr, n}, true
}

// Run executes the subcommand with the arguments that follow its name on the freeze command line.
// It returns the process exit code: 0 ok, 1 findings, 2 usage or internal error.
func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("freeze trace", flag.ContinueOnError)
	fs.SetOutput(stderr)
	wave := fs.Int("wave", -1, "wave number")
	repo := fs.String("repo", ".", "repository root")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *wave < 0 || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage: freeze trace --wave N [--repo dir]")
		return 2
	}

	acs, err := readWave(filepath.Join(*repo, "spec", "trace", fmt.Sprintf("wave-%d.txt", *wave)))
	if err != nil {
		fmt.Fprintf(stderr, "freeze trace: %v\n", err)
		return 2
	}
	files, err := lockedFiles(filepath.Join(*repo, "spec", "FROZEN.lock"))
	if err != nil {
		fmt.Fprintf(stderr, "freeze trace: %v\n", err)
		return 2
	}

	cover := map[ac]map[string]bool{}
	var untagged, malformed []string
	for _, rel := range files {
		if !strings.HasSuffix(rel, "_test.go") {
			continue
		}
		r, err := scanFile(*repo, rel)
		if err != nil {
			fmt.Fprintf(stderr, "freeze trace: %v\n", err)
			return 2
		}
		for a, ids := range r.cover {
			if cover[a] == nil {
				cover[a] = map[string]bool{}
			}
			for id := range ids {
				cover[a][id] = true
			}
		}
		untagged = append(untagged, r.untagged...)
		malformed = append(malformed, r.malformed...)
	}

	var out bytes.Buffer
	var uncovered []ac
	for _, a := range acs {
		ids := cover[a]
		if len(ids) == 0 {
			uncovered = append(uncovered, a)
			continue
		}
		list := make([]string, 0, len(ids))
		for id := range ids {
			list = append(list, id)
		}
		sort.Slice(list, func(i, j int) bool { return testIDLess(list[i], list[j]) })
		fmt.Fprintf(&out, "%s -> %s\n", a, strings.Join(list, ", "))
	}
	for _, a := range uncovered {
		fmt.Fprintf(&out, "UNCOVERED %s\n", a)
	}
	for _, u := range untagged {
		fmt.Fprintf(&out, "UNTAGGED %s\n", u)
	}
	for _, m := range malformed {
		fmt.Fprintf(&out, "MALFORMED %s\n", m)
	}
	stdout.Write(out.Bytes())
	if len(uncovered)+len(untagged)+len(malformed) > 0 {
		return 1
	}
	return 0
}

// readWave returns the distinct ACs of a wave file, sorted by FR then AC number.
func readWave(path string) ([]ac, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	seen := map[ac]bool{}
	var acs []ac
	sc := bufio.NewScanner(bytes.NewReader(b))
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		a, ok := parseAC(line)
		if !ok {
			return nil, fmt.Errorf("%s:%d: want \"FR-xxx ACn\", got %q", path, n, line)
		}
		if !seen[a] {
			seen[a] = true
			acs = append(acs, a)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	sort.Slice(acs, func(i, j int) bool {
		if acs[i].fr != acs[j].fr {
			return acs[i].fr < acs[j].fr
		}
		return acs[i].n < acs[j].n
	})
	return acs, nil
}

// lockedFiles returns the paths of the files: section of a FROZEN.lock, in lock order. Lines of
// that section have the form "  sha256:<hex>  <path>"; hashes are not checked here.
func lockedFiles(path string) ([]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var files []string
	in := false
	sc := bufio.NewScanner(bytes.NewReader(b))
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		if line == "" {
			continue
		}
		if line[0] != ' ' && line[0] != '\t' {
			in = strings.TrimSpace(line) == "files:"
			continue
		}
		if !in {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 || !strings.HasPrefix(fields[0], "sha256:") {
			return nil, fmt.Errorf("%s:%d: want \"sha256:<hex>  <path>\" in files:, got %q", path, n, line)
		}
		files = append(files, fields[1])
	}
	return files, sc.Err()
}

type fileResult struct {
	cover     map[ac]map[string]bool
	untagged  []string // "<file>:<func>"
	malformed []string // "<file>:<line>"
}

func scanFile(repo, rel string) (fileResult, error) {
	res := fileResult{cover: map[ac]map[string]bool{}}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filepath.Join(repo, filepath.FromSlash(rel)), nil, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return res, err
	}
	for _, decl := range f.Decls {
		fd, ok := decl.(*ast.FuncDecl)
		if !ok || fd.Recv != nil || !isTestFunc(fd.Name.Name) {
			continue
		}
		var ids []string
		var acs []ac
		if fd.Doc != nil {
			for _, c := range fd.Doc.List {
				text, ok := strings.CutPrefix(c.Text, "//")
				if !ok {
					continue
				}
				text = strings.TrimSpace(text)
				if !reTagLike.MatchString(text) {
					continue
				}
				line := fset.Position(c.Pos()).Line
				bad := func() { res.malformed = append(res.malformed, fmt.Sprintf("%s:%d", rel, line)) }
				switch {
				case strings.HasPrefix(text, "T-"):
					if !reTestID.MatchString(text) {
						bad()
						continue
					}
					ids = append(ids, text)
				case strings.HasPrefix(text, "NFR-"):
					for _, item := range strings.Split(text, ",") {
						if !reNFR.MatchString(strings.TrimSpace(item)) {
							bad()
							break
						}
					}
				default: // FR-
					var lineACs []ac
					okAll := true
					for _, item := range strings.Split(text, ",") {
						a, ok := parseAC(strings.TrimSpace(item))
						if !ok {
							okAll = false
							break
						}
						lineACs = append(lineACs, a)
					}
					if !okAll {
						bad()
						continue
					}
					acs = append(acs, lineACs...)
				}
			}
		}
		if len(ids) == 0 {
			res.untagged = append(res.untagged, rel+":"+fd.Name.Name)
			continue
		}
		for _, a := range acs {
			if res.cover[a] == nil {
				res.cover[a] = map[string]bool{}
			}
			for _, id := range ids {
				res.cover[a][id] = true
			}
		}
	}
	return res, nil
}

// isTestFunc reports whether name is a Test or Fuzz func as `go test` recognizes it: the prefix
// followed by nothing or a non-lowercase rune. TestMain is excluded.
func isTestFunc(name string) bool {
	if name == "TestMain" {
		return false
	}
	for _, p := range []string{"Test", "Fuzz"} {
		rest, ok := strings.CutPrefix(name, p)
		if !ok {
			continue
		}
		if rest == "" {
			return true
		}
		r, _ := utf8.DecodeRuneInString(rest)
		return !unicode.IsLower(r)
	}
	return false
}

// testIDLess orders T-NN-MM-k IDs numerically by each part.
func testIDLess(a, b string) bool {
	pa, pb := strings.Split(a, "-"), strings.Split(b, "-")
	for i := 1; i < len(pa) && i < len(pb); i++ {
		x, _ := strconv.Atoi(pa[i])
		y, _ := strconv.Atoi(pb[i])
		if x != y {
			return x < y
		}
	}
	return a < b
}

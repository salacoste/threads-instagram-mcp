package cicheck

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

const (
	codeownersFile = "CODEOWNERS"
	ownerFile      = "spec/OWNER"
)

// policyPaths are the paths of the architecture section 13 branch policy.
var policyPaths = []string{
	"spec/**", "metafake/**", "testdata/**", "contracts/**", "internal/testkit/**", "tools/freeze/**",
	".github/**", "CODEOWNERS", ".golangci.yml", "internal/**/*_test.go",
}

type ownersLine struct {
	n       int // 1-based line number
	pattern string
	glob    string // pattern converted to a doublestar glob relative to the root
	owners  []string
}

func codeowners(root string) []Violation {
	var vs []Violation
	owner, err := readOwner(root)
	if err != nil {
		return []Violation{{File: ownerFile, Subject: ownerFile, Message: err.Error()}}
	}
	for _, shadow := range []string{".github/CODEOWNERS"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(shadow))); err == nil {
			vs = append(vs, Violation{File: shadow, Subject: shadow,
				Message: "GitHub reads this file instead of the root CODEOWNERS; keep a single root CODEOWNERS"})
		}
	}
	b, err := os.ReadFile(filepath.Join(root, codeownersFile))
	if err != nil {
		return append(vs, Violation{File: codeownersFile, Subject: codeownersFile, Message: "cannot read: " + err.Error()})
	}
	lines := parseCodeowners(string(b))

	for _, p := range policyPaths {
		sample := samplePath(p)
		lastCover := -1 // index of the last line that covers the policy path's sample
		for i, l := range lines {
			if codeownersMatch(l.glob, sample) {
				lastCover = i
			}
		}
		if lastCover < 0 {
			vs = append(vs, Violation{File: codeownersFile, Subject: p, Message: "no CODEOWNERS pattern covers this policy path"})
			continue
		}
		if l := lines[lastCover]; !onlyOwner(l.owners, owner) {
			vs = append(vs, Violation{File: codeownersFile, Subject: p, Message: fmt.Sprintf(
				"line %d %q gives it to %v, want only %s", l.n, l.pattern, l.owners, owner)})
			continue
		}
		// A later line that reaches into the policy path (for example /spec/foo/**) wins for the files it
		// matches, so it must name only the owner too. Earlier lines are overridden by lines[lastCover].
		for _, l := range lines[lastCover+1:] {
			if !onlyOwner(l.owners, owner) && overlaps(l.glob, p) {
				vs = append(vs, Violation{File: codeownersFile, Subject: p, Message: fmt.Sprintf(
					"line %d %q gives part of it to %v, want only %s", l.n, l.pattern, l.owners, owner)})
			}
		}
	}
	return vs
}

func readOwner(root string) (string, error) {
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(ownerFile)))
	if err != nil {
		return "", fmt.Errorf("cannot read: %w", err)
	}
	var handles []string
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		if l != "" && !strings.HasPrefix(l, "#") {
			handles = append(handles, l)
		}
	}
	if len(handles) != 1 || strings.ContainsAny(handles[0], " \t") {
		return "", fmt.Errorf("want exactly one owner handle, got %q", handles)
	}
	return handles[0], nil
}

func parseCodeowners(text string) []ownersLine {
	var out []ownersLine
	for i, raw := range strings.Split(text, "\n") {
		l := strings.TrimSpace(raw)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		if j := strings.Index(l, " #"); j >= 0 {
			l = strings.TrimSpace(l[:j])
		}
		f := strings.Fields(l)
		out = append(out, ownersLine{n: i + 1, pattern: f[0], glob: ownersGlob(f[0]), owners: f[1:]})
	}
	return out
}

// ownersGlob converts a CODEOWNERS (gitignore-style) pattern to a doublestar glob relative to the root.
// A pattern without an inner "/" matches at any depth; a trailing "/" means everything below.
func ownersGlob(p string) string {
	anchored := strings.HasPrefix(p, "/") || strings.Contains(strings.TrimSuffix(p, "/"), "/")
	g := strings.TrimPrefix(p, "/")
	if strings.HasSuffix(g, "/") {
		g += "**"
	}
	if !anchored && !strings.HasPrefix(g, "**/") {
		g = "**/" + g
	}
	return g
}

// codeownersMatch reports whether glob matches name or one of its parent directories
// (a pattern that matches a directory owns everything inside it).
func codeownersMatch(glob, name string) bool {
	for p := name; p != "." && p != "/" && p != ""; p = path.Dir(p) {
		if ok, _ := matchGlob(glob, p); ok {
			return true
		}
	}
	return false
}

func matchGlob(glob, name string) (bool, error) { return doublestar.Match(glob, name) }

// samplePath turns a glob into a concrete path it matches, deep enough to reach "**" positions.
func samplePath(glob string) string {
	s := strings.ReplaceAll(glob, "**", "zz/zz")
	s = strings.ReplaceAll(s, "*", "zz")
	s = strings.ReplaceAll(s, "?", "z")
	if strings.HasSuffix(glob, "**") {
		s += "/zz_test.go"
	}
	return s
}

// overlaps reports whether some path is matched by both globs (approximated with sample paths).
func overlaps(a, b string) bool {
	return codeownersMatch(a, samplePath(b)) || codeownersMatch(b, samplePath(a))
}

func onlyOwner(owners []string, owner string) bool {
	return len(owners) == 1 && strings.EqualFold(owners[0], owner)
}

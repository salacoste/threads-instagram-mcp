package verify

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"strings"
)

// codeownersPaths are the locations GitHub reads, in the order it looks for them.
var codeownersPaths = []string{".github/CODEOWNERS", "CODEOWNERS", "docs/CODEOWNERS"}

type ownerRule struct {
	pattern string
	owners  int
}

// Uncovered returns the frozen globs, in order, that no CODEOWNERS rule with at least one owner
// covers. As in GitHub, the last rule that covers a glob decides. A rule covers a glob when its
// pattern equals the glob, or names a directory (`/dir/**`, `/dir/`, `/dir`, no wildcards) that
// contains everything the glob can match. `*` and `**` cover every glob.
// Without a CODEOWNERS file every glob is uncovered.
func Uncovered(dir string, globs []string) []string {
	rules := readCodeowners(dir)
	var out []string
	for _, g := range globs {
		covered := false
		for _, r := range rules {
			if covers(r.pattern, g) {
				covered = r.owners > 0
			}
		}
		if !covered {
			out = append(out, g)
		}
	}
	return out
}

func readCodeowners(dir string) []ownerRule {
	for _, p := range codeownersPaths {
		fi, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(p)))
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p)))
		if err != nil {
			continue
		}
		var rules []ownerRule
		sc := bufio.NewScanner(bytes.NewReader(b))
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if i := strings.Index(line, " #"); i >= 0 {
				line = line[:i]
			}
			f := strings.Fields(line)
			rules = append(rules, ownerRule{pattern: f[0], owners: len(f) - 1})
		}
		return rules
	}
	return nil
}

func covers(pattern, glob string) bool {
	p := strings.TrimPrefix(pattern, "/")
	if p == "*" || p == "**" {
		return true
	}
	if strings.HasSuffix(p, "/") {
		p += "**"
	}
	if p == glob {
		return true
	}
	d := strings.TrimSuffix(p, "/**")
	if d == "" || strings.ContainsAny(d, "*?[\\") {
		return false
	}
	// An unanchored pattern without a slash ("spec") matches that name at any depth, which
	// includes the top level; one with a slash is anchored anyway (gitignore rules).
	return strings.HasPrefix(glob, d+"/")
}

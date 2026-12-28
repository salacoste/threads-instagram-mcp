// Package lockfile parses and writes spec/FROZEN.lock (architecture section 14.5).
//
// Format (tools/freeze/lock/testdata/FROZEN.lock.golden):
//
//	version: 1
//	wave: <N>
//	files:
//	  sha256:<hex>  <path>
//	tests:
//	  <pkg>: <Name>, <Name>, ...
//	apisnap:
//	  sha256:<hex>  <path>
//
// Empty lines are ignored by Parse and never written by Marshal.
package lockfile

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
)

// ErrUnimplemented was returned by the skeleton. It is kept so the package API does not shrink.
var ErrUnimplemented = errors.New("lockfile: unimplemented")

// Version is the only lock format version this package reads and writes.
const Version = 1

// Entry is one `sha256:<hex>  <path>` line.
type Entry struct {
	SHA256 string // lower-case hex, without the "sha256:" prefix
	Path   string
}

// PkgTests lists the test names of one package: Test*, Fuzz*, and TestX/case subtests.
type PkgTests struct {
	Pkg   string // module-relative package directory, for example "internal/ops"
	Names []string
}

// Lock is the parsed content of spec/FROZEN.lock.
type Lock struct {
	Version int
	Wave    int
	Files   []Entry    // sorted by path
	Tests   []PkgTests // sorted by package, names sorted
	APISnap []Entry    // sorted by path
}

// Parse reads a lock file. It rejects unknown lines, malformed hashes, duplicate paths,
// duplicate packages and duplicate test names.
func Parse(r io.Reader) (*Lock, error) {
	l := &Lock{Version: -1, Wave: -1}
	const (
		secNone = iota
		secFiles
		secTests
		secAPISnap
	)
	sec := secNone
	seen := map[string]bool{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimSuffix(sc.Text(), "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		bad := func(why string) error { return fmt.Errorf("lockfile: line %d: %s: %q", n, why, line) }
		if !strings.HasPrefix(line, "  ") {
			key, val, ok := strings.Cut(line, ":")
			if !ok {
				return nil, bad("expected `key:`")
			}
			val = strings.TrimSpace(val)
			switch key {
			case "version", "wave":
				if sec != secNone {
					return nil, bad(key + " after a section")
				}
				v, err := strconv.Atoi(val)
				if err != nil || v < 0 {
					return nil, bad("not a non-negative integer")
				}
				if key == "version" {
					if l.Version >= 0 {
						return nil, bad("duplicate version")
					}
					l.Version = v
				} else {
					if l.Wave >= 0 {
						return nil, bad("duplicate wave")
					}
					l.Wave = v
				}
			case "files", "tests", "apisnap":
				if val != "" {
					return nil, bad("section header has a value")
				}
				next := map[string]int{"files": secFiles, "tests": secTests, "apisnap": secAPISnap}[key]
				if next <= sec {
					return nil, bad("section out of order or repeated")
				}
				sec = next
				seen = map[string]bool{}
			default:
				return nil, bad("unknown key")
			}
			continue
		}
		body := line[2:]
		switch sec {
		case secFiles, secAPISnap:
			e, err := parseEntry(body)
			if err != nil {
				return nil, bad(err.Error())
			}
			if seen[e.Path] {
				return nil, bad("duplicate path")
			}
			seen[e.Path] = true
			if sec == secFiles {
				l.Files = append(l.Files, e)
			} else {
				l.APISnap = append(l.APISnap, e)
			}
		case secTests:
			pkg, list, ok := strings.Cut(body, ": ")
			if !ok || pkg == "" || strings.TrimSpace(list) == "" {
				return nil, bad("expected `<pkg>: <Name>, ...`")
			}
			if seen[pkg] {
				return nil, bad("duplicate package")
			}
			seen[pkg] = true
			names := strings.Split(list, ", ")
			dup := map[string]bool{}
			for _, nm := range names {
				if nm == "" || strings.ContainsAny(nm, " \t") {
					return nil, bad("malformed test name")
				}
				if dup[nm] {
					return nil, bad("duplicate test name " + nm)
				}
				dup[nm] = true
			}
			l.Tests = append(l.Tests, PkgTests{Pkg: pkg, Names: names})
		default:
			return nil, bad("indented line outside a section")
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("lockfile: %w", err)
	}
	switch {
	case l.Version < 0:
		return nil, errors.New("lockfile: missing version")
	case l.Version != Version:
		return nil, fmt.Errorf("lockfile: unsupported version %d", l.Version)
	case l.Wave < 0:
		return nil, errors.New("lockfile: missing wave")
	case sec != secAPISnap:
		return nil, errors.New("lockfile: missing files:, tests: or apisnap: section")
	}
	return l, nil
}

func parseEntry(s string) (Entry, error) {
	h, p, ok := strings.Cut(s, "  ")
	if !ok || !strings.HasPrefix(h, "sha256:") || p == "" {
		return Entry{}, errors.New("expected `sha256:<hex>  <path>`")
	}
	h = strings.TrimPrefix(h, "sha256:")
	if !isHex64(h) {
		return Entry{}, errors.New("hash is not 64 lower-case hex digits")
	}
	return Entry{SHA256: h, Path: p}, nil
}

func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// Marshal returns the canonical text of the lock: parse then marshal reproduces the input bytes.
// Entries are written sorted by path, packages by name and test names lexically.
func (l *Lock) Marshal() ([]byte, error) {
	if l.Version != Version {
		return nil, fmt.Errorf("lockfile: unsupported version %d", l.Version)
	}
	if l.Wave < 0 {
		return nil, fmt.Errorf("lockfile: negative wave %d", l.Wave)
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "version: %d\nwave: %d\nfiles:\n", l.Version, l.Wave)
	if err := writeEntries(&b, l.Files); err != nil {
		return nil, err
	}
	b.WriteString("tests:\n")
	pkgs := append([]PkgTests(nil), l.Tests...)
	sort.Slice(pkgs, func(i, j int) bool { return pkgs[i].Pkg < pkgs[j].Pkg })
	for i, p := range pkgs {
		if i > 0 && pkgs[i-1].Pkg == p.Pkg {
			return nil, fmt.Errorf("lockfile: duplicate package %q", p.Pkg)
		}
		if p.Pkg == "" || strings.Contains(p.Pkg, ": ") || len(p.Names) == 0 {
			return nil, fmt.Errorf("lockfile: bad package entry %+v", p)
		}
		names := append([]string(nil), p.Names...)
		sort.Strings(names)
		for j, nm := range names {
			if nm == "" || strings.ContainsAny(nm, " \t\n") || (j > 0 && names[j-1] == nm) {
				return nil, fmt.Errorf("lockfile: bad or duplicate test name %q in %s", nm, p.Pkg)
			}
		}
		fmt.Fprintf(&b, "  %s: %s\n", p.Pkg, strings.Join(names, ", "))
	}
	b.WriteString("apisnap:\n")
	if err := writeEntries(&b, l.APISnap); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func writeEntries(b *bytes.Buffer, es []Entry) error {
	es = append([]Entry(nil), es...)
	sort.Slice(es, func(i, j int) bool { return es[i].Path < es[j].Path })
	for i, e := range es {
		if i > 0 && es[i-1].Path == e.Path {
			return fmt.Errorf("lockfile: duplicate path %q", e.Path)
		}
		if !isHex64(e.SHA256) || e.Path == "" || strings.ContainsAny(e.Path, "\n") {
			return fmt.Errorf("lockfile: bad entry %+v", e)
		}
		fmt.Fprintf(b, "  sha256:%s  %s\n", e.SHA256, e.Path)
	}
	return nil
}

// Test is one locked test: a module-relative package directory and an exact test name.
type Test struct {
	Pkg  string
	Name string
}

// TestList returns every locked test in lock order (packages sorted, names sorted).
func (l *Lock) TestList() []Test {
	var out []Test
	for _, p := range l.Tests {
		for _, n := range p.Names {
			out = append(out, Test{Pkg: p.Pkg, Name: n})
		}
	}
	return out
}

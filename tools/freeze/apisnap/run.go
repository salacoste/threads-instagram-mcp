// Package apisnap implements `freeze apisnap` (architecture section 14.5, check 5).
//
// Usage:
//
//	freeze apisnap [-check] [-list] [-repo dir] [-pkgs a,b/c]
//
// For each seam package internal/<p> it writes contracts/api/internal_<p with / as _>.txt: one line per
// exported API element, sorted bytewise, each line ending in "\n". Line formats:
//
//	const <Name> <type> = <exact value>
//	var <Name> <type>
//	func <Name><signature>
//	type <Name> struct | type <Name> interface | type <Name> <underlying> | type <Name> = <aliased>
//	field <Type>.<Name> <type>[ embedded][ <quoted tag>]
//	method (<receiver type>) <Name><signature>
//
// Types from other packages are qualified by their full import path. A seam package whose directory
// has no non-test Go files is skipped and named on stderr. With -check nothing is written; any
// difference to the committed file (additions included) prints a unified diff on stdout and exits 1.
// -list prints the seam package list and exits.
package apisnap

import (
	"bytes"
	"flag"
	"fmt"
	"go/types"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/pmezard/go-difflib/difflib"
	"golang.org/x/tools/go/packages"
)

// SeamPackages are the seam packages under internal/, in snapshot order (STORY-01-04 + W4/W6 IG seams).
var SeamPackages = []string{
	"domain", "errs", "ops", "confirm", "publish", "quota", "media",
	"meta/threads", "meta/instagram", "meta/instagram/dmwindow", "store", "clock", "idgen", "tools",
}

// Run executes the subcommand with the arguments that follow its name on the freeze command line.
// It returns the process exit code: 0 ok, 1 findings, 2 usage or internal error.
func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("freeze apisnap", flag.ContinueOnError)
	fs.SetOutput(stderr)
	check := fs.Bool("check", false, "compare with contracts/api/* instead of writing; exit 1 on any difference")
	list := fs.Bool("list", false, "print the seam package list and exit")
	repo := fs.String("repo", ".", "module root")
	pkgsFlag := fs.String("pkgs", "", "comma-separated packages relative to internal/ (default: the seam list)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "freeze apisnap: unexpected arguments %q\n", fs.Args())
		return 2
	}

	pkgs := SeamPackages
	if *pkgsFlag != "" {
		pkgs = nil
		for _, p := range strings.Split(*pkgsFlag, ",") {
			if p = strings.Trim(strings.TrimSpace(p), "/"); p != "" {
				pkgs = append(pkgs, p)
			}
		}
	}
	if *list {
		for _, p := range pkgs {
			fmt.Fprintf(stdout, "internal/%s\n", p)
		}
		return 0
	}

	var present []string
	for _, p := range pkgs {
		ok, err := hasGoFiles(filepath.Join(*repo, "internal", filepath.FromSlash(p)))
		if err != nil {
			fmt.Fprintf(stderr, "freeze apisnap: %v\n", err)
			return 2
		}
		if !ok {
			fmt.Fprintf(stderr, "freeze apisnap: skipped internal/%s (package does not exist)\n", p)
			continue
		}
		present = append(present, p)
	}
	if len(present) == 0 {
		return 0
	}

	snaps, err := generate(*repo, present)
	if err != nil {
		fmt.Fprintf(stderr, "freeze apisnap: %v\n", err)
		return 2
	}

	code := 0
	for _, p := range present {
		rel := SnapshotPath(p)
		path := filepath.Join(*repo, filepath.FromSlash(rel))
		got := snaps[p]
		if !*check {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				fmt.Fprintf(stderr, "freeze apisnap: %v\n", err)
				return 2
			}
			if err := os.WriteFile(path, got, 0o644); err != nil {
				fmt.Fprintf(stderr, "freeze apisnap: %v\n", err)
				return 2
			}
			continue
		}
		old, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			fmt.Fprintf(stderr, "freeze apisnap: %v\n", err)
			return 2
		}
		if bytes.Equal(old, got) {
			continue
		}
		code = 1
		d, err := difflib.GetUnifiedDiffString(difflib.UnifiedDiff{
			A:        splitLines(string(old)),
			B:        splitLines(string(got)),
			FromFile: rel,
			ToFile:   rel + " (generated)",
			Context:  1,
		})
		if err != nil {
			fmt.Fprintf(stderr, "freeze apisnap: diff: %v\n", err)
			return 2
		}
		if !strings.HasSuffix(d, "\n") {
			d += "\n"
		}
		io.WriteString(stdout, d)
	}
	return code
}

// splitLines splits s after each "\n". Unlike difflib.SplitLines it adds no empty last line, and
// a missing final newline is supplied so every diff line ends in "\n".
func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	lines := strings.SplitAfter(s, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	} else {
		lines[len(lines)-1] += "\n"
	}
	return lines
}

// SnapshotPath returns the slash-separated, repo-relative snapshot path of internal/<pkg>.
func SnapshotPath(pkg string) string {
	return "contracts/api/internal_" + strings.ReplaceAll(pkg, "/", "_") + ".txt"
}

// hasGoFiles reports whether dir holds at least one non-test .go file.
func hasGoFiles(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		n := e.Name()
		if !e.IsDir() && strings.HasSuffix(n, ".go") && !strings.HasSuffix(n, "_test.go") {
			return true, nil
		}
	}
	return false, nil
}

// generate type-checks ./internal/<p> for every p and returns the snapshot text per p.
func generate(repo string, pkgs []string) (map[string][]byte, error) {
	abs, err := filepath.Abs(repo)
	if err != nil {
		return nil, err
	}
	patterns := make([]string, len(pkgs))
	for i, p := range pkgs {
		patterns[i] = "./internal/" + p
	}
	cfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedTypes | packages.NeedModule,
		Dir:  abs,
	}
	loaded, err := packages.Load(cfg, patterns...)
	if err != nil {
		return nil, fmt.Errorf("load: %w", err)
	}
	var errs []string
	byDir := map[string]*packages.Package{}
	for _, lp := range loaded {
		for _, e := range lp.Errors {
			errs = append(errs, e.Error())
		}
		if lp.Module == nil || lp.Types == nil {
			continue
		}
		rel := strings.TrimPrefix(strings.TrimPrefix(lp.PkgPath, lp.Module.Path), "/")
		byDir[rel] = lp
	}
	if len(errs) > 0 {
		sort.Strings(errs)
		return nil, fmt.Errorf("package errors:\n  %s", strings.Join(errs, "\n  "))
	}
	out := map[string][]byte{}
	for _, p := range pkgs {
		lp, ok := byDir["internal/"+p]
		if !ok {
			return nil, fmt.Errorf("internal/%s: not loaded", p)
		}
		out[p] = Snapshot(lp.Types)
	}
	return out, nil
}

// Snapshot renders the exported API of pkg in the format described in the package doc.
func Snapshot(pkg *types.Package) []byte {
	qf := types.RelativeTo(pkg)
	ts := func(t types.Type) string { return types.TypeString(t, qf) }
	sig := func(s *types.Signature) string { return strings.TrimPrefix(ts(s), "func") }

	var lines []string
	scope := pkg.Scope()
	for _, name := range scope.Names() {
		obj := scope.Lookup(name)
		if !obj.Exported() {
			continue
		}
		switch o := obj.(type) {
		case *types.Const:
			lines = append(lines, fmt.Sprintf("const %s %s = %s", name, ts(o.Type()), o.Val().ExactString()))
		case *types.Var:
			lines = append(lines, fmt.Sprintf("var %s %s", name, ts(o.Type())))
		case *types.Func:
			lines = append(lines, fmt.Sprintf("func %s%s", name, sig(o.Type().(*types.Signature))))
		case *types.TypeName:
			lines = append(lines, typeLines(o, ts, sig)...)
		}
	}
	sort.Strings(lines)
	var b bytes.Buffer
	for _, l := range lines {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	return b.Bytes()
}

func typeLines(o *types.TypeName, ts func(types.Type) string, sig func(*types.Signature) string) []string {
	name := o.Name()
	if o.IsAlias() {
		return []string{fmt.Sprintf("type %s = %s", name, ts(types.Unalias(o.Type())))}
	}
	named, ok := o.Type().(*types.Named)
	if !ok {
		return []string{fmt.Sprintf("type %s %s", name, ts(o.Type().Underlying()))}
	}
	head := name
	if tp := named.TypeParams(); tp.Len() > 0 {
		parts := make([]string, tp.Len())
		for i := range tp.Len() {
			p := tp.At(i)
			parts[i] = p.Obj().Name() + " " + ts(p.Constraint())
		}
		head += "[" + strings.Join(parts, ", ") + "]"
	}

	var lines []string
	switch u := named.Underlying().(type) {
	case *types.Struct:
		lines = append(lines, "type "+head+" struct")
		for i := range u.NumFields() {
			f := u.Field(i)
			if !f.Exported() {
				continue
			}
			l := fmt.Sprintf("field %s.%s %s", name, f.Name(), ts(f.Type()))
			if f.Embedded() {
				l += " embedded"
			}
			if tag := u.Tag(i); tag != "" {
				l += " " + strconv.Quote(tag)
			}
			lines = append(lines, l)
		}
	case *types.Interface:
		lines = append(lines, "type "+head+" interface")
		for i := range u.NumMethods() {
			m := u.Method(i)
			if m.Exported() {
				lines = append(lines, fmt.Sprintf("method (%s) %s%s", name, m.Name(), sig(m.Type().(*types.Signature))))
			}
		}
		if !u.IsMethodSet() {
			lines = append(lines, fmt.Sprintf("constraint %s %s", name, ts(u)))
		}
	default:
		lines = append(lines, fmt.Sprintf("type %s %s", head, ts(u)))
	}
	for i := range named.NumMethods() {
		m := named.Method(i)
		if !m.Exported() {
			continue
		}
		s := m.Type().(*types.Signature)
		lines = append(lines, fmt.Sprintf("method (%s) %s%s", ts(s.Recv().Type()), m.Name(), sig(s)))
	}
	return lines
}

package lock

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/salacoste/threads-instagram-mcp/tools/freeze/lockfile"
)

// TestNames lists, per package directory, the tests declared in the frozen _test.go files among
// files: every Test* and Fuzz* func with the signature `go test` runs, and every t.Run with a
// string-literal name, as TestX/case (nested: TestX/case/sub). Names are rewritten the way the
// testing package reports them (spaces become '_', unprintable runes are escaped, "" is "#00").
//
// Files `go test ./...` never builds as part of the module are skipped: those under testdata/ or
// a directory starting with '.' or '_', those whose name starts with '.' or '_', and those in a
// nested module (a directory below the root with its own go.mod).
func TestNames(dir string, files []lockfile.Entry) ([]lockfile.PkgTests, error) {
	byPkg := map[string]map[string]bool{}
	nested := map[string]bool{}
	for _, e := range files {
		if !strings.HasSuffix(e.Path, "_test.go") || !goBuilds(e.Path) || inNestedModule(dir, e.Path, nested) {
			continue
		}
		names, err := fileTests(filepath.Join(dir, filepath.FromSlash(e.Path)))
		if err != nil {
			return nil, err
		}
		if len(names) == 0 {
			continue
		}
		pkg := path.Dir(e.Path)
		if byPkg[pkg] == nil {
			byPkg[pkg] = map[string]bool{}
		}
		for _, n := range names {
			byPkg[pkg][n] = true
		}
	}
	var out []lockfile.PkgTests
	for pkg, set := range byPkg {
		pt := lockfile.PkgTests{Pkg: pkg}
		for n := range set {
			pt.Names = append(pt.Names, n)
		}
		sort.Strings(pt.Names)
		out = append(out, pt)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Pkg < out[j].Pkg })
	return out, nil
}

// goBuilds reports whether the go tool would consider the file part of a package of the module.
func goBuilds(rel string) bool {
	for _, part := range strings.Split(rel, "/") {
		if part == "testdata" || strings.HasPrefix(part, ".") || strings.HasPrefix(part, "_") {
			return false
		}
	}
	return true
}

// inNestedModule reports whether a directory strictly between dir and the file holds a go.mod.
func inNestedModule(dir, rel string, cache map[string]bool) bool {
	for d := path.Dir(rel); d != "." && d != "/"; d = path.Dir(d) {
		has, ok := cache[d]
		if !ok {
			_, err := os.Stat(filepath.Join(dir, filepath.FromSlash(d), "go.mod"))
			has = err == nil
			cache[d] = has
		}
		if has {
			return true
		}
	}
	return false
}

func fileTests(p string) ([]string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", p, err)
	}
	testingName := ""
	for _, im := range f.Imports {
		if v, _ := strconv.Unquote(im.Path.Value); v == "testing" {
			testingName = "testing"
			if im.Name != nil {
				testingName = im.Name.Name
			}
		}
	}
	if testingName == "" || testingName == "_" {
		return nil, nil
	}
	c := collector{testing: testingName}
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Recv != nil || fd.Type.TypeParams != nil || fd.Type.Results != nil {
			continue
		}
		name := fd.Name.Name
		switch {
		case isTestName(name, "Test"):
			param, ok := c.singleParam(fd.Type, "T")
			if !ok {
				continue
			}
			c.add(name)
			if fd.Body != nil && param != "" && param != "_" {
				c.subtests(fd.Body, param, name)
			}
		case isTestName(name, "Fuzz"):
			if _, ok := c.singleParam(fd.Type, "F"); ok {
				c.add(name)
			}
		}
	}
	return c.names, nil
}

type collector struct {
	testing string // local name of the "testing" import ("." for a dot import)
	names   []string
	seen    map[string]bool
}

func (c *collector) add(n string) {
	if c.seen == nil {
		c.seen = map[string]bool{}
	}
	if !c.seen[n] {
		c.seen[n] = true
		c.names = append(c.names, n)
	}
}

// isTestingType reports whether e is *testing.<typ>.
func (c *collector) isTestingType(e ast.Expr, typ string) bool {
	star, ok := e.(*ast.StarExpr)
	if !ok {
		return false
	}
	switch x := star.X.(type) {
	case *ast.SelectorExpr:
		id, ok := x.X.(*ast.Ident)
		return ok && c.testing != "." && id.Name == c.testing && x.Sel.Name == typ
	case *ast.Ident:
		return c.testing == "." && x.Name == typ
	}
	return false
}

// singleParam checks that ft takes exactly one *testing.<typ> parameter and returns its name
// ("" when unnamed).
func (c *collector) singleParam(ft *ast.FuncType, typ string) (string, bool) {
	if ft.Params == nil || len(ft.Params.List) != 1 {
		return "", false
	}
	fld := ft.Params.List[0]
	if len(fld.Names) > 1 || !c.isTestingType(fld.Type, typ) {
		return "", false
	}
	if len(fld.Names) == 0 {
		return "", true
	}
	return fld.Names[0].Name, true
}

// subtests records the literal-named t.Run calls made on the *testing.T variable tv inside body.
func (c *collector) subtests(body ast.Node, tv, parent string) {
	ast.Inspect(body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.FuncLit:
			// A function literal that declares its own tv shadows ours; its calls are not ours.
			for _, fld := range x.Type.Params.List {
				for _, id := range fld.Names {
					if id.Name == tv {
						return false
					}
				}
			}
		case *ast.CallExpr:
			sel, ok := x.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Run" || len(x.Args) != 2 {
				return true
			}
			id, ok := sel.X.(*ast.Ident)
			if !ok || id.Name != tv {
				return true
			}
			lit, ok := x.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return false // non-literal name: neither it nor its subtests are listed
			}
			s, err := strconv.Unquote(lit.Value)
			if err != nil {
				return false
			}
			full := parent + "/" + rewrite(s)
			c.add(full)
			if fn, ok := x.Args[1].(*ast.FuncLit); ok {
				if p, ok := c.singleParam(fn.Type, "T"); ok && p != "" && p != "_" {
					c.subtests(fn.Body, p, full)
				}
			}
			return false
		}
		return true
	})
}

// isTestName matches the rule of cmd/go: the prefix, then the end or a rune that is not lower case.
func isTestName(name, prefix string) bool {
	if !strings.HasPrefix(name, prefix) {
		return false
	}
	if len(name) == len(prefix) {
		return true
	}
	r, _ := utf8.DecodeRuneInString(name[len(prefix):])
	return !unicode.IsLower(r)
}

// rewrite mirrors testing.rewrite and the empty-name rule of the testing package's matcher.
func rewrite(s string) string {
	if s == "" {
		return "#00"
	}
	b := make([]byte, 0, len(s))
	for _, r := range s {
		switch {
		case isSpace(r):
			b = append(b, '_')
		case !strconv.IsPrint(r):
			q := strconv.QuoteRune(r)
			b = append(b, q[1:len(q)-1]...)
		default:
			b = utf8.AppendRune(b, r)
		}
	}
	return string(b)
}

func isSpace(r rune) bool {
	if r < 0x2000 {
		switch r {
		case '\t', '\n', '\v', '\f', '\r', ' ', 0x85, 0xA0, 0x1680:
			return true
		}
		return false
	}
	if r <= 0x200a {
		return true
	}
	switch r {
	case 0x2028, 0x2029, 0x202f, 0x205f, 0x3000:
		return true
	}
	return false
}

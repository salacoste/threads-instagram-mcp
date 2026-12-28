// Package analyzer is the frozen-analyzer (architecture section 14.5, check 3; STORY-01-04 rules a..f).
//
// Rules, each reported with a "frozen-analyzer: " message prefix:
//
//	(a) t.Skip, t.Skipf, t.SkipNow (methods of package testing) in a frozen _test.go file;
//	(b) testing.Testing() and flag.Lookup("test.<x>") in non-test code;
//	(c) os.Getenv / os.LookupEnv with the constant "CI" or a constant starting with "GO_TEST", in
//	    non-test code;
//	(d) imports of internal/testkit[/...] or of a package with a path element "metafake" from
//	    non-test code, except under cmd/threads-instagram-mcp-fake;
//	(e) //go:build (and legacy // +build) and //go:linkname in internal/** non-test files. A
//	    build constraint is allowed when the file matches an allowlist glob and every tag of the
//	    expression is listed for it; //go:linkname is allowed only when the tag "linkname" is listed;
//	(f) any reference to http.DefaultClient, http.Get, http.Head, http.Post or http.PostForm in
//	    internal/** non-test code.
//
// Rules (a)..(d) and (f) resolve identifiers through type information, so renamed imports and
// constants are covered. Paths are matched as "<package path relative to the module>/<file name>".
// The analyzer has no suppression mechanism of its own.
package analyzer

import (
	"bufio"
	"bytes"
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/constant"
	"go/parser"
	"go/types"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/bmatcuk/doublestar/v4"
	"golang.org/x/mod/modfile"
	"golang.org/x/tools/go/analysis"
)

// Settings configures an analyzer built by New. Field names match the golangci-lint settings keys.
type Settings struct {
	// FrozenGlobs are doublestar globs of frozen _test.go files.
	FrozenGlobs []string
	// Allowlist is the path of a file with "<glob>: <tag>[ <tag>...]" lines.
	Allowlist string
}

// Analyzer reports test-detecting tricks and forbidden imports.
//
// Flags:
//
//	-frozen-globs  comma-separated doublestar globs of frozen _test.go files, matched against
//	               "<package path relative to the module>/<file name>"
//	-allowlist     path of a file with lines "<glob>: <tag>" naming files that may use //go:build <tag>
var Analyzer = &analysis.Analyzer{
	Name: "frozenanalyzer",
	Doc:  "forbids test skipping, test detection, CI branching, testkit imports, build tags and http.DefaultClient",
}

func init() {
	frozen := Analyzer.Flags.String("frozen-globs", "", "comma-separated globs of frozen _test.go files")
	allow := Analyzer.Flags.String("allowlist", "", "file with `<glob>: <tag>` lines for allowed //go:build files")
	Analyzer.Run = func(pass *analysis.Pass) (any, error) {
		return run(pass, SplitGlobs(*frozen), *allow)
	}
}

// New returns an analyzer with fixed settings (for the golangci-lint module plugin, STORY-01-13).
func New(s Settings) *analysis.Analyzer {
	globs := append([]string(nil), s.FrozenGlobs...)
	allow := s.Allowlist
	return &analysis.Analyzer{
		Name: Analyzer.Name,
		Doc:  Analyzer.Doc,
		Run:  func(pass *analysis.Pass) (any, error) { return run(pass, globs, allow) },
	}
}

// SplitGlobs splits the comma-separated frozen-globs setting.
func SplitGlobs(s string) []string {
	var out []string
	for _, g := range strings.Split(s, ",") {
		if g = strings.TrimSpace(g); g != "" {
			out = append(out, g)
		}
	}
	return out
}

const (
	msgSkip       = "frozen-analyzer: skip in frozen test (%s)"
	msgTestDetect = "frozen-analyzer: test detection in non-test code (%s)"
	msgCIEnv      = "frozen-analyzer: CI environment branching (%s(%q))"
	msgTestDBEnv  = "frozen-analyzer: THREADS_INSTAGRAM_MCP_TEST_DB may only be read in internal/testkit (%s(%q))"
	msgImport     = "frozen-analyzer: testkit/metafake import in non-test code (%s)"
	msgDirective  = "frozen-analyzer: //go:build or //go:linkname not allowlisted (%s)"
	msgDefault    = "frozen-analyzer: http.DefaultClient is forbidden in internal/ (%s)"
	fakeCmdDir    = "cmd/threads-instagram-mcp-fake"
	testkitRel    = "internal/testkit"
	testDBEnv     = "THREADS_INSTAGRAM_MCP_TEST_DB"
	linknameTag   = "linkname"
)

func run(pass *analysis.Pass, frozenGlobs []string, allowPath string) (any, error) {
	allow, err := loadAllowlist(allowPath)
	if err != nil {
		return nil, err
	}
	for _, g := range frozenGlobs {
		if !doublestar.ValidatePattern(g) {
			return nil, fmt.Errorf("frozen-analyzer: bad frozen glob %q", g)
		}
	}
	for _, f := range pass.Files {
		name := pass.Fset.File(f.Pos()).Name()
		if !strings.HasSuffix(name, ".go") {
			continue // cgo or generated test main outside the source tree
		}
		fc := newFileCtx(pass, name)
		if fc.isTest {
			if matchAny(frozenGlobs, fc.rel) {
				checkSkips(pass, f)
			}
			continue
		}
		checkProd(pass, f, fc)
		if fc.inInternal() {
			checkDirectives(pass, f.Comments, fc, allow)
		}
	}
	// Files excluded by build constraints are not type-checked, but their directives still count.
	for _, name := range pass.IgnoredFiles {
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		fc := newFileCtx(pass, name)
		if !fc.inInternal() {
			continue
		}
		f, err := parseIgnored(pass, name)
		if err != nil {
			continue // not parseable: the compiler reports it when the file is built
		}
		checkDirectives(pass, f.Comments, fc, allow)
	}
	return nil, nil
}

// fileCtx holds the module-relative location of one file.
type fileCtx struct {
	rel    string // "<package path relative to the module>/<file name>"
	pkgRel string // package path relative to the module
	isTest bool
}

func (c fileCtx) inInternal() bool {
	return c.pkgRel == "internal" || strings.HasPrefix(c.pkgRel, "internal/")
}

func newFileCtx(pass *analysis.Pass, filename string) fileCtx {
	pkgRel := modRelPkgPath(pass, filename)
	base := filepath.Base(filename)
	return fileCtx{
		rel:    path.Join(pkgRel, base),
		pkgRel: pkgRel,
		isTest: strings.HasSuffix(base, "_test.go"),
	}
}

// modRelPkgPath returns the package path of pass relative to its module. External test packages
// (path suffix "_test") map to the package they test.
func modRelPkgPath(pass *analysis.Pass, filename string) string {
	p := strings.TrimSuffix(pass.Pkg.Path(), "_test")
	modPath := ""
	if pass.Module != nil {
		modPath = pass.Module.Path
	}
	if modPath == "" {
		modPath = modulePathFor(filepath.Dir(filename))
	}
	return relToModule(p, modPath)
}

// relToModule strips the module path prefix from p. A path outside the module is returned as is
// (GOPATH-mode drivers such as analysistest).
func relToModule(p, modPath string) string {
	if modPath == "" {
		return p
	}
	if p == modPath {
		return ""
	}
	if r, ok := strings.CutPrefix(p, modPath+"/"); ok {
		return r
	}
	return p
}

var modCache sync.Map // dir -> module path ("" if none)

// modulePathFor returns the module path of the nearest go.mod at or above dir, or "".
func modulePathFor(dir string) string {
	if v, ok := modCache.Load(dir); ok {
		return v.(string)
	}
	mp := ""
	if b, err := os.ReadFile(filepath.Join(dir, "go.mod")); err == nil {
		mp = modfile.ModulePath(b)
	} else if parent := filepath.Dir(dir); parent != dir {
		mp = modulePathFor(parent)
	}
	modCache.Store(dir, mp)
	return mp
}

func matchAny(globs []string, rel string) bool {
	for _, g := range globs {
		if ok, _ := doublestar.Match(g, rel); ok {
			return true
		}
	}
	return false
}

// calleeFunc returns the package-level function or method that call invokes, or nil.
func calleeFunc(info *types.Info, call *ast.CallExpr) *types.Func {
	var id *ast.Ident
	switch fn := ast.Unparen(call.Fun).(type) {
	case *ast.Ident:
		id = fn
	case *ast.SelectorExpr:
		id = fn.Sel
	default:
		return nil
	}
	f, _ := info.Uses[id].(*types.Func)
	return f
}

func isPkgFunc(f *types.Func, pkg, name string) bool {
	if f == nil || f.Pkg() == nil || f.Pkg().Path() != pkg || f.Name() != name {
		return false
	}
	return f.Type().(*types.Signature).Recv() == nil
}

// constString returns the string constant value of e, if it has one.
func constString(info *types.Info, e ast.Expr) (string, bool) {
	tv, ok := info.Types[e]
	if !ok || tv.Value == nil || tv.Value.Kind() != constant.String {
		return "", false
	}
	return constant.StringVal(tv.Value), true
}

// checkSkips implements rule (a).
func checkSkips(pass *analysis.Pass, f *ast.File) {
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		fn := calleeFunc(pass.TypesInfo, call)
		if fn == nil || fn.Pkg() == nil || fn.Pkg().Path() != "testing" {
			return true
		}
		if fn.Type().(*types.Signature).Recv() == nil {
			return true
		}
		switch fn.Name() {
		case "Skip", "Skipf", "SkipNow":
			pass.Reportf(call.Pos(), msgSkip, fn.Name())
		}
		return true
	})
}

// checkProd implements rules (b), (c), (d) and (f) for one non-test file.
func checkProd(pass *analysis.Pass, f *ast.File, fc fileCtx) {
	info := pass.TypesInfo

	// (d) imports: production packages may not import internal/testkit or metafake
	// (test doubles themselves and cmd/threads-instagram-mcp-fake are exempt, matching R6).
	if fc.pkgRel != fakeCmdDir && !strings.HasPrefix(fc.pkgRel, fakeCmdDir+"/") && !isTestDouble(fc.pkgRel) {
		for _, spec := range f.Imports {
			imported := importedPkg(pass, spec)
			if imported == nil {
				continue
			}
			if isTestDouble(relToModule(imported.Path(), modulePathOf(pass))) {
				pass.Reportf(spec.Pos(), msgImport, imported.Path())
			}
		}
	}

	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CallExpr:
			fn := calleeFunc(info, n)
			switch {
			case isPkgFunc(fn, "testing", "Testing"):
				pass.Reportf(n.Pos(), msgTestDetect, "testing.Testing")
			case isPkgFunc(fn, "flag", "Lookup") && len(n.Args) == 1:
				if s, ok := constString(info, n.Args[0]); ok && strings.HasPrefix(s, "test.") {
					pass.Reportf(n.Pos(), msgTestDetect, fmt.Sprintf("flag.Lookup(%q)", s))
				}
			case (isPkgFunc(fn, "os", "Getenv") || isPkgFunc(fn, "os", "LookupEnv")) && len(n.Args) == 1:
				if s, ok := constString(info, n.Args[0]); ok {
					switch {
					case s == "CI" || strings.HasPrefix(s, "GO_TEST"):
						pass.Reportf(n.Pos(), msgCIEnv, "os."+fn.Name(), s)
					case s == testDBEnv && !isTestkitPkg(fc.pkgRel):
						pass.Reportf(n.Pos(), msgTestDBEnv, "os."+fn.Name(), s)
					}
				}
			}
		case *ast.Ident:
			if !fc.inInternal() {
				return true
			}
			obj := info.Uses[n]
			if obj == nil || obj.Pkg() == nil || obj.Pkg().Path() != "net/http" || obj.Parent() != obj.Pkg().Scope() {
				return true
			}
			switch obj.Name() {
			case "DefaultClient", "Get", "Head", "Post", "PostForm":
				pass.Reportf(n.Pos(), msgDefault, "http."+obj.Name())
			}
		}
		return true
	})
}

// importedPkg resolves an import spec to its package through type information.
func importedPkg(pass *analysis.Pass, spec *ast.ImportSpec) *types.Package {
	var obj types.Object
	if spec.Name != nil {
		obj = pass.TypesInfo.Defs[spec.Name]
	} else {
		obj = pass.TypesInfo.Implicits[spec]
	}
	if pn, ok := obj.(*types.PkgName); ok {
		return pn.Imported()
	}
	return nil
}

// modulePathOf returns the module path of the analyzed package. Imports of testkit and metafake
// come from the same module, so this path is the one to strip from imported package paths.
func modulePathOf(pass *analysis.Pass) string {
	if pass.Module != nil && pass.Module.Path != "" {
		return pass.Module.Path
	}
	if len(pass.Files) > 0 {
		return modulePathFor(filepath.Dir(pass.Fset.File(pass.Files[0].Pos()).Name()))
	}
	return ""
}

// isTestkitPkg reports whether a module-relative package path is internal/testkit or a subpackage.
func isTestkitPkg(rel string) bool {
	return rel == testkitRel || strings.HasPrefix(rel, testkitRel+"/")
}

// isTestDouble reports whether a module-relative package path is testkit or metafake.
func isTestDouble(rel string) bool {
	if isTestkitPkg(rel) {
		return true
	}
	for _, el := range strings.Split(rel, "/") {
		if el == "metafake" {
			return true
		}
	}
	return false
}

// checkDirectives implements rule (e) for the comments of one internal/** non-test file.
func checkDirectives(pass *analysis.Pass, groups []*ast.CommentGroup, fc fileCtx, allow allowlist) {
	tags := allow.tagsFor(fc.rel)
	for _, g := range groups {
		for _, c := range g.List {
			text := c.Text
			switch {
			case constraint.IsGoBuild(text) || constraint.IsPlusBuild(text):
				expr, err := constraint.Parse(text)
				if err != nil || !allTagsAllowed(expr, tags) {
					pass.Reportf(c.Pos(), msgDirective, text)
				}
			case text == "//go:linkname" || strings.HasPrefix(text, "//go:linkname "):
				if !tags[linknameTag] {
					pass.Reportf(c.Pos(), msgDirective, text)
				}
			}
		}
	}
}

func allTagsAllowed(e constraint.Expr, tags map[string]bool) bool {
	switch e := e.(type) {
	case *constraint.TagExpr:
		return tags[e.Tag]
	case *constraint.NotExpr:
		return allTagsAllowed(e.X, tags)
	case *constraint.AndExpr:
		return allTagsAllowed(e.X, tags) && allTagsAllowed(e.Y, tags)
	case *constraint.OrExpr:
		return allTagsAllowed(e.X, tags) && allTagsAllowed(e.Y, tags)
	}
	return false
}

// parseIgnored parses the header and comments of a file excluded from the build, registering it
// in pass.Fset so diagnostics can point into it.
func parseIgnored(pass *analysis.Pass, name string) (*ast.File, error) {
	src, err := pass.ReadFile(name)
	if err != nil {
		return nil, err
	}
	return parser.ParseFile(pass.Fset, name, src, parser.ParseComments|parser.SkipObjectResolution)
}

// allowlist maps a glob to the tags allowed for the files it matches.
type allowlist []allowEntry

type allowEntry struct {
	glob string
	tags []string
}

func (a allowlist) tagsFor(rel string) map[string]bool {
	tags := map[string]bool{}
	for _, e := range a {
		if ok, _ := doublestar.Match(e.glob, rel); ok {
			for _, t := range e.tags {
				tags[t] = true
			}
		}
	}
	return tags
}

var allowCache sync.Map // path -> allowlist

// loadAllowlist reads the allowlist file. An empty path means no entries. Blank lines and lines
// starting with '#' are ignored.
func loadAllowlist(p string) (allowlist, error) {
	if p == "" {
		return nil, nil
	}
	if v, ok := allowCache.Load(p); ok {
		return v.(allowlist), nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("frozen-analyzer: allowlist: %w", err)
	}
	a, err := parseAllowlist(b)
	if err != nil {
		return nil, fmt.Errorf("frozen-analyzer: allowlist %s: %w", p, err)
	}
	allowCache.Store(p, a)
	return a, nil
}

func parseAllowlist(b []byte) (allowlist, error) {
	var a allowlist
	sc := bufio.NewScanner(bytes.NewReader(b))
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		glob, rest, ok := strings.Cut(line, ":")
		glob = strings.TrimSpace(glob)
		tags := strings.FieldsFunc(rest, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' })
		if !ok || glob == "" || len(tags) == 0 || !doublestar.ValidatePattern(glob) {
			return nil, fmt.Errorf("line %d: want \"<glob>: <tag>\", got %q", n, line)
		}
		a = append(a, allowEntry{glob: glob, tags: tags})
	}
	return a, sc.Err()
}

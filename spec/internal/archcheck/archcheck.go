// Package archcheck implements the import-graph rules R1..R7 of STORY-01-06 (architecture section 5).
//
// It loads a Go module with go/packages (syntax and imports only, no type checking, so unresolved
// imports in a fixture module do not matter) and reports each violation with file:line.
// The rules are data-driven and shared by spec/arch_test.go, which runs them on the repository
// and on the planted-violation fixtures under spec/testdata/archbad/.
package archcheck

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/tools/go/packages"
)

// Rule names one import-graph rule.
type Rule string

const (
	R1 Rule = "R1" // domain and errs import nothing under internal/
	R2 Rule = "R2" // only mcpserver and transport import an MCP SDK
	R3 Rule = "R3" // Meta host literals only under internal/meta/** and only allowlisted ones there
	R4 Rule = "R4" // only internal/media/** imports minio-go
	R5 Rule = "R5" // confirm.Approval is built only inside internal/confirm
	R6 Rule = "R6" // testkit and metafake are imported only by tests and the fake binary
	R7 Rule = "R7" // no browser-automation or private-API client module in the module graph
	R8 Rule = "R8" // spec/mcp uses only the go-sdk client side and never mark3labs/mcp-go (STORY-01-11 AC7)
)

// AllRules lists the rules in order.
var AllRules = []Rule{R1, R2, R3, R4, R5, R6, R7, R8}

// Violation is one broken rule at a source position. File is slash-separated and relative to the module root.
type Violation struct {
	Rule    Rule
	File    string
	Line    int
	Message string
}

func (v Violation) String() string {
	return fmt.Sprintf("%s %s:%d: %s", v.Rule, v.File, v.Line, v.Message)
}

// MetaHostAllowlist is the set of host literals that internal/meta/** may contain (R3).
var MetaHostAllowlist = []string{
	"graph.threads.net", "threads.net", "graph.instagram.com", "api.instagram.com",
	"www.instagram.com", "graph.facebook.com", "www.facebook.com", "rupload.facebook.com",
}

// DeniedModules are substrings of module paths that must not appear in the module graph (R7).
var DeniedModules = []string{"chromedp", "playwright", "go-rod", "tebeka/selenium", "instagrapi"}

var (
	sdkPrefixes = []string{
		"github.com/modelcontextprotocol/go-sdk",
		"github.com/mark3labs/mcp-go",
	}
	minioPrefix = "github.com/minio/minio-go"
	hostPattern = regexp.MustCompile(`(?i)(?:[a-z0-9-]+\.)*(?:threads\.net|instagram\.com|facebook\.com)`)
)

// File is one parsed Go source file of the module.
type File struct {
	Rel    string // slash path relative to the module root
	IsTest bool
	AST    *ast.File
}

// Tree is a loaded module.
type Tree struct {
	Dir    string // absolute module root
	Module string // module path from go.mod
	Fset   *token.FileSet
	Files  []File // sorted by Rel
}

// Load parses every Go file of the module rooted at dir (test files included, build-tag variants merged).
func Load(dir string) (*Tree, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	cfg := &packages.Config{
		Mode:  packages.NeedName | packages.NeedFiles | packages.NeedCompiledGoFiles | packages.NeedSyntax | packages.NeedImports | packages.NeedModule,
		Dir:   abs,
		Fset:  fset,
		Tests: true,
	}
	pkgs, err := packages.Load(cfg, "./...")
	if err != nil {
		return nil, fmt.Errorf("archcheck: loading %s: %w", abs, err)
	}

	t := &Tree{Dir: abs, Fset: fset}
	seen := map[string]bool{}
	for _, p := range pkgs {
		if p.Module != nil && p.Module.Main && t.Module == "" {
			t.Module = p.Module.Path
		}
		for _, f := range p.Syntax {
			name := fset.File(f.Pos()).Name()
			rel, err := filepath.Rel(abs, name)
			if err != nil || strings.HasPrefix(rel, "..") {
				continue
			}
			rel = filepath.ToSlash(rel)
			if seen[rel] {
				continue
			}
			seen[rel] = true
			t.Files = append(t.Files, File{Rel: rel, IsTest: strings.HasSuffix(rel, "_test.go"), AST: f})
		}
	}
	if t.Module == "" || len(t.Files) == 0 {
		return nil, fmt.Errorf("archcheck: no Go files found under %s (module %q)", abs, t.Module)
	}
	sort.Slice(t.Files, func(i, j int) bool { return t.Files[i].Rel < t.Files[j].Rel })
	return t, nil
}

// Check runs one rule and returns its violations sorted by file and line.
func (t *Tree) Check(r Rule) ([]Violation, error) {
	var vs []Violation
	var err error
	switch r {
	case R1:
		vs = t.checkDomainErrsLeaf()
	case R2:
		vs = t.checkSDKImports()
	case R3:
		vs = t.checkMetaHosts()
	case R4:
		vs = t.checkMinio()
	case R5:
		vs = t.checkApproval()
	case R6:
		vs = t.checkTestkitImports()
	case R7:
		vs, err = t.checkDeniedModules()
	case R8:
		vs = t.checkSpecMCPSeam()
	default:
		return nil, fmt.Errorf("archcheck: unknown rule %q", r)
	}
	if err != nil {
		return nil, err
	}
	sort.Slice(vs, func(i, j int) bool {
		if vs[i].File != vs[j].File {
			return vs[i].File < vs[j].File
		}
		return vs[i].Line < vs[j].Line
	})
	return vs, nil
}

func (t *Tree) line(p token.Pos) int { return t.Fset.Position(p).Line }

func importPath(s *ast.ImportSpec) string {
	p, err := strconv.Unquote(s.Path.Value)
	if err != nil {
		return ""
	}
	return p
}

func inDir(rel, dir string) bool { return rel == dir || strings.HasPrefix(rel, dir+"/") }

// isProduction reports whether rel is code that is linked into the server binary or its tools
// (cmd and internal, minus test support).
func isProduction(f File) bool {
	if f.IsTest {
		return false
	}
	switch {
	case inDir(f.Rel, "cmd/threads-instagram-mcp-fake"):
		return false
	case inDir(f.Rel, "cmd"), inDir(f.Rel, "internal"):
		return !inDir(f.Rel, "internal/testkit")
	}
	return false
}

// R1: domain and errs import nothing under internal/ (test files excluded: they may use testkit).
func (t *Tree) checkDomainErrsLeaf() []Violation {
	var vs []Violation
	internalPrefix := t.Module + "/internal/"
	for _, f := range t.Files {
		if f.IsTest || !(inDir(f.Rel, "internal/domain") || inDir(f.Rel, "internal/errs")) {
			continue
		}
		for _, s := range f.AST.Imports {
			if p := importPath(s); strings.HasPrefix(p, internalPrefix) {
				vs = append(vs, Violation{R1, f.Rel, t.line(s.Pos()), fmt.Sprintf("%s imports %s; domain and errs must import nothing under internal/", path.Dir(f.Rel), p)})
			}
		}
	}
	return vs
}

// R2: production code outside internal/mcpserver and internal/transport does not import an MCP SDK.
func (t *Tree) checkSDKImports() []Violation {
	var vs []Violation
	for _, f := range t.Files {
		if !isProduction(f) || inDir(f.Rel, "internal/mcpserver") || inDir(f.Rel, "internal/transport") {
			continue
		}
		for _, s := range f.AST.Imports {
			p := importPath(s)
			for _, pre := range sdkPrefixes {
				if p == pre || strings.HasPrefix(p, pre+"/") {
					vs = append(vs, Violation{R2, f.Rel, t.line(s.Pos()), fmt.Sprintf("imports %s; only internal/mcpserver and internal/transport may import an MCP SDK", p)})
				}
			}
		}
	}
	return vs
}

// R3: Meta host literals only under internal/meta/**, and only allowlisted hosts there.
func (t *Tree) checkMetaHosts() []Violation {
	var vs []Violation
	for _, f := range t.Files {
		if !isProduction(f) {
			continue
		}
		inMeta := inDir(f.Rel, "internal/meta")
		ast.Inspect(f.AST, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			s, err := strconv.Unquote(lit.Value)
			if err != nil {
				return true
			}
			for _, host := range hostPattern.FindAllString(s, -1) {
				host = strings.ToLower(host)
				switch {
				case !inMeta:
					vs = append(vs, Violation{R3, f.Rel, t.line(lit.Pos()), fmt.Sprintf("Meta host %q outside internal/meta/**", host)})
				case !contains(MetaHostAllowlist, host):
					vs = append(vs, Violation{R3, f.Rel, t.line(lit.Pos()), fmt.Sprintf("Meta host %q is not on the allowlist", host)})
				}
			}
			return true
		})
	}
	return vs
}

// R4: only internal/media/** imports minio-go.
func (t *Tree) checkMinio() []Violation {
	var vs []Violation
	for _, f := range t.Files {
		if !isProduction(f) || inDir(f.Rel, "internal/media") {
			continue
		}
		for _, s := range f.AST.Imports {
			if p := importPath(s); p == minioPrefix || strings.HasPrefix(p, minioPrefix+"/") {
				vs = append(vs, Violation{R4, f.Rel, t.line(s.Pos()), fmt.Sprintf("imports %s; only internal/media/** may import an S3 client", p)})
			}
		}
	}
	return vs
}

// R5: outside internal/confirm there is no composite literal or conversion of confirm.Approval and no
// exported field or exported func result of that type. It looks at every file, tests included: a test
// obtains an Approval through the real channel (testkit.ApproveViaToolCode), never by building one.
// internal/testkit is exempt from the exported-result clause only, because ApproveViaToolCode returns one.
func (t *Tree) checkApproval() []Violation {
	var vs []Violation
	confirmPath := t.Module + "/internal/confirm"
	for _, f := range t.Files {
		if inDir(f.Rel, "internal/confirm") {
			continue
		}
		local := ""
		for _, s := range f.AST.Imports {
			if importPath(s) != confirmPath {
				continue
			}
			local = "confirm"
			if s.Name != nil {
				local = s.Name.Name
			}
		}
		if local == "" || local == "_" || local == "." {
			continue
		}
		isApproval := func(e ast.Expr) bool { return selectorIs(e, local, "Approval") }
		mentionsApproval := func(e ast.Expr) bool {
			found := false
			ast.Inspect(e, func(n ast.Node) bool {
				if x, ok := n.(ast.Expr); ok && isApproval(x) {
					found = true
				}
				return !found
			})
			return found
		}
		exemptResults := inDir(f.Rel, "internal/testkit")

		ast.Inspect(f.AST, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CompositeLit:
				if x.Type != nil && isApproval(x.Type) {
					vs = append(vs, Violation{R5, f.Rel, t.line(x.Pos()), "composite literal of confirm.Approval outside internal/confirm"})
				}
			case *ast.CallExpr:
				if isApproval(unparen(x.Fun)) {
					vs = append(vs, Violation{R5, f.Rel, t.line(x.Pos()), "conversion to confirm.Approval outside internal/confirm"})
				}
			case *ast.StructType:
				for _, fld := range x.Fields.List {
					if !mentionsApproval(fld.Type) {
						continue
					}
					for _, name := range fld.Names {
						if name.IsExported() {
							vs = append(vs, Violation{R5, f.Rel, t.line(name.Pos()), fmt.Sprintf("exported field %s holds a confirm.Approval", name.Name)})
						}
					}
				}
			case *ast.FuncDecl:
				if exemptResults || !x.Name.IsExported() || x.Type.Results == nil {
					break
				}
				for _, r := range x.Type.Results.List {
					if mentionsApproval(r.Type) {
						vs = append(vs, Violation{R5, f.Rel, t.line(x.Name.Pos()), fmt.Sprintf("exported func %s returns a confirm.Approval", x.Name.Name)})
						break
					}
				}
			}
			return true
		})
	}
	return vs
}

// R6: testkit and metafake are imported only by _test.go files, the fake binary, and each other.
func (t *Tree) checkTestkitImports() []Violation {
	var vs []Violation
	testkit := t.Module + "/internal/testkit"
	metafake := t.Module + "/metafake"
	for _, f := range t.Files {
		if f.IsTest || inDir(f.Rel, "cmd/threads-instagram-mcp-fake") ||
			inDir(f.Rel, "internal/testkit") || inDir(f.Rel, "metafake") {
			continue
		}
		for _, s := range f.AST.Imports {
			p := importPath(s)
			if p == testkit || strings.HasPrefix(p, testkit+"/") || p == metafake || strings.HasPrefix(p, metafake+"/") {
				vs = append(vs, Violation{R6, f.Rel, t.line(s.Pos()), fmt.Sprintf("non-test file imports %s", p)})
			}
		}
	}
	return vs
}

// R7: no module in `go list -m -json all` matches DeniedModules. The violation points at the first
// go.mod line that mentions the module path.
func (t *Tree) checkDeniedModules() ([]Violation, error) {
	cmd := exec.Command("go", "list", "-m", "-json", "all")
	cmd.Dir = t.Dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("archcheck: go list -m -json all in %s: %w\n%s", t.Dir, err, stderr.String())
	}
	goMod, _ := readFile(filepath.Join(t.Dir, "go.mod"))
	lines := strings.Split(goMod, "\n")

	var vs []Violation
	dec := json.NewDecoder(&stdout)
	for {
		var m struct{ Path string }
		if err := dec.Decode(&m); err == io.EOF {
			break
		} else if err != nil {
			return nil, fmt.Errorf("archcheck: decoding go list output: %w", err)
		}
		for _, denied := range DeniedModules {
			if !strings.Contains(strings.ToLower(m.Path), denied) {
				continue
			}
			line := 0
			for i, l := range lines {
				if strings.Contains(l, m.Path) {
					line = i + 1
					break
				}
			}
			vs = append(vs, Violation{R7, "go.mod", line, fmt.Sprintf("module %s matches denied pattern %q", m.Path, denied)})
		}
	}
	return vs, nil
}

func selectorIs(e ast.Expr, pkg, name string) bool {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == pkg && sel.Sel.Name == name
}

func unparen(e ast.Expr) ast.Expr {
	for {
		p, ok := e.(*ast.ParenExpr)
		if !ok {
			return e
		}
		e = p.X
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func readFile(p string) (string, error) {
	b, err := os.ReadFile(p)
	return string(b), err
}

// SDKServerSideNames are the go-sdk/mcp identifiers that belong to the server side (R8).
var SDKServerSideNames = []string{
	"NewServer", "Server", "ServerOptions", "ServerSession", "AddTool", "ServerTool",
	"NewStreamableHTTPHandler", "StreamableHTTPHandler", "NewSSEHandler", "SSEHandler",
}

// R8: files under spec/mcp (tests and helpers) never import mark3labs/mcp-go and never use a go-sdk
// server-side identifier. The client side (NewClient, ClientSession, transports) is allowed, because the
// L4 harness drives the server with a real client.
func (t *Tree) checkSpecMCPSeam() []Violation {
	var vs []Violation
	sdkMCP := "github.com/modelcontextprotocol/go-sdk/mcp"
	for _, f := range t.Files {
		if !inDir(f.Rel, "spec/mcp") {
			continue
		}
		local := ""
		for _, s := range f.AST.Imports {
			p := importPath(s)
			if p == sdkPrefixes[1] || strings.HasPrefix(p, sdkPrefixes[1]+"/") {
				vs = append(vs, Violation{R8, f.Rel, t.line(s.Pos()), fmt.Sprintf("imports %s; spec/mcp must not depend on a second SDK", p)})
			}
			if p == sdkMCP {
				local = "mcp"
				if s.Name != nil {
					local = s.Name.Name
				}
			}
		}
		if local == "" || local == "_" || local == "." {
			continue
		}
		ast.Inspect(f.AST, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == local && contains(SDKServerSideNames, sel.Sel.Name) {
				vs = append(vs, Violation{R8, f.Rel, t.line(sel.Pos()), fmt.Sprintf("uses go-sdk server-side %s.%s; spec/mcp may use only the client side", local, sel.Sel.Name)})
			}
			return true
		})
	}
	return vs
}

package spec_test

import (
	"go/ast"
	"go/token"
	"go/types"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"golang.org/x/tools/go/packages"

	"github.com/salacoste/threads-instagram-mcp/spec/internal/archcheck"
)

var (
	repoOnce sync.Once
	repoTree *archcheck.Tree
	repoErr  error
)

// loadRepo parses the repository once and shares it between the rule tests.
func loadRepo(t *testing.T) *archcheck.Tree {
	t.Helper()
	repoOnce.Do(func() { repoTree, repoErr = archcheck.Load("..") })
	if repoErr != nil {
		t.Fatalf("loading the repository: %v", repoErr)
	}
	return repoTree
}

func requireNoViolations(t *testing.T, r archcheck.Rule) {
	t.Helper()
	vs, err := loadRepo(t).Check(r)
	if err != nil {
		t.Fatalf("checking %s: %v", r, err)
	}
	for _, v := range vs {
		t.Errorf("%s", v)
	}
}

// T-01-06-1
// NFR-SEC-3
func TestImportGraph_DomainErrsLeaf(t *testing.T) {
	requireNoViolations(t, archcheck.R1)
}

// T-01-06-2
// NFR-SEC-3
func TestImportGraph_OnlyMcpserverTransportImportSDK(t *testing.T) {
	requireNoViolations(t, archcheck.R2)
}

// T-01-06-3
// NFR-SEC-3
func TestImportGraph_MetaHostsOnlyInMetaAllowlisted(t *testing.T) {
	requireNoViolations(t, archcheck.R3)
}

// T-01-06-4
// NFR-SEC-3
func TestImportGraph_S3ClientOnlyInMedia(t *testing.T) {
	requireNoViolations(t, archcheck.R4)
}

// T-01-06-5
// FR-034 AC1
func TestImportGraph_ApprovalBuiltOnlyInConfirm(t *testing.T) {
	requireNoViolations(t, archcheck.R5)
}

// T-01-06-6
// NFR-SEC-3
func TestImportGraph_TestkitMetafakeOnlyFromTests(t *testing.T) {
	requireNoViolations(t, archcheck.R6)
}

// T-01-06-7
// NFR-COMP-1
func TestImportGraph_NoBrowserAutomationModules(t *testing.T) {
	requireNoViolations(t, archcheck.R7)
}

// T-01-06-8
// NFR-SEC-3
func TestImportGraph_RulesDetectViolations(t *testing.T) {
	// Expected positions are written by hand from the fixture sources under spec/testdata/archbad.
	type pos struct {
		file string
		line int
	}
	cases := []struct {
		rule archcheck.Rule
		want []pos
	}{
		{archcheck.R1, []pos{{"internal/domain/domain.go", 4}}},
		{archcheck.R2, []pos{{"internal/tools/tools.go", 4}, {"internal/tools/tools.go", 5}}},
		{archcheck.R3, []pos{{"internal/meta/client.go", 6}, {"internal/tools/hosts.go", 5}}},
		{archcheck.R4, []pos{{"internal/tools/s3.go", 4}}},
		{archcheck.R5, []pos{
			{"internal/tools/forge.go", 8},
			{"internal/tools/forge.go", 12},
			{"internal/tools/forge.go", 14},
			{"internal/tools/forge.go", 16},
		}},
		{archcheck.R6, []pos{{"internal/tools/bad.go", 4}, {"internal/tools/bad.go", 5}}},
		{archcheck.R7, []pos{{"go.mod", 5}}},
		{archcheck.R8, []pos{
			{"spec/mcp/bad_test.go", 6},
			{"spec/mcp/bad_test.go", 12},
			{"spec/mcp/bad_test.go", 13},
			{"spec/mcp/bad_test.go", 14},
		}},
	}
	for _, tc := range cases {
		t.Run(string(tc.rule), func(t *testing.T) {
			dir := filepath.Join("testdata", "archbad", strings.ToLower(string(tc.rule)))
			tree, err := archcheck.Load(dir)
			if err != nil {
				t.Fatalf("loading fixture %s: %v", dir, err)
			}
			got, err := tree.Check(tc.rule)
			if err != nil {
				t.Fatalf("checking %s on %s: %v", tc.rule, dir, err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("%s: got %d violations, want %d:\n%s", tc.rule, len(got), len(tc.want), joinViolations(got))
			}
			for i, w := range tc.want {
				g := got[i]
				if g.Rule != tc.rule || g.File != w.file || g.Line != w.line {
					t.Errorf("%s violation %d = %s %s:%d, want %s %s:%d", tc.rule, i, g.Rule, g.File, g.Line, tc.rule, w.file, w.line)
				}
			}
		})
	}
}

// T-01-11-7
// FR-002 AC4
func TestImportGraph_SpecMCPUsesOnlySeam(t *testing.T) {
	requireNoViolations(t, archcheck.R8)
}

// T-16-06-19
// FR-112 AC1
func TestImportGraph_IGPublishOnlyFromExecutor(t *testing.T) {
	absRoot, err := filepath.Abs("..")
	if err != nil {
		t.Fatalf("abs root: %v", err)
	}
	fset := token.NewFileSet()
	cfg := &packages.Config{
		Mode: packages.NeedName |
			packages.NeedFiles |
			packages.NeedCompiledGoFiles |
			packages.NeedSyntax |
			packages.NeedTypes |
			packages.NeedTypesInfo |
			packages.NeedModule,
		Dir:  absRoot,
		Fset: fset,
	}
	pkgs, err := packages.Load(cfg, "./internal/...", "./cmd/...")
	if err != nil {
		t.Fatalf("packages.Load: %v", err)
	}

	const igPkgSuffix = "/internal/meta/instagram"
	publishCallsInPublishPkg := 0
	createCallsInPublishPkg := 0

	for _, pkg := range pkgs {
		if pkg.TypesInfo == nil {
			continue
		}
		if strings.HasSuffix(pkg.PkgPath, igPkgSuffix) ||
			strings.HasSuffix(pkg.PkgPath, "/internal/app") ||
			strings.HasSuffix(pkg.PkgPath, "/internal/testkit") ||
			strings.Contains(pkg.PkgPath, "/cmd/threads-instagram-mcp-fake") {
			continue
		}
		inPublish := strings.HasSuffix(pkg.PkgPath, "/internal/publish")

		for _, file := range pkg.Syntax {
			pos := fset.Position(file.Pos())
			if strings.HasSuffix(pos.Filename, "_test.go") {
				continue
			}
			rel, _ := filepath.Rel(absRoot, pos.Filename)
			rel = filepath.ToSlash(rel)

			ast.Inspect(file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				methodName := sel.Sel.Name
				if methodName != "Publish" && methodName != "CreateContainer" {
					return true
				}
				selection := pkg.TypesInfo.Selections[sel]
				if selection == nil {
					return true
				}
				recv := selection.Recv()
				if !isIGPublisherType(recv, igPkgSuffix) {
					return true
				}
				if inPublish {
					if methodName == "Publish" {
						publishCallsInPublishPkg++
					} else {
						createCallsInPublishPkg++
					}
					return true
				}
				line := fset.Position(sel.Pos()).Line
				t.Errorf("%s:%d: calls instagram.%s outside internal/publish", rel, line, methodName)
				return true
			})
		}
	}

	if publishCallsInPublishPkg == 0 {
		t.Errorf("no call site to instagram.Publisher.Publish found in internal/publish")
	}
	if createCallsInPublishPkg == 0 {
		t.Errorf("no call site to instagram.Publisher.CreateContainer found in internal/publish")
	}
}

func isIGPublisherType(t types.Type, igPkgSuffix string) bool {
	if ptr, ok := t.(*types.Pointer); ok {
		t = ptr.Elem()
	}
	named, ok := t.(*types.Named)
	if !ok {
		return false
	}
	obj := named.Obj()
	if obj == nil || obj.Pkg() == nil {
		return false
	}
	if !strings.HasSuffix(obj.Pkg().Path(), igPkgSuffix) {
		return false
	}
	return obj.Name() == "Publisher" || obj.Name() == "HTTPClient"
}

func joinViolations(vs []archcheck.Violation) string {
	var b strings.Builder
	for _, v := range vs {
		b.WriteString("  " + v.String() + "\n")
	}
	return b.String()
}

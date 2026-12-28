// Package repotest builds throwaway git repositories for freeze tests (frozen lane).
//
// New creates a repo in t.TempDir() with a baseline tree, a spec/FROZEN.lock computed here
// (independently of the freeze tool), and a baseline commit signed by a throwaway SSH key.
// Keys are generated with ssh-keygen in the temp dir; no real key is ever read.
package repotest

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/bmatcuk/doublestar/v4"
)

// Globs is spec/frozen.globs of architecture section 14.5, in order.
var Globs = []string{
	"spec/**",
	"metafake/**",
	"testdata/fixtures/**",
	"contracts/api/**",
	"internal/testkit/**",
	"internal/**/*_test.go",
	"tools/freeze/**",
	".golangci.yml",
	".github/workflows/**",
	"CODEOWNERS",
}

// Signer says which key signs a commit.
type Signer int

const (
	// Unsigned makes the commit without a signature.
	Unsigned Signer = iota
	// Owner signs with the key listed in spec/allowed_signers.
	Owner
	// Foreign signs with a valid key that is NOT in spec/allowed_signers.
	Foreign
)

// BaselineCodeowners covers every glob of Globs.
const BaselineCodeowners = `/spec/** @owner
/metafake/** @owner
/testdata/** @owner
/contracts/** @owner
/internal/testkit/** @owner
/internal/**/*_test.go @owner
/tools/freeze/** @owner
/.github/** @owner
/CODEOWNERS @owner
/.golangci.yml @owner
`

// Repo is a temp git repository.
type Repo struct {
	Dir string

	t          testing.TB
	ownerKey   string
	foreignKey string
}

// New creates the repo, writes the baseline tree and lock, and makes one commit signed by Owner.
// It needs git >= 2.34 and ssh-keygen on PATH.
func New(t testing.TB) *Repo {
	t.Helper()
	for _, bin := range []string{"git", "ssh-keygen"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Fatalf("repotest: %s not found on PATH: %v", bin, err)
		}
	}
	// Isolate from the developer's git configuration (global signing settings, hooks).
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")

	root := t.TempDir()
	r := &Repo{Dir: filepath.Join(root, "repo"), t: t}
	keys := filepath.Join(root, "keys")
	for _, d := range []string{r.Dir, keys} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r.ownerKey = filepath.Join(keys, "owner")
	r.foreignKey = filepath.Join(keys, "foreign")
	r.keygen(r.ownerKey, "owner@example.test")
	r.keygen(r.foreignKey, "foreign@example.test")

	r.Git("init", "-q", "-b", "main")

	pub, err := os.ReadFile(r.ownerKey + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	r.Write("spec/allowed_signers", "owner@example.test "+strings.TrimSpace(string(pub))+"\n")
	r.Write("spec/frozen.globs", strings.Join(Globs, "\n")+"\n")
	r.Write("spec/OWNER", "@owner\n")
	r.Write("spec/arch_test.go", "package spec_test\n")
	r.Write("internal/ops/ops_test.go", "package ops_test\n\n// baseline frozen test file\n")
	r.Write("internal/ops/ops.go", "package ops\n")
	r.Write("internal/testkit/clock.go", "package testkit\n")
	r.Write("metafake/fake.go", "package metafake\n")
	r.Write("testdata/fixtures/threads/me.json", "{}\n")
	r.Write("contracts/api/internal_ops.txt", "func New() *T\n")
	r.Write("tools/freeze/main.go", "package main\n")
	r.Write(".github/workflows/ci.yml", "name: ci\n")
	r.Write(".golangci.yml", "version: \"2\"\n")
	r.Write("CODEOWNERS", BaselineCodeowners)
	r.Write("go.mod", "module example.test/repo\n\ngo 1.22\n")
	r.RegenerateLock(7)
	r.Commit("wave 7 lock", Owner)
	return r
}

func (r *Repo) keygen(path, comment string) {
	r.t.Helper()
	out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", comment, "-f", path).CombinedOutput()
	if err != nil {
		r.t.Fatalf("repotest: ssh-keygen: %v\n%s", err, out)
	}
}

// Git runs git in the repo and returns trimmed stdout. It fails the test on error.
func (r *Repo) Git(args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = r.Dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("repotest: git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// Write creates or replaces a file (slash-separated path relative to the repo root).
func (r *Repo) Write(rel, content string) {
	r.t.Helper()
	p := filepath.Join(r.Dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

// Read returns a file's content.
func (r *Repo) Read(rel string) string {
	r.t.Helper()
	b, err := os.ReadFile(filepath.Join(r.Dir, filepath.FromSlash(rel)))
	if err != nil {
		r.t.Fatal(err)
	}
	return string(b)
}

// Remove deletes a file.
func (r *Repo) Remove(rel string) {
	r.t.Helper()
	if err := os.Remove(filepath.Join(r.Dir, filepath.FromSlash(rel))); err != nil {
		r.t.Fatal(err)
	}
}

// Head returns the full SHA of HEAD.
func (r *Repo) Head() string { return r.Git("rev-parse", "HEAD") }

// Commit stages everything and commits with the given signer. It returns the new commit SHA.
func (r *Repo) Commit(msg string, s Signer) string {
	r.t.Helper()
	r.Git("add", "-A")
	args := []string{"-c", "user.name=Test", "-c", "user.email=owner@example.test"}
	switch s {
	case Unsigned:
		args = append(args, "-c", "commit.gpgsign=false", "commit", "-q", "-m", msg)
	case Owner, Foreign:
		key := r.ownerKey
		if s == Foreign {
			key = r.foreignKey
		}
		args = append(args, "-c", "gpg.format=ssh", "-c", "user.signingkey="+key, "commit", "-q", "-S", "-m", msg)
	}
	r.Git(args...)
	return r.Head()
}

// RegenerateLock rewrites spec/FROZEN.lock for the current tree. It is a plain re-implementation
// of the format in architecture section 14.5, so tests do not depend on `freeze lock`.
func (r *Repo) RegenerateLock(wave int) {
	r.t.Helper()
	var files, snaps []string
	err := filepath.WalkDir(r.Dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return fs.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(r.Dir, p)
		rel = filepath.ToSlash(rel)
		if rel == "spec/FROZEN.lock" {
			return nil
		}
		for _, g := range Globs {
			if ok, _ := doublestar.Match(g, rel); ok {
				b, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				sum := sha256.Sum256(b)
				line := fmt.Sprintf("  sha256:%s  %s", hex.EncodeToString(sum[:]), rel)
				files = append(files, line)
				if ok, _ := doublestar.Match("contracts/api/*.txt", rel); ok {
					snaps = append(snaps, line)
				}
				break
			}
		}
		return nil
	})
	if err != nil {
		r.t.Fatal(err)
	}
	byPath := func(l []string) {
		sort.Slice(l, func(i, j int) bool {
			return l[i][strings.LastIndex(l[i], "  ")+2:] < l[j][strings.LastIndex(l[j], "  ")+2:]
		})
	}
	byPath(files)
	byPath(snaps)
	var b strings.Builder
	fmt.Fprintf(&b, "version: 1\nwave: %d\nfiles:\n%s\ntests:\n  internal/ops: TestOps\napisnap:\n%s\n",
		wave, strings.Join(files, "\n"), strings.Join(snaps, "\n"))
	r.Write("spec/FROZEN.lock", b.String())
}

// RunGit is like Git but returns the error instead of failing the test.
func RunGit(r *Repo, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = r.Dir
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

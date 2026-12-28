// Package verify implements `freeze verify` (STORY-01-02, architecture section 14.5 checks 1 and 6).
//
//	freeze verify [--repo DIR] [--allowed-signers-ref REF]
//
// DIR (default ".") must be the top level of a git work tree. verify checks the tree against the
// committed spec/FROZEN.lock (the version at HEAD) and prints one line per problem:
//
//	MODIFIED <path>              a frozen file differs from its hash (also: the work-tree
//	                             spec/FROZEN.lock differs from the committed one)
//	ADDED <path>                 a file matches spec/frozen.globs but is not in the lock
//	DELETED <path>               a locked file is gone
//	UNSIGNED-LOCK <commit>       the last commit that touched spec/FROZEN.lock has no good
//	                             signature by a key in spec/allowed_signers
//	CODEOWNERS-UNCOVERED <glob>  no CODEOWNERS line with an owner covers the frozen glob
//
// File lines come first, sorted by path, then UNSIGNED-LOCK, then CODEOWNERS lines in glob order.
// The signature check runs `git verify-commit` with gpg.format=ssh and
// gpg.ssh.allowedSignersFile=spec/allowed_signers; it cannot be turned off.
// Exit code: 0 ok, 1 findings, 2 usage or internal error (including a missing or uncommitted lock).
package verify

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/tools/freeze/lock"
	"github.com/salacoste/threads-instagram-mcp/tools/freeze/lockfile"
)

const allowedSigners = "spec/allowed_signers"

// Options configures CheckWithOptions.
type Options struct {
	// AllowedSignersRef, when non-empty, reads spec/allowed_signers from that git ref
	// (via `git show <ref>:spec/allowed_signers`) instead of the working tree.
	AllowedSignersRef string
}

// Run executes the subcommand with the arguments that follow its name on the freeze command line.
// It returns the process exit code: 0 ok, 1 findings, 2 usage or internal error.
func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("freeze verify", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repo := fs.String("repo", ".", "repository root (top level of a git work tree)")
	allowedSignersRef := fs.String("allowed-signers-ref", "", "git ref to read spec/allowed_signers from (default: working tree)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "freeze verify: unexpected arguments %q\n", fs.Args())
		return 2
	}
	findings, err := CheckWithOptions(*repo, Options{AllowedSignersRef: *allowedSignersRef})
	if err != nil {
		fmt.Fprintf(stderr, "freeze verify: %v\n", err)
		return 2
	}
	for _, f := range findings {
		fmt.Fprintln(stdout, f)
	}
	if len(findings) > 0 {
		return 1
	}
	return 0
}

// Check runs every verify check on the repo at dir and returns the findings.
func Check(dir string) ([]string, error) {
	return CheckWithOptions(dir, Options{})
}

// CheckWithOptions runs every verify check on the repo at dir with the given options.
func CheckWithOptions(dir string, opts Options) ([]string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if _, err := git(dir, "rev-parse", "--verify", "-q", "HEAD^{commit}"); err != nil {
		return nil, fmt.Errorf("%s is not a git work tree with a commit: %w", dir, err)
	}
	if prefix, err := git(dir, "rev-parse", "--show-prefix"); err != nil || strings.TrimSpace(string(prefix)) != "" {
		return nil, fmt.Errorf("%s is not the top level of its git work tree", dir)
	}
	committed, err := git(dir, "show", "HEAD:"+lock.LockPath)
	if err != nil {
		return nil, fmt.Errorf("%s is not committed at HEAD: %w", lock.LockPath, err)
	}
	locked, err := lockfile.Parse(bytes.NewReader(committed))
	if err != nil {
		return nil, err
	}
	globs, err := lock.ReadGlobs(dir)
	if err != nil {
		return nil, err
	}

	// 1. Hashes.
	type problem struct{ kind, path string }
	var probs []problem
	current, err := lock.FrozenFiles(dir, globs)
	if err != nil {
		return nil, err
	}
	want := map[string]string{}
	for _, e := range locked.Files {
		want[e.Path] = e.SHA256
	}
	have := map[string]bool{}
	for _, e := range current {
		have[e.Path] = true
		switch sum, ok := want[e.Path]; {
		case !ok:
			probs = append(probs, problem{"ADDED", e.Path})
		case sum != e.SHA256:
			probs = append(probs, problem{"MODIFIED", e.Path})
		}
	}
	for _, e := range locked.Files {
		if !have[e.Path] {
			probs = append(probs, problem{"DELETED", e.Path})
		}
	}
	work, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(lock.LockPath)))
	if err != nil || !bytes.Equal(work, committed) {
		probs = append(probs, problem{"MODIFIED", lock.LockPath})
	}
	sort.SliceStable(probs, func(i, j int) bool { return probs[i].path < probs[j].path })
	var out []string
	for _, p := range probs {
		out = append(out, p.kind+" "+p.path)
	}

	// 2. Owner signature on the last lock commit.
	sha, err := git(dir, "log", "-1", "--format=%H", "HEAD", "--", lock.LockPath)
	if err != nil {
		return nil, err
	}
	lockCommit := strings.TrimSpace(string(sha))
	if lockCommit == "" {
		return nil, errors.New("no commit touches " + lock.LockPath)
	}
	if !ownerSigned(dir, lockCommit, opts.AllowedSignersRef) {
		out = append(out, "UNSIGNED-LOCK "+lockCommit)
	}

	// 3. CODEOWNERS coverage.
	for _, g := range Uncovered(dir, globs) {
		out = append(out, "CODEOWNERS-UNCOVERED "+g)
	}
	return out, nil
}

// ownerSigned reports whether commit carries a good SSH signature by a key in spec/allowed_signers
// (from the working tree when allowedSignersRef is empty, or from `git show <ref>:spec/allowed_signers`).
func ownerSigned(dir, commit, allowedSignersRef string) bool {
	var signers string
	if allowedSignersRef != "" {
		if strings.HasPrefix(allowedSignersRef, "-") {
			return false
		}
		content, err := git(dir, "show", allowedSignersRef+":"+allowedSigners)
		if err != nil {
			return false
		}
		f, err := os.CreateTemp("", "freeze-allowed-signers-*")
		if err != nil {
			return false
		}
		signers = f.Name()
		defer os.Remove(signers)
		if _, err := f.Write(content); err != nil {
			_ = f.Close()
			return false
		}
		if err := f.Close(); err != nil {
			return false
		}
	} else {
		signers = filepath.Join(dir, filepath.FromSlash(allowedSigners))
		if fi, err := os.Lstat(signers); err != nil || !fi.Mode().IsRegular() {
			return false
		}
	}
	cfg := []string{
		"-c", "gpg.format=ssh",
		"-c", "gpg.ssh.program=ssh-keygen",
		"-c", "gpg.ssh.allowedSignersFile=" + signers,
	}
	if _, err := git(dir, append(cfg, "verify-commit", commit)...); err != nil {
		return false
	}
	// verify-commit already fails on a bad or untrusted signature; %G? = G double-checks that the
	// key was found in allowed_signers.
	st, err := git(dir, append(cfg, "log", "-1", "--format=%G?", commit)...)
	return err == nil && strings.TrimSpace(string(st)) == "G"
}

func git(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var errb bytes.Buffer
	cmd.Stderr = &errb
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return out, nil
}

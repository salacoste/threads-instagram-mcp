package lock

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/salacoste/threads-instagram-mcp/tools/freeze/lockfile"
)

// Repo-relative paths of the lock inputs and output.
const (
	GlobsPath = "spec/frozen.globs"
	LockPath  = "spec/FROZEN.lock"
	apisnapGl = "contracts/api/*.txt"
)

// ReadGlobs reads spec/frozen.globs of the repo at dir. Empty lines and '#' lines are ignored.
// A missing or empty file, or an invalid pattern, is an error.
func ReadGlobs(dir string) ([]string, error) {
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(GlobsPath)))
	if err != nil {
		return nil, err
	}
	var globs []string
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		g := strings.TrimSpace(sc.Text())
		if g == "" || strings.HasPrefix(g, "#") {
			continue
		}
		if !doublestar.ValidatePattern(g) || strings.HasPrefix(g, "/") {
			return nil, fmt.Errorf("%s: invalid glob %q", GlobsPath, g)
		}
		globs = append(globs, g)
	}
	if len(globs) == 0 {
		return nil, fmt.Errorf("%s is empty", GlobsPath)
	}
	return globs, nil
}

// Matches reports whether the slash-separated repo-relative path matches one of globs.
func Matches(globs []string, rel string) bool {
	for _, g := range globs {
		if ok, _ := doublestar.Match(g, rel); ok {
			return true
		}
	}
	return false
}

// FrozenFiles hashes every file of the tree at dir that matches globs, except spec/FROZEN.lock.
// The result is sorted by path. See candidates for which files make up the tree.
func FrozenFiles(dir string, globs []string) ([]lockfile.Entry, error) {
	paths, err := candidates(dir)
	if err != nil {
		return nil, err
	}
	var out []lockfile.Entry
	for _, rel := range paths {
		if rel == LockPath || !Matches(globs, rel) {
			continue
		}
		sum, ok, err := hashPath(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, lockfile.Entry{SHA256: sum, Path: rel})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// candidates lists the repo-relative files of the tree at dir. When dir is the top level of a git
// work tree, the tree is what git sees: tracked files plus untracked files that are not ignored
// (`git ls-files -co --exclude-standard`), so local build output and agent state stay out.
// Otherwise every file under dir is listed, except .git entries. Symlinks are never followed.
func candidates(dir string) ([]string, error) {
	if isGitTop(dir) {
		cmd := exec.Command("git", "ls-files", "-co", "--exclude-standard", "-z")
		cmd.Dir = dir
		var errb bytes.Buffer
		cmd.Stderr = &errb
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("git ls-files: %v: %s", err, strings.TrimSpace(errb.String()))
		}
		seen := map[string]bool{}
		var paths []string
		for _, p := range strings.Split(string(out), "\x00") {
			if p == "" || seen[p] {
				continue
			}
			seen[p] = true
			paths = append(paths, p)
		}
		sort.Strings(paths)
		return paths, nil
	}
	var paths []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == ".git" && p != dir {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		paths = append(paths, filepath.ToSlash(rel))
		return nil
	})
	sort.Strings(paths)
	return paths, err
}

func isGitTop(dir string) bool {
	cmd := exec.Command("git", "rev-parse", "--show-toplevel")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	top, err1 := filepath.EvalSymlinks(strings.TrimSpace(string(out)))
	abs, err2 := filepath.Abs(dir)
	if err1 != nil || err2 != nil {
		return false
	}
	abs, err2 = filepath.EvalSymlinks(abs)
	return err2 == nil && top == abs
}

// hashPath returns the sha256 of a regular file, or of the link text of a symlink (the link is not
// followed). ok is false for anything else, and for a path that no longer exists.
func hashPath(p string) (sum string, ok bool, err error) {
	fi, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	h := sha256.New()
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		target, err := os.Readlink(p)
		if err != nil {
			return "", false, err
		}
		io.WriteString(h, target)
	case fi.Mode().IsRegular():
		f, err := os.Open(p)
		if err != nil {
			return "", false, err
		}
		_, err = io.Copy(h, f)
		f.Close()
		if err != nil {
			return "", false, err
		}
	default:
		return "", false, nil
	}
	return hex.EncodeToString(h.Sum(nil)), true, nil
}

// Build computes the lock of the repo at dir for the given wave.
func Build(dir string, wave int) (*lockfile.Lock, error) {
	globs, err := ReadGlobs(dir)
	if err != nil {
		return nil, err
	}
	files, err := FrozenFiles(dir, globs)
	if err != nil {
		return nil, err
	}
	l := &lockfile.Lock{Version: lockfile.Version, Wave: wave, Files: files}
	for _, e := range files {
		if ok, _ := doublestar.Match(apisnapGl, e.Path); ok {
			l.APISnap = append(l.APISnap, e)
		}
	}
	l.Tests, err = TestNames(dir, files)
	if err != nil {
		return nil, err
	}
	return l, nil
}

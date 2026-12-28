package lockfile

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ReadFile opens and parses the lock at path.
func ReadFile(path string) (*Lock, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	l, err := Parse(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return l, nil
}

// ModuleForLock returns the module path declared by the nearest go.mod in the directory of the
// lock file or one of its parents.
func ModuleForLock(lockPath string) (string, error) {
	dir, err := filepath.Abs(filepath.Dir(lockPath))
	if err != nil {
		return "", err
	}
	for {
		p := filepath.Join(dir, "go.mod")
		if _, err := os.Stat(p); err == nil {
			return modulePath(p)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no go.mod above %s", lockPath)
		}
		dir = parent
	}
}

func modulePath(goMod string) (string, error) {
	f, err := os.Open(goMod)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if i := strings.Index(line, "//"); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		rest, ok := strings.CutPrefix(line, "module")
		if !ok || (rest != "" && rest[0] != ' ' && rest[0] != '\t') {
			continue
		}
		mod := strings.TrimSpace(rest)
		if strings.HasPrefix(mod, `"`) || strings.HasPrefix(mod, "`") {
			if u, err := strconv.Unquote(mod); err == nil {
				mod = u
			}
		}
		if mod == "" {
			break
		}
		return mod, nil
	}
	if err := sc.Err(); err != nil {
		return "", err
	}
	return "", errors.New(goMod + ": no module line")
}

// ImportPath joins a module path and a module-relative package directory ("." is the module root).
func ImportPath(module, pkg string) string {
	if pkg == "." || pkg == "" {
		return module
	}
	return module + "/" + pkg
}

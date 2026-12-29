package transcode

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	jobDirPrefix        = "timcp-xc-"
	DefaultOrphanMaxAge = time.Hour
)

type confinedJobDir struct {
	dir string
}

func newConfinedJobDir(baseWorkDir string) (*confinedJobDir, error) {
	base := strings.TrimSpace(baseWorkDir)
	if base == "" {
		base = os.TempDir()
	}
	if err := os.MkdirAll(base, 0o700); err != nil {
		return nil, fmt.Errorf("create transcode workdir: %w", err)
	}
	dir, err := os.MkdirTemp(base, jobDirPrefix+"*")
	if err != nil {
		return nil, fmt.Errorf("create job temp dir: %w", err)
	}
	return &confinedJobDir{dir: dir}, nil
}

func (j *confinedJobDir) Path(fixedName string) string {
	return filepath.Join(j.dir, fixedName)
}

func (j *confinedJobDir) OpenConfined(fixedName string) (*os.File, *os.Root, error) {
	root, err := os.OpenRoot(j.dir)
	if err != nil {
		return nil, nil, err
	}
	f, err := root.Open(fixedName)
	if err != nil {
		_ = root.Close()
		return nil, nil, err
	}
	return f, root, nil
}

func (j *confinedJobDir) ReadConfinedBytes(fixedName string, maxBytes int64) ([]byte, error) {
	f, root, err := j.OpenConfined(fixedName)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = f.Close()
		_ = root.Close()
	}()
	return io.ReadAll(io.LimitReader(f, maxBytes))
}

func (j *confinedJobDir) Cleanup() error {
	if j == nil || j.dir == "" {
		return nil
	}
	return os.RemoveAll(j.dir)
}

// SweepOrphans removes stale timcp-xc-* directories older than maxAge left behind
// by a prior SIGKILL. Defaults to DefaultOrphanMaxAge (1h) when maxAge <= 0.
func SweepOrphans(baseWorkDir string, maxAge time.Duration) (int, error) {
	base := strings.TrimSpace(baseWorkDir)
	if base == "" {
		base = os.TempDir()
	}
	if maxAge <= 0 {
		maxAge = DefaultOrphanMaxAge
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	cutoff := time.Now().Add(-maxAge)
	removed := 0
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), jobDirPrefix) {
			continue
		}
		info, iErr := entry.Info()
		if iErr != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			if rErr := os.RemoveAll(filepath.Join(base, entry.Name())); rErr == nil {
				removed++
			}
		}
	}
	return removed, nil
}

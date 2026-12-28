// Package lock implements `freeze lock` (STORY-01-02, architecture section 14.5).
//
//	freeze lock --wave N [--repo DIR] [--stdout]
//
// It writes DIR/spec/FROZEN.lock (DIR defaults to "."): the sha256 of every file that matches
// spec/frozen.globs (spec/FROZEN.lock itself excluded), the test names of the frozen _test.go
// files (see TestNames), and the hashes of contracts/api/*.txt. With --stdout the lock is printed
// instead of written, and the tree is not changed. The output is deterministic.
package lock

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Run executes the subcommand with the arguments that follow its name on the freeze command line.
// It returns the process exit code: 0 ok, 1 findings, 2 usage or internal error.
func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("freeze lock", flag.ContinueOnError)
	fs.SetOutput(stderr)
	wave := fs.Int("wave", -1, "wave number (required)")
	repo := fs.String("repo", ".", "repository root")
	toStdout := fs.Bool("stdout", false, "print the lock instead of writing spec/FROZEN.lock")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 || *wave < 0 {
		fmt.Fprintln(stderr, "usage: freeze lock --wave N [--repo DIR] [--stdout]")
		return 2
	}
	l, err := Build(*repo, *wave)
	if err != nil {
		fmt.Fprintf(stderr, "freeze lock: %v\n", err)
		return 2
	}
	b, err := l.Marshal()
	if err != nil {
		fmt.Fprintf(stderr, "freeze lock: %v\n", err)
		return 2
	}
	if *toStdout {
		if _, err := stdout.Write(b); err != nil {
			fmt.Fprintf(stderr, "freeze lock: %v\n", err)
			return 2
		}
		return 0
	}
	if err := writeAtomic(filepath.Join(*repo, filepath.FromSlash(LockPath)), b); err != nil {
		fmt.Fprintf(stderr, "freeze lock: %v\n", err)
		return 2
	}
	return 0
}

func writeAtomic(p string, b []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(p), ".FROZEN.lock.*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), p)
}

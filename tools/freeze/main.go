// Command freeze is the frozen-test toolchain (ADR-13): verify, lock, check-ran, expect-red, apisnap, trace, velocity.
// Skeleton: every subcommand returns exit 2 "unimplemented".
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/salacoste/threads-instagram-mcp/tools/freeze/apisnap"
	"github.com/salacoste/threads-instagram-mcp/tools/freeze/checkran"
	"github.com/salacoste/threads-instagram-mcp/tools/freeze/expectred"
	"github.com/salacoste/threads-instagram-mcp/tools/freeze/lock"
	"github.com/salacoste/threads-instagram-mcp/tools/freeze/trace"
	"github.com/salacoste/threads-instagram-mcp/tools/freeze/velocity"
	"github.com/salacoste/threads-instagram-mcp/tools/freeze/verify"
)

type runFunc func(args []string, stdin io.Reader, stdout, stderr io.Writer) int

var commands = map[string]runFunc{
	"verify":     verify.Run,
	"lock":       lock.Run,
	"check-ran":  checkran.Run,
	"expect-red": expectred.Run,
	"apisnap":    apisnap.Run,
	"trace":      trace.Run,
	"velocity":   velocity.Run,
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: freeze <verify|lock|check-ran|expect-red|apisnap|trace|velocity> [args]")
		return 2
	}
	cmd, ok := commands[args[0]]
	if !ok {
		fmt.Fprintf(stderr, "freeze: unknown subcommand %q\n", args[0])
		return 2
	}
	return cmd(args[1:], stdin, stdout, stderr)
}

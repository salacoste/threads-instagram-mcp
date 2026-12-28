// Command fixturegen reports on and redacts Meta API fixtures.
//
//	fixturegen report <dir>           print the provenance line; exit 2 when a fixture has no valid _origin
//	fixturegen redact <file>...       print each recorded response redacted, sharing one placeholder set
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/salacoste/threads-instagram-mcp/tools/fixturegen"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) < 2 {
		_, _ = fmt.Fprintln(stderr, "usage: fixturegen report <dir> | fixturegen redact <file>...")
		return 2
	}
	switch args[0] {
	case "report":
		if err := fixturegen.Report(args[1], stdout); err != nil {
			_, _ = fmt.Fprintln(stderr, err)
			return 2
		}
		return 0
	case "redact":
		p := fixturegen.NewPlaceholders()
		for _, path := range args[1:] {
			in, err := os.ReadFile(path) // #nosec G304,G703 -- CLI fixture path
			if err != nil {
				_, _ = fmt.Fprintln(stderr, err)
				return 1
			}
			out, err := fixturegen.Redact(in, p)
			if err != nil {
				_, _ = fmt.Fprintf(stderr, "%s: %v\n", path, err)
				return 1
			}
			_, _ = stdout.Write(out)
		}
		return 0
	default:
		_, _ = fmt.Fprintf(stderr, "fixturegen: unknown command %q\n", args[0])
		return 2
	}
}

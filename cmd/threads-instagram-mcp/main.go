// Command threads-instagram-mcp is the MCP server binary.
package main

import (
	"context"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/salacoste/threads-instagram-mcp/internal/app"
)

// Set with -ldflags "-X main.version=... -X main.commit=...".
var (
	version = "v0.0.0-dev"
	commit  = "unknown"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	env := make(map[string]string)
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}

	code := app.Run(ctx, app.BuildInfo{
		Version: version,
		Commit:  commit,
	}, os.Args[1:], env, os.Stdin, os.Stdout, os.Stderr)
	os.Exit(code)
}

// Command threads-instagram-mcp-fake runs metafake in Server mode for L5/L6 e2e tests.
// It serves both Threads (graph.threads.net) and Instagram (graph.facebook.com, graph.instagram.com)
// endpoints plus the /__control API from a single deterministic core.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/salacoste/threads-instagram-mcp/metafake"
)

type seedList []string

func (s *seedList) String() string { return strings.Join(*s, ",") }
func (s *seedList) Set(v string) error {
	for _, part := range strings.Split(v, ",") {
		if part = strings.TrimSpace(part); part != "" {
			*s = append(*s, part)
		}
	}
	return nil
}

func main() {
	var (
		addr    string
		nowStr  string
		seeds   seedList
	)
	flag.StringVar(&addr, "addr", "127.0.0.1:0", "listen address (host:port)")
	flag.Var(&seeds, "seed", "named seed to apply (may be repeated or comma-separated; supports Threads and IG seeds)")
	flag.Var(&seeds, "fake-seed", "alias for --seed")
	flag.StringVar(&nowStr, "fake-now", "", "initial virtual clock time (RFC3339)")
	flag.Parse()

	fake, err := metafake.NewStandalone()
	if err != nil {
		log.Fatalf("metafake init: %v", err)
	}
	if nowStr != "" {
		t, err := time.Parse(time.RFC3339, nowStr)
		if err != nil {
			log.Fatalf("invalid --fake-now %q: %v", nowStr, err)
		}
		fake.SetNow(t)
	}
	for _, s := range seeds {
		if err := fake.ApplySeed(s); err != nil {
			log.Fatalf("%v", err)
		}
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatalf("listen %s: %v", addr, err)
	}
	_, _ = fmt.Fprintf(os.Stdout, "http://%s\n", ln.Addr().String())

	srv := &http.Server{
		Handler:           fake.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		log.Fatalf("serve: %v", err)
	}
}

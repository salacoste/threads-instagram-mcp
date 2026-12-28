package e2e_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

const shutdownDeadline = 5 * time.Second

// lockedBuffer is a bytes.Buffer that is safe to write from exec's copy goroutine.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// teeWriter records every byte in rec and forwards it to pw. A closed pw (the client went away)
// never fails the write, so the recording stays complete until the process exits.
type teeWriter struct {
	rec *lockedBuffer
	pw  *io.PipeWriter
}

func (w teeWriter) Write(p []byte) (int, error) {
	_, _ = w.rec.Write(p)
	_, _ = w.pw.Write(p)
	return len(p), nil
}

// server is one running binary with an MCP client session attached to its stdio.
type server struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	session *mcp.ClientSession
	stdout  *lockedBuffer // every byte the process wrote to stdout
	stderr  *lockedBuffer
	exited  chan error // receives the cmd.Wait result once
}

// startServer launches `serve --mode=local` and completes the MCP initialize handshake.
func startServer(t *testing.T, bin string, extraArgs ...string) *server {
	t.Helper()
	dir := t.TempDir()
	args := append([]string{"serve", "--mode=local", "--db-path=" + filepath.Join(dir, "threads.db")}, extraArgs...)
	cmd := exec.Command(bin, args...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir}

	s := &server{cmd: cmd, stdout: &lockedBuffer{}, stderr: &lockedBuffer{}, exited: make(chan error, 1)}
	pr, pw := io.Pipe()
	cmd.Stdout = teeWriter{rec: s.stdout, pw: pw}
	cmd.Stderr = s.stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("StdinPipe: %v", err)
	}
	s.stdin = stdin
	if err := cmd.Start(); err != nil {
		t.Fatalf("starting %s: %v", bin, err)
	}
	go func() {
		err := cmd.Wait()
		_ = pw.Close()
		s.exited <- err
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill() // no-op once the process has exited
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "e2e-stdio-client", Version: "v0.0.0"}, nil)
	session, err := client.Connect(ctx, &mcp.IOTransport{Reader: pr, Writer: stdin}, nil)
	if err != nil {
		t.Fatalf("initialize over stdio failed: %v\nstderr:\n%s", err, s.stderr.String())
	}
	s.session = session
	return s
}

// waitExit waits for the process to exit within shutdownDeadline and returns its Wait error.
func (s *server) waitExit(t *testing.T) error {
	t.Helper()
	select {
	case err := <-s.exited:
		return err
	case <-time.After(shutdownDeadline):
		t.Fatalf("process did not exit within %v\nstderr:\n%s", shutdownDeadline, s.stderr.String())
		return nil
	}
}

func nonEmptyLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

// T-01-09-7
// FR-001 AC3, FR-001 AC1
func TestE2E_Local_StdoutIsPureJSONRPC(t *testing.T) {
	testkit.NoNetwork(t)
	bin := testkit.BuildBinary(t)
	s := startServer(t, bin, "--log-level=debug")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	tools, err := s.session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("tools/list: %v", err)
	}
	found := false
	for _, tool := range tools.Tools {
		if tool.Name == "server_diagnostics" {
			found = true
		}
	}
	if !found {
		t.Fatalf("tools/list has no server_diagnostics tool: %+v", tools.Tools)
	}

	res, err := s.session.CallTool(ctx, &mcp.CallToolParams{Name: "server_diagnostics"})
	if err != nil {
		t.Fatalf("tools/call server_diagnostics: %v", err)
	}
	if res.IsError {
		t.Fatalf("server_diagnostics returned a tool error: %+v", res.Content)
	}

	// While the client holds stdin open the process must stay up.
	select {
	case err := <-s.exited:
		t.Fatalf("process exited while stdin was still open: %v\nstderr:\n%s", err, s.stderr.String())
	default:
	}

	// Closing stdin ends the session; the process then exits 0.
	_ = s.session.Close()
	if err := s.waitExit(t); err != nil {
		t.Fatalf("process exit after stdin close: %v\nstderr:\n%s", err, s.stderr.String())
	}

	// Every stdout line is one JSON-RPC 2.0 message, and nothing else is on stdout.
	lines := nonEmptyLines(s.stdout.String())
	if len(lines) < 3 {
		t.Fatalf("stdout has %d lines, want at least 3 (initialize, tools/list, tools/call responses):\n%s", len(lines), s.stdout.String())
	}
	for i, line := range lines {
		var msg map[string]any
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			t.Fatalf("stdout line %d is not JSON: %v\n%q", i, err, line)
		}
		if msg["jsonrpc"] != "2.0" {
			t.Fatalf("stdout line %d is not a JSON-RPC 2.0 message: %q", i, line)
		}
		_, hasMethod := msg["method"]
		_, hasID := msg["id"]
		if !hasMethod && !hasID {
			t.Fatalf("stdout line %d has neither method nor id: %q", i, line)
		}
	}

	// stderr carries JSON log lines with time, level and msg.
	var logLines int
	for _, line := range nonEmptyLines(s.stderr.String()) {
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		_, hasTime := rec["time"]
		_, hasLevel := rec["level"]
		_, hasMsg := rec["msg"]
		if hasTime && hasLevel && hasMsg {
			logLines++
		}
	}
	if logLines == 0 {
		t.Fatalf("stderr has no JSON log line with time, level and msg:\n%s", s.stderr.String())
	}
}

// T-01-09-8
// FR-001 AC3
func TestE2E_Local_GracefulShutdown(t *testing.T) {
	testkit.NoNetwork(t)
	bin := testkit.BuildBinary(t)

	trigger := map[string]func(t *testing.T, s *server){
		"sigterm": func(t *testing.T, s *server) {
			if err := s.cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatalf("sending SIGTERM: %v", err)
			}
		},
		"stdin-eof": func(t *testing.T, s *server) {
			if err := s.stdin.Close(); err != nil {
				t.Fatalf("closing stdin: %v", err)
			}
		},
	}

	for _, name := range []string{"sigterm", "stdin-eof"} {
		t.Run(name, func(t *testing.T) {
			s := startServer(t, bin)

			trigger[name](t, s)
			if err := s.waitExit(t); err != nil {
				t.Fatalf("exit after %s: %v (want exit code 0)\nstderr:\n%s", name, err, s.stderr.String())
			}

			lines := nonEmptyLines(s.stderr.String())
			if len(lines) == 0 {
				t.Fatal("stderr is empty, want a final \"shutdown complete\" log line")
			}
			var last map[string]any
			if err := json.Unmarshal([]byte(lines[len(lines)-1]), &last); err != nil {
				t.Fatalf("last stderr line is not JSON: %v\n%q", err, lines[len(lines)-1])
			}
			if last["msg"] != "shutdown complete" {
				t.Fatalf("last stderr line msg = %v, want \"shutdown complete\"\nstderr:\n%s", last["msg"], s.stderr.String())
			}
		})
	}
}

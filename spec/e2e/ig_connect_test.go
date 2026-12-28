package e2e_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

func buildFakeBinary(t *testing.T) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "threads-instagram-mcp-fake")
	cmd := exec.Command("go", "build", "-o", out, "../../cmd/threads-instagram-mcp-fake")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build fake binary: %v\n%s", err, b)
	}
	return out
}

func startFakeServer(t *testing.T, fakeBin string, seeds ...string) string {
	t.Helper()
	args := []string{"--addr=127.0.0.1:0"}
	for _, s := range seeds {
		args = append(args, "--seed="+s)
	}
	cmd := exec.Command(fakeBin, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("fake StdoutPipe: %v", err)
	}
	stderr := &lockedBuffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start fake binary: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	})

	lineCh := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		if sc.Scan() {
			lineCh <- strings.TrimSpace(sc.Text())
		}
	}()

	select {
	case u := <-lineCh:
		if !strings.HasPrefix(u, "http://") {
			t.Fatalf("unexpected fake listen URL %q (stderr: %s)", u, stderr.String())
		}
		return u
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for fake binary URL (stderr: %s)", stderr.String())
		return ""
	}
}

// T-16-03-12
// FR-110 AC1
// FR-110 AC2
func TestE2E_Local_IGConnectFBLoginPage(t *testing.T) {
	bin := testkit.BuildBinary(t)
	fakeBin := buildFakeBinary(t)
	fakeURL := startFakeServer(t, fakeBin, "ig-fb-page-one")

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "ig.db")
	const testKEK = "ERERERERERERERERERERERERERERERERERERERERERE="

	// 1. Run `accounts connect --platform instagram --profile fb_login_page` against the fake binary.
	connectCmd := exec.Command(bin,
		"accounts", "connect",
		"--platform=instagram",
		"--profile=fb_login_page",
		"--db-path="+dbPath,
		"--base-url="+fakeURL,
		"--authorize-url="+fakeURL+"/v22.0/dialog/oauth",
	)
	connectCmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + dir,
		"THREADS_INSTAGRAM_MCP_KEK=" + testKEK,
	}

	var connectOut lockedBuffer
	connectCmd.Stdout = &connectOut
	stderrPipe, err := connectCmd.StderrPipe()
	if err != nil {
		t.Fatalf("StderrPipe: %v", err)
	}
	if err := connectCmd.Start(); err != nil {
		t.Fatalf("start accounts connect: %v", err)
	}

	// Read AUTHORIZE_URL=<url> emitted by the CLI.
	authURLCh := make(chan string, 1)
	var connectErrBuf lockedBuffer
	go func() {
		sc := bufio.NewScanner(stderrPipe)
		for sc.Scan() {
			line := sc.Text()
			_, _ = connectErrBuf.Write([]byte(line + "\n"))
			if u, ok := strings.CutPrefix(strings.TrimSpace(line), "AUTHORIZE_URL="); ok {
				select {
				case authURLCh <- u:
				default:
				}
			}
		}
	}()

	var authURL string
	select {
	case authURL = <-authURLCh:
	case <-time.After(10 * time.Second):
		_ = connectCmd.Process.Kill()
		t.Fatalf("timed out waiting for AUTHORIZE_URL; stderr:\n%s", connectErrBuf.String())
	}

	// 2. Drive the Facebook OAuth dialog with testkit.Browser.
	browser := testkit.NewBrowser(t)
	dialogResp := browser.Get(authURL)
	if dialogResp.StatusCode != http.StatusOK {
		t.Fatalf("GET dialog/oauth = HTTP %d", dialogResp.StatusCode)
	}
	form := browser.Form(dialogResp, "#oauth-consent")
	actionURL, err := dialogResp.Request.URL.Parse(form.Action)
	if err != nil {
		t.Fatalf("parse form action %q: %v", form.Action, err)
	}
	cbResp := browser.PostForm(actionURL.String(), form.Fields)
	if cbResp.StatusCode != http.StatusOK {
		t.Fatalf("callback response = HTTP %d: %s", cbResp.StatusCode, string(browser.LastBody()))
	}

	if err := connectCmd.Wait(); err != nil {
		t.Fatalf("accounts connect failed: %v\nstdout:\n%s\nstderr:\n%s", err, connectOut.String(), connectErrBuf.String())
	}

	// 3. Start `serve --mode=local` on the same DB and call `server_diagnostics` over stdio.
	srv := startServerWithDB(t, bin, dir, dbPath, testKEK, "--toolsets=ops,ig.read,ig.write")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	res, err := srv.session.CallTool(ctx, &mcp.CallToolParams{Name: "server_diagnostics"})
	if err != nil {
		t.Fatalf("CallTool(server_diagnostics): %v", err)
	}
	if res.IsError {
		t.Fatalf("server_diagnostics isError: %+v", res.StructuredContent)
	}

	b, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("marshal structuredContent: %v", err)
	}
	var diag struct {
		InstagramAccounts []struct {
			Handle         string   `json:"handle"`
			AuthProfile    string   `json:"auth_profile"`
			Host           string   `json:"host"`
			AvailableTools []string `json:"available_tools"`
		} `json:"instagram_accounts"`
	}
	if err := json.Unmarshal(b, &diag); err != nil {
		t.Fatalf("unmarshal diagnostics: %v", err)
	}
	if len(diag.InstagramAccounts) != 1 {
		t.Fatalf("instagram_accounts len = %d, want 1 (raw: %s)", len(diag.InstagramAccounts), string(b))
	}
	ig := diag.InstagramAccounts[0]
	if ig.AuthProfile != "fb_login_page" || ig.Host != "graph.facebook.com" || ig.Handle != "metafake_ig_fbpage" {
		t.Errorf("unexpected IG diagnostics entry: %+v", ig)
	}
	if len(ig.AvailableTools) != 4 {
		t.Errorf("available_tools = %v, want 4 tools", ig.AvailableTools)
	}

	_ = srv.session.Close()
	if err := srv.waitExit(t); err != nil {
		t.Fatalf("server exit: %v", err)
	}
}

func startServerWithDB(t *testing.T, bin, homeDir, dbPath, kek string, extraArgs ...string) *server {
	t.Helper()
	args := append([]string{"serve", "--mode=local", "--db-path=" + dbPath}, extraArgs...)
	cmd := exec.Command(bin, args...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + homeDir,
		"THREADS_INSTAGRAM_MCP_KEK=" + kek,
	}

	s := &server{cmd: cmd, stdout: &lockedBuffer{}, stderr: &lockedBuffer{}, exited: make(chan error, 1)}
	iopr, iopw := io.Pipe()
	cmd.Stdout = teeWriter{rec: s.stdout, pw: iopw}
	cmd.Stderr = s.stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("StdinPipe: %v", err)
	}
	s.stdin = stdin
	if err := cmd.Start(); err != nil {
		t.Fatalf("start %s: %v", bin, err)
	}
	go func() {
		err := cmd.Wait()
		_ = iopw.Close()
		s.exited <- err
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "e2e-ig-client", Version: "v0.0.0"}, nil)
	session, err := client.Connect(ctx, &mcp.IOTransport{Reader: iopr, Writer: stdin}, nil)
	if err != nil {
		t.Fatalf("initialize over stdio: %v\nstderr:\n%s", err, s.stderr.String())
	}
	s.session = session
	return s
}

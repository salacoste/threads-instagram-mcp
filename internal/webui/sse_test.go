package webui_test

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/webui"
)

func TestWebUI_SSE_PrincipalIsolationAndLastEventIDReplay(t *testing.T) {
	h := newStudioHarness(t, harnessOpts{
		mode:    "remote",
		sseOpts: []webui.SSEOption{webui.WithSSEKeepalive(50 * time.Millisecond)},
	})
	cookieAlice, _ := h.remoteLogin("prn_alice", "alice")
	cookieBob, _ := h.remoteLogin("prn_bob", "bob")

	ts := httptest.NewServer(h.mux)
	defer ts.Close()

	// Publish 2 events for Alice and 1 for Bob before Alice reconnects with Last-Event-ID: 1.
	h.srv.SSE().Publish("prn_alice", "draft.updated", map[string]any{"draft_id": "dft_1"})
	h.srv.SSE().Publish("prn_alice", "op.updated", map[string]any{"op_id": "op_2"})
	h.srv.SSE().Publish("prn_bob", "op.updated", map[string]any{"op_id": "op_bob_secret"})

	// Alice connects with Last-Event-ID: 1 -> must receive event 2 only (never Bob's event).
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/events", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.AddCookie(cookieAlice)
	req.Header.Set("Last-Event-ID", "1")

	client := &http.Client{Timeout: 0}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("SSE connect alice: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("SSE status = %d, want 200", resp.StatusCode)
	}

	// Also open Bob's stream and verify Alice's live event never arrives on Bob's stream.
	ctxBob, cancelBob := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelBob()
	reqBob, _ := http.NewRequestWithContext(ctxBob, http.MethodGet, ts.URL+"/api/v1/events", nil)
	reqBob.AddCookie(cookieBob)
	respBob, err := client.Do(reqBob)
	if err != nil {
		t.Fatalf("SSE connect bob: %v", err)
	}
	defer func() { _ = respBob.Body.Close() }()

	// Publish a live event for Alice and one for Bob.
	h.srv.SSE().Publish("prn_alice", "op.updated", map[string]any{"op_id": "op_3_live"})
	h.srv.SSE().Publish("prn_bob", "draft.updated", map[string]any{"draft_id": "dft_bob_live"})

	aliceData := readUntilSubstr(t, resp.Body, "op_3_live")
	if strings.Contains(aliceData, "dft_1") {
		t.Errorf("Alice replayed event 1 despite Last-Event-ID: 1:\n%s", aliceData)
	}
	if !strings.Contains(aliceData, "op_2") {
		t.Errorf("Alice missed replayed event 2:\n%s", aliceData)
	}
	if strings.Contains(aliceData, "op_bob_secret") || strings.Contains(aliceData, "dft_bob_live") {
		t.Errorf("CROSS-PRINCIPAL BLEED into Alice stream:\n%s", aliceData)
	}

	bobData := readUntilSubstr(t, respBob.Body, "dft_bob_live")
	if strings.Contains(bobData, "op_3_live") || strings.Contains(bobData, "op_2") {
		t.Errorf("CROSS-PRINCIPAL BLEED into Bob stream:\n%s", bobData)
	}
}

func TestWebUI_SSE_DisconnectsOnSessionRevocation(t *testing.T) {
	h := newStudioHarness(t, harnessOpts{
		mode:    "daemon",
		sseOpts: []webui.SSEOption{webui.WithSSEKeepalive(50 * time.Millisecond)},
	})
	cookie, csrf := h.daemonLogin()

	// Note: daemon host guard checks 127.0.0.1:8765, so run against a harness with DaemonPort=0
	// for httptest.NewServer's ephemeral loopback port.
	hLoop := newStudioHarness(t, harnessOpts{
		mode:    "remote",
		sseOpts: []webui.SSEOption{webui.WithSSEKeepalive(50 * time.Millisecond)},
	})
	_ = cookie
	_ = csrf
	cAlice, csrfAlice := hLoop.remoteLogin("prn_alice", "alice")

	ts := httptest.NewServer(hLoop.mux)
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/events", nil)
	req.AddCookie(cAlice)

	client := &http.Client{Timeout: 0}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("connect SSE: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	// Read initial ": connected" comment so subscriber is registered.
	sc := bufio.NewScanner(resp.Body)
	if !sc.Scan() {
		t.Fatalf("expected initial SSE line, got EOF (err=%v)", sc.Err())
	}

	// Logout -> revokes session & closes SSE stream promptly.
	logoutReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/studio/auth/logout", nil)
	logoutReq.AddCookie(cAlice)
	logoutReq.Header.Set("X-CSRF-Token", csrfAlice)
	logoutResp, err := client.Do(logoutReq)
	if err != nil {
		t.Fatalf("logout request: %v", err)
	}
	_ = logoutResp.Body.Close()
	if logoutResp.StatusCode != http.StatusOK {
		t.Fatalf("logout status = %d, want 200", logoutResp.StatusCode)
	}

	// Stream must reach EOF cleanly without waiting for the 3s timeout.
	done := make(chan struct{})
	go func() {
		for sc.Scan() {
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(1 * time.Second):
		t.Fatalf("SSE stream did not disconnect after session revocation")
	}
}

func readUntilSubstr(t *testing.T, r interface{ Read([]byte) (int, error) }, want string) string {
	t.Helper()
	var sb strings.Builder
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		sb.WriteString(sc.Text())
		sb.WriteByte('\n')
		if strings.Contains(sb.String(), want) {
			return sb.String()
		}
	}
	t.Fatalf("stream ended before seeing %q; got:\n%s", want, sb.String())
	return sb.String()
}

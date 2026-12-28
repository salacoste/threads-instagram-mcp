package media

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-06-04-1
// FR-053 AC1
func TestSelfHost_StageURLAndRow(t *testing.T) {
	testkit.NoNetwork(t)

	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	host, err := NewSelfHost(db.DB, clk, "https://media.example.test", SelfHostOptions{
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewSelfHost: %v", err)
	}

	u, err := host.Put(context.Background(), "", "image/png", []byte("png-bytes"), 0)
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	re := regexp.MustCompile(`^https://media\.example\.test/m/[0-9a-f]{32}\.png$`)
	if !re.MatchString(u) {
		t.Fatalf("url = %q, want match %s", u, re.String())
	}

	var downloadsLeft int
	var expiresRaw string
	err = db.SQL().QueryRowContext(context.Background(),
		`SELECT downloads_left, expires_at FROM staged_media WHERE url = ?`, u).Scan(&downloadsLeft, &expiresRaw)
	if err != nil {
		t.Fatalf("query staged_media: %v", err)
	}
	if downloadsLeft != 3 {
		t.Errorf("downloads_left = %d, want 3", downloadsLeft)
	}
	exp, ok := parseTimestamp(expiresRaw)
	if !ok || !exp.Equal(testkit.T0.Add(time.Hour)) {
		t.Errorf("expires_at = %q, want %v", expiresRaw, testkit.T0.Add(time.Hour))
	}
}

// T-06-04-2
// FR-053 AC1
func TestSelfHost_ServeHeaders(t *testing.T) {
	testkit.NoNetwork(t)

	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	host, err := NewSelfHost(db.DB, clk, "https://media.example.test", SelfHostOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewSelfHost: %v", err)
	}
	payload := []byte("hello-png-payload")
	u, err := host.Put(context.Background(), "", "image/png", payload, time.Hour)
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	key := strings.TrimPrefix(u, "https://media.example.test/m/")

	srv := httptest.NewServer(host.Handler())
	defer srv.Close()

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/m/"+key, nil)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if !bytes.Equal(body, payload) {
		t.Errorf("body = %q, want %q", body, payload)
	}
	if got := resp.Header.Get("Content-Type"); got != "image/png" {
		t.Errorf("Content-Type = %q, want image/png", got)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	for _, forbidden := range []string{"Set-Cookie", "Location", "WWW-Authenticate"} {
		if got := resp.Header.Get(forbidden); got != "" {
			t.Errorf("unexpected header %s=%q", forbidden, got)
		}
	}
}

// T-06-04-3
// FR-053 AC2
func TestSelfHost_DownloadsLeftThenNotFound(t *testing.T) {
	testkit.NoNetwork(t)

	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	host, err := NewSelfHost(db.DB, clk, "https://media.example.test", SelfHostOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewSelfHost: %v", err)
	}
	u, err := host.Put(context.Background(), "", "image/jpeg", []byte("jpg"), time.Hour)
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	key := strings.TrimPrefix(u, "https://media.example.test/m/")

	srv := httptest.NewServer(host.Handler())
	defer srv.Close()

	want := []int{200, 200, 200, 404}
	for i, w := range want {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/m/"+key, nil)
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("GET[%d]: %v", i, err)
		}
		_, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != w {
			t.Fatalf("GET[%d] status = %d, want %d", i, resp.StatusCode, w)
		}
	}
}

// T-06-04-4
// FR-053 AC2
func TestSelfHost_TTLBoundary(t *testing.T) {
	testkit.NoNetwork(t)

	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	host, err := NewSelfHost(db.DB, clk, "https://media.example.test", SelfHostOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewSelfHost: %v", err)
	}
	u, err := host.Put(context.Background(), "", "image/jpeg", []byte("jpg"), time.Hour)
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	key := strings.TrimPrefix(u, "https://media.example.test/m/")

	srv := httptest.NewServer(host.Handler())
	defer srv.Close()

	clk.Advance(59*time.Minute + 59*time.Second)
	req1, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/m/"+key, nil)
	resp1, err := srv.Client().Do(req1)
	if err != nil {
		t.Fatalf("GET before expiry: %v", err)
	}
	_ = resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("status at T0+59m59s = %d, want 200", resp1.StatusCode)
	}

	clk.Advance(time.Second) // exactly T0 + 1h
	req2, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/m/"+key, nil)
	resp2, err := srv.Client().Do(req2)
	if err != nil {
		t.Fatalf("GET at expiry: %v", err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusNotFound {
		t.Fatalf("status at T0+1h = %d, want 404", resp2.StatusCode)
	}
}

// T-06-04-5
// FR-053 AC2
func TestSelfHost_ConcurrentDownloadsExactlyN(t *testing.T) {
	testkit.NoNetwork(t)

	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	host, err := NewSelfHost(db.DB, clk, "https://media.example.test", SelfHostOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewSelfHost: %v", err)
	}
	u, err := host.Put(context.Background(), "", "image/jpeg", []byte("concurrent"), time.Hour)
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	key := strings.TrimPrefix(u, "https://media.example.test/m/")

	srv := httptest.NewServer(host.Handler())
	defer srv.Close()

	const workers = 8
	var okCount, notFoundCount atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/m/"+key, nil)
			resp, err := srv.Client().Do(req)
			if err != nil {
				t.Errorf("GET error: %v", err)
				return
			}
			_, _ = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			switch resp.StatusCode {
			case http.StatusOK:
				okCount.Add(1)
			case http.StatusNotFound:
				notFoundCount.Add(1)
			default:
				t.Errorf("unexpected status %d", resp.StatusCode)
			}
		}()
	}
	close(start)
	wg.Wait()

	if okCount.Load() != 3 || notFoundCount.Load() != 5 {
		t.Fatalf("concurrent GETs: 200=%d, 404=%d; want 3 and 5", okCount.Load(), notFoundCount.Load())
	}
}

// T-06-04-6
// FR-053 AC2
func TestSelfHost_HeadDoesNotConsume(t *testing.T) {
	testkit.NoNetwork(t)

	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	host, err := NewSelfHost(db.DB, clk, "https://media.example.test", SelfHostOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewSelfHost: %v", err)
	}
	u, err := host.Put(context.Background(), "", "image/jpeg", []byte("head-test"), time.Hour)
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	key := strings.TrimPrefix(u, "https://media.example.test/m/")

	srv := httptest.NewServer(host.Handler())
	defer srv.Close()

	for i := 0; i < 5; i++ {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodHead, srv.URL+"/m/"+key, nil)
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("HEAD[%d]: %v", i, err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || len(body) != 0 || resp.Header.Get("Content-Length") != "9" {
			t.Fatalf("HEAD[%d] = (status=%d, len=%d, cl=%q)", i, resp.StatusCode, len(body), resp.Header.Get("Content-Length"))
		}
	}

	// All 3 GETs must still succeed!
	for i := 0; i < 3; i++ {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/m/"+key, nil)
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("GET[%d]: %v", i, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET[%d] after HEADs = %d, want 200", i, resp.StatusCode)
		}
	}
}

// T-06-04-7
// FR-053 AC2
func TestSelfHost_UnknownReleasedTraversal404(t *testing.T) {
	testkit.NoNetwork(t)

	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	host, err := NewSelfHost(db.DB, clk, "https://media.example.test", SelfHostOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewSelfHost: %v", err)
	}
	u, err := host.Put(context.Background(), "", "image/jpeg", []byte("released"), time.Hour)
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	releasedKey := strings.TrimPrefix(u, "https://media.example.test/m/")
	if err := host.Delete(context.Background(), releasedKey); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	srv := httptest.NewServer(host.Handler())
	defer srv.Close()

	cases := []struct {
		name string
		path string
	}{
		{name: "unknown", path: "/m/00000000000000000000000000000000.jpg"},
		{name: "released", path: "/m/" + releasedKey},
		{name: "traversal_dotdot", path: "/m/../config"},
		{name: "traversal_encoded", path: "/m/%2e%2e/config"},
		{name: "nested_dir", path: "/m/sub/dir.jpg"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+tc.path, nil)
			resp, err := srv.Client().Do(req)
			if err != nil {
				t.Fatalf("GET %s: %v", tc.path, err)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusNotFound || len(body) != 0 {
				t.Fatalf("GET %s = (status=%d, body=%q), want 404 empty", tc.path, resp.StatusCode, body)
			}
			if resp.Header.Get("Cache-Control") != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store", resp.Header.Get("Cache-Control"))
			}
		})
	}
}

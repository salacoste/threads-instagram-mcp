package netguard

import (
	"bytes"
	"context"
	"crypto/x509"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

func tlsRootPool(t *testing.T, srv *httptest.Server) *x509.CertPool {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	return pool
}

// T-06-02-3
// FR-054 AC2
func TestNetguard_RedirectLimitAndRecheck(t *testing.T) {
	testkit.NoNetwork(t)

	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/hop/"):
			n, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/hop/"))
			if n <= 0 {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("ok"))
				return
			}
			http.Redirect(w, r, fmt.Sprintf("/hop/%d", n-1), http.StatusFound)
		case r.URL.Path == "/to-private":
			http.Redirect(w, r, "https://10.0.0.5/secret", http.StatusFound)
		case r.URL.Path == "/to-http":
			target := strings.Replace(srv.URL, "https://", "http://", 1) + "/hop/0"
			http.Redirect(w, r, target, http.StatusFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewClient(
		WithAllowCIDRs("127.0.0.1/32", "::1/128"),
		WithRootCAs(tlsRootPool(t, srv)),
	)

	t.Run("3_redirects_ok", func(t *testing.T) {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/hop/3", nil)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("expected 3 redirects to succeed, got %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK || string(body) != "ok" {
			t.Fatalf("got status=%d body=%q, want 200 ok", resp.StatusCode, string(body))
		}
	})

	t.Run("4_redirects_blocked", func(t *testing.T) {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/hop/4", nil)
		resp, err := client.Do(req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		de, ok := errs.As(err)
		if !ok || de.Code != errs.CodeURLBlocked || de.Details["reason"] != "redirects" {
			t.Fatalf("got err=%v, want url_blocked{reason=redirects}", err)
		}
	})

	t.Run("redirect_to_private_blocked", func(t *testing.T) {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/to-private", nil)
		resp, err := client.Do(req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		de, ok := errs.As(err)
		if !ok || de.Code != errs.CodeURLBlocked || de.Details["reason"] != "address" {
			t.Fatalf("got err=%v, want url_blocked{reason=address}", err)
		}
	})

	t.Run("redirect_to_http_blocked", func(t *testing.T) {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/to-http", nil)
		resp, err := client.Do(req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		de, ok := errs.As(err)
		if !ok || de.Code != errs.CodeURLBlocked || de.Details["reason"] != "scheme" {
			t.Fatalf("got err=%v, want url_blocked{reason=scheme}", err)
		}
	})
}

// T-06-02-4
// FR-054 AC2
func TestNetguard_SizeAndTimeoutLimits(t *testing.T) {
	testkit.NoNetwork(t)

	const maxBytes int64 = 1024
	releaseStall := make(chan struct{})
	t.Cleanup(func() { close(releaseStall) })

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/stream-large":
			// Force chunked transfer so Content-Length is unknown up front.
			flusher, _ := w.(http.Flusher)
			chunk := bytes.Repeat([]byte("a"), 512)
			for i := 0; i < 64; i++ {
				if _, err := w.Write(chunk); err != nil {
					return
				}
				if flusher != nil {
					flusher.Flush()
				}
			}
		case "/exact-max":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(bytes.Repeat([]byte("b"), int(maxBytes)))
		case "/stall":
			select {
			case <-r.Context().Done():
			case <-releaseStall:
			}
		}
	}))
	defer srv.Close()

	t.Run("too_large_stream", func(t *testing.T) {
		client := NewClient(
			WithAllowCIDRs("127.0.0.1/32", "::1/128"),
			WithRootCAs(tlsRootPool(t, srv)),
			WithMaxBytes(maxBytes),
		)
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/stream-large", nil)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("Do: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		_, err = io.ReadAll(resp.Body)
		de, ok := errs.As(err)
		if !ok || de.Code != errs.CodeURLBlocked || de.Details["reason"] != "too_large" {
			t.Fatalf("got err=%v, want url_blocked{reason=too_large}", err)
		}
	})

	t.Run("exact_max_ok", func(t *testing.T) {
		client := NewClient(
			WithAllowCIDRs("127.0.0.1/32", "::1/128"),
			WithRootCAs(tlsRootPool(t, srv)),
			WithMaxBytes(maxBytes),
		)
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/exact-max", nil)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("Do: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		data, err := ReadAllBounded(resp.Body, maxBytes)
		if err != nil {
			t.Fatalf("ReadAllBounded: %v", err)
		}
		if int64(len(data)) != maxBytes {
			t.Fatalf("len(data) = %d, want %d", len(data), maxBytes)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		client := NewClient(
			WithAllowCIDRs("127.0.0.1/32", "::1/128"),
			WithRootCAs(tlsRootPool(t, srv)),
			WithTimeout(80*time.Millisecond),
		)
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/stall", nil)
		resp, err := client.Do(req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		de, ok := errs.As(err)
		if !ok || de.Code != errs.CodeMediaUnreachable || de.Details["reason"] != "timeout" {
			t.Fatalf("got err=%v, want media_unreachable{reason=timeout}", err)
		}
	})
}

// T-06-02-13
// FR-054 AC2
func TestNetguard_AllowHTTPInTestConfig(t *testing.T) {
	testkit.NoNetwork(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("loopback-http"))
	}))
	defer srv.Close()

	client := NewClient(
		WithAllowHTTP(true),
		WithAllowPrefixes(netip.MustParsePrefix("127.0.0.1/32"), netip.MustParsePrefix("::1/128")),
	)
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "loopback-http" {
		t.Fatalf("body = %q, want loopback-http", string(body))
	}
}

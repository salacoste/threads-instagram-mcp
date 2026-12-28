package testkit_test

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// guardTransport stands in for a real transport. If a request ever reaches it, the code
// under test did not block the call, and the test fails without touching the network.
type guardTransport struct{}

func (guardTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("guard transport reached: NoNetwork did not intercept the request")
}

// installGuard puts guardTransport in place of http.DefaultTransport until cleanup.
func installGuard(t *testing.T) {
	t.Helper()
	orig := http.DefaultTransport
	http.DefaultTransport = guardTransport{}
	t.Cleanup(func() { http.DefaultTransport = orig })
}

// T-01-01-5
// FR-009 AC2
func TestNoNetwork_DefaultTransportPanics(t *testing.T) {
	cases := []struct {
		name string
		url  string
		host string
	}{
		{"loopback", "http://127.0.0.1:1/", "127.0.0.1"},
		{"meta-host", "https://graph.threads.net/me", "graph.threads.net"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			installGuard(t)
			testkit.NoNetwork(t)

			var recovered any
			func() {
				defer func() { recovered = recover() }()
				resp, err := http.Get(tc.url)
				if resp != nil {
					resp.Body.Close()
				}
				t.Errorf("http.Get(%q) returned (err=%v) instead of panicking", tc.url, err)
			}()
			if recovered == nil {
				t.Fatalf("http.Get(%q) did not panic", tc.url)
			}
			msg := fmt.Sprint(recovered)
			if !strings.Contains(msg, "real network call") {
				t.Errorf("panic message %q does not contain %q", msg, "real network call")
			}
			if !strings.Contains(msg, tc.host) {
				t.Errorf("panic message %q does not contain host %q", msg, tc.host)
			}
		})
	}
}

// T-01-01-6
// FR-009 AC2
func TestNoNetwork_RestoredOnCleanup(t *testing.T) {
	orig := http.DefaultTransport

	t.Run("inner", func(t *testing.T) {
		testkit.NoNetwork(t)
		// A no-op NoNetwork would leave the original transport in place and would trivially
		// "restore" it, so require a replacement while the subtest is running.
		if http.DefaultTransport == orig {
			t.Fatal("http.DefaultTransport is unchanged while NoNetwork is active")
		}
	})

	if http.DefaultTransport != orig {
		t.Fatalf("http.DefaultTransport = %p after the subtest finished, want the original %p",
			http.DefaultTransport, orig)
	}
}

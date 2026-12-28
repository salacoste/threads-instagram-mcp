package testkit

import (
	"fmt"
	"net/http"
	"testing"
)

// NoNetwork replaces http.DefaultTransport with one that panics with
// "testkit: real network call to <host>" for every host, loopback included, and restores the
// previous transport in t.Cleanup. Tests reach httptest servers through srv.Client() or an
// injected Doer, never through http.DefaultTransport. It changes a process-wide variable, so it
// must not be used from parallel tests that also rely on http.DefaultTransport.
func NoNetwork(t testing.TB) {
	t.Helper()
	orig := http.DefaultTransport
	http.DefaultTransport = noNetworkTransport{}
	t.Cleanup(func() { http.DefaultTransport = orig })
}

type noNetworkTransport struct{}

func (noNetworkTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	host := req.Host
	if req.URL != nil && req.URL.Host != "" {
		host = req.URL.Host
	}
	panic(fmt.Sprintf("testkit: real network call to %s", host))
}

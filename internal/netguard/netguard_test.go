package netguard

import (
	"context"
	"net/http"
	"net/netip"
	"sync/atomic"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

type stubResolver struct {
	addrs map[string][]netip.Addr
	err   error
}

func (s stubResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	if s.err != nil {
		return nil, s.err
	}
	if ips, ok := s.addrs[host]; ok {
		return ips, nil
	}
	return nil, nil
}

// T-06-02-1
// FR-054 AC2
func TestNetguard_RejectsNonHTTPS(t *testing.T) {
	testkit.NoNetwork(t)

	var dials atomic.Int32
	client := NewClient(withDialHook(func(context.Context, string, string) {
		dials.Add(1)
	}))

	schemes := []string{
		"http://example.com/a.jpg",
		"file:///etc/passwd",
		"ftp://example.com/a.jpg",
		"gopher://example.com/1",
		"javascript:alert(1)",
	}
	for _, raw := range schemes {
		t.Run(raw, func(t *testing.T) {
			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, raw, nil)
			if err != nil {
				t.Fatalf("NewRequest: %v", err)
			}
			resp, err := client.Do(req)
			if resp != nil {
				_ = resp.Body.Close()
			}
			if err == nil {
				t.Fatalf("expected error for %q, got nil", raw)
			}
			de, ok := errs.As(err)
			if !ok {
				t.Fatalf("expected *errs.Error for %q, got %T: %v", raw, err, err)
			}
			if de.Code != errs.CodeURLBlocked {
				t.Errorf("code = %q, want %q", de.Code, errs.CodeURLBlocked)
			}
			if got := de.Details["reason"]; got != "scheme" {
				t.Errorf("details.reason = %v, want %q", got, "scheme")
			}
		})
	}
	if dials.Load() != 0 {
		t.Errorf("dial count = %d, want 0", dials.Load())
	}
}

// T-06-02-2
// FR-054 AC2
func TestNetguard_BlockedAddressTable(t *testing.T) {
	testkit.NoNetwork(t)

	blockedIPs := []string{
		"127.0.0.1",
		"::1",
		"10.0.0.5",
		"172.16.0.1",
		"192.168.1.1",
		"fd00::1",
		"169.254.169.254",
		"fd00:ec2::254",
		"100.64.0.1",
		"0.0.0.0",
		"fe80::1",
		"::ffff:127.0.0.1",
		"::ffff:10.0.0.1",
		"::ffff:169.254.169.254",
		"224.0.0.1",
		"ff02::1",
		"255.255.255.255",
		"fe80::1%eth0",
	}

	for _, rawIP := range blockedIPs {
		t.Run(rawIP, func(t *testing.T) {
			ip := netip.MustParseAddr(rawIP)
			var dials atomic.Int32
			client := NewClient(
				WithResolver(stubResolver{addrs: map[string][]netip.Addr{
					"media.test": {ip},
				}}),
				withDialHook(func(context.Context, string, string) {
					dials.Add(1)
				}),
			)

			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://media.test/a.jpg", nil)
			if err != nil {
				t.Fatalf("NewRequest: %v", err)
			}
			resp, err := client.Do(req)
			if resp != nil {
				_ = resp.Body.Close()
			}
			if err == nil {
				t.Fatalf("expected error for IP %s, got nil", rawIP)
			}
			de, ok := errs.As(err)
			if !ok {
				t.Fatalf("expected *errs.Error for %s, got %T: %v", rawIP, err, err)
			}
			if de.Code != errs.CodeURLBlocked {
				t.Errorf("code = %q, want %q", de.Code, errs.CodeURLBlocked)
			}
			if got := de.Details["reason"]; got != "address" {
				t.Errorf("details.reason = %v, want %q", got, "address")
			}
			if dials.Load() != 0 {
				t.Errorf("dial count = %d, want 0 (blocked before handshake)", dials.Load())
			}
		})
	}
}

// T-06-02-12
// FR-054 AC2
func TestNetguard_CheckIPAndCredentials(t *testing.T) {
	testkit.NoNetwork(t)

	// Public IPs pass CheckIP.
	for _, pub := range []string{"93.184.216.34", "1.1.1.1", "2606:4700:4700::1111"} {
		if err := CheckIP(netip.MustParseAddr(pub)); err != nil {
			t.Errorf("CheckIP(%s) = %v, want nil", pub, err)
		}
	}

	// Invalid IP fails CheckIP.
	if err := CheckIP(netip.Addr{}); err == nil {
		t.Errorf("CheckIP(invalid) = nil, want error")
	}

	// Credentials in URL are rejected with CodeURLBlocked.
	v := NewValidator(WithResolver(stubResolver{addrs: map[string][]netip.Addr{
		"media.test": {netip.MustParseAddr("93.184.216.34")},
	}}))
	for _, raw := range []string{
		"https://user:pass@media.test/a.jpg",
		"https://user@media.test/a.jpg",
	} {
		err := v.CheckURL(context.Background(), raw)
		de, ok := errs.As(err)
		if !ok || de.Code != errs.CodeURLBlocked || de.Details["reason"] != "credentials" {
			t.Errorf("CheckURL(%q) = %v, want url_blocked{reason=credentials}", raw, err)
		}
	}

	// Mixed public + private DNS answers must fail because EVERY returned IP is checked.
	vMixed := NewValidator(WithResolver(stubResolver{addrs: map[string][]netip.Addr{
		"mixed.test": {netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("10.0.0.1")},
	}}))
	if err := vMixed.CheckURL(context.Background(), "https://mixed.test/a.jpg"); err == nil {
		t.Fatalf("expected mixed public+private resolution to fail")
	}
}

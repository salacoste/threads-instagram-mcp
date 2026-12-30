package netguard

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

const (
	// DefaultMaxRedirects is the default maximum number of redirect hops followed.
	DefaultMaxRedirects = 3
	// DefaultMaxBytes is the largest media size limit plus one byte (1 GiB + 1).
	DefaultMaxBytes int64 = (1 << 30) + 1
	// DefaultTimeout is the default request timeout.
	DefaultTimeout = 60 * time.Second
)

// Resolver resolves a hostname to IP addresses. *net.Resolver implements it.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// Policy configures the SSRF guard limits.
type Policy struct {
	AllowHTTP       bool
	MaxRedirects    int
	MaxRedirectsSet bool
	MaxBytes        int64
	Timeout         time.Duration
}

// DefaultPolicy returns the production SSRF policy: HTTPS only, up to 3 redirects,
// 1 GiB + 1 byte response cap, and a 60-second timeout.
func DefaultPolicy() Policy {
	return Policy{
		AllowHTTP:       false,
		MaxRedirects:    DefaultMaxRedirects,
		MaxRedirectsSet: true,
		MaxBytes:        DefaultMaxBytes,
		Timeout:         DefaultTimeout,
	}
}

type config struct {
	policy        Policy
	resolver      Resolver
	allowPrefixes []netip.Prefix
	rootCAs       *x509.CertPool
	dialHook      func(ctx context.Context, network, addr string)
}

// Option customizes a Validator or guarded *http.Client.
type Option func(*config)

// WithResolver sets the DNS resolver used to check and dial hostnames.
func WithResolver(r Resolver) Option {
	return func(c *config) {
		if r != nil {
			c.resolver = r
		}
	}
}

// WithAllowCIDRs adds CIDR ranges (e.g. "127.0.0.1/32") exempted from SSRF IP blocking.
// Intended for tests and explicit local allowlists; the default allowlist is empty.
func WithAllowCIDRs(cidrs ...string) Option {
	return func(c *config) {
		for _, raw := range cidrs {
			if p, err := netip.ParsePrefix(strings.TrimSpace(raw)); err == nil {
				c.allowPrefixes = append(c.allowPrefixes, p)
			}
		}
	}
}

// WithAllowPrefixes adds parsed netip.Prefix ranges exempted from SSRF IP blocking.
func WithAllowPrefixes(prefixes ...netip.Prefix) Option {
	return func(c *config) {
		for _, p := range prefixes {
			if p.IsValid() {
				c.allowPrefixes = append(c.allowPrefixes, p)
			}
		}
	}
}

// WithRootCAs sets the TLS root CA pool used by the guarded transport.
func WithRootCAs(pool *x509.CertPool) Option {
	return func(c *config) {
		c.rootCAs = pool
	}
}

// WithAllowHTTP explicitly allows http:// URLs (for loopback httptest in tests).
func WithAllowHTTP(allow bool) Option {
	return func(c *config) {
		c.policy.AllowHTTP = allow
	}
}

// WithMaxRedirects sets the exact maximum number of redirect hops allowed (0 disables redirects).
func WithMaxRedirects(n int) Option {
	return func(c *config) {
		if n < 0 {
			n = 0
		}
		c.policy.MaxRedirects = n
		c.policy.MaxRedirectsSet = true
	}
}

// WithMaxBytes sets the maximum response body size in bytes.
func WithMaxBytes(n int64) Option {
	return func(c *config) {
		if n > 0 {
			c.policy.MaxBytes = n
		}
	}
}

// WithTimeout sets the HTTP client request timeout.
func WithTimeout(d time.Duration) Option {
	return func(c *config) {
		if d > 0 {
			c.policy.Timeout = d
		}
	}
}

// withDialHook is used internally by tests to observe actual dial attempts.
func withDialHook(fn func(ctx context.Context, network, addr string)) Option {
	return func(c *config) {
		c.dialHook = fn
	}
}

func buildConfig(p Policy, opts []Option) config {
	cfg := config{
		policy:   p,
		resolver: net.DefaultResolver,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if !cfg.policy.MaxRedirectsSet && cfg.policy.MaxRedirects == 0 {
		cfg.policy.MaxRedirects = DefaultMaxRedirects
	}
	if cfg.policy.MaxBytes <= 0 {
		cfg.policy.MaxBytes = DefaultMaxBytes
	}
	if cfg.policy.Timeout <= 0 {
		cfg.policy.Timeout = DefaultTimeout
	}
	return cfg
}

// Validator validates URLs and IP addresses against an SSRF policy.
type Validator struct {
	allowHTTP     bool
	resolver      Resolver
	allowPrefixes []netip.Prefix
}

// NewValidator builds a Validator with the default policy and options.
func NewValidator(opts ...Option) *Validator {
	cfg := buildConfig(DefaultPolicy(), opts)
	return &Validator{
		allowHTTP:     cfg.policy.AllowHTTP,
		resolver:      cfg.resolver,
		allowPrefixes: cfg.allowPrefixes,
	}
}

// CheckIP checks ip against the allowlist first, then the SSRF block rules.
func (v *Validator) CheckIP(ip netip.Addr) error {
	if !ip.IsValid() {
		return CheckIP(ip)
	}
	clean := ip.Unmap().WithZone("")
	if v != nil {
		for _, p := range v.allowPrefixes {
			if p.Contains(clean) {
				return nil
			}
		}
	}
	return CheckIP(clean)
}

// CheckURL validates rawURL's scheme, absence of credentials, host, and every resolved IP.
func (v *Validator) CheckURL(ctx context.Context, rawURL string) error {
	_, _, err := v.ResolveAndCheckURL(ctx, rawURL)
	return err
}

// ResolveAndCheckURL validates rawURL and returns the parsed URL and all checked IPs.
func (v *Validator) ResolveAndCheckURL(ctx context.Context, rawURL string) (*url.URL, []netip.Addr, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, nil, errs.New(
			errs.CodeURLBlocked,
			"invalid URL",
			errs.WithDetails{"reason": "scheme"},
		)
	}
	if err := v.checkParsedURLSyntax(u); err != nil {
		return nil, nil, err
	}
	ips, err := v.resolveAndCheckHost(ctx, u.Hostname())
	if err != nil {
		return nil, nil, err
	}
	return u, ips, nil
}

func (v *Validator) checkParsedURLSyntax(u *url.URL) error {
	if u == nil {
		return errs.New(errs.CodeURLBlocked, "URL is nil", errs.WithDetails{"reason": "scheme"})
	}
	scheme := strings.ToLower(u.Scheme)
	allowedScheme := scheme == "https" || (v != nil && v.allowHTTP && scheme == "http")
	if !allowedScheme {
		return errs.New(
			errs.CodeURLBlocked,
			fmt.Sprintf("URL scheme %q is not allowed", u.Scheme),
			errs.WithDetails{"reason": "scheme"},
		)
	}
	if u.User != nil {
		return errs.New(
			errs.CodeURLBlocked,
			"URL must not contain credentials",
			errs.WithDetails{"reason": "credentials"},
		)
	}
	if u.Hostname() == "" {
		return errs.New(
			errs.CodeURLBlocked,
			"URL host is empty",
			errs.WithDetails{"reason": "host"},
		)
	}
	return nil
}

func (v *Validator) resolveAndCheckHost(ctx context.Context, host string) ([]netip.Addr, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		if err := v.CheckIP(ip); err != nil {
			return nil, err
		}
		return []netip.Addr{ip.Unmap()}, nil
	}

	resolver := Resolver(net.DefaultResolver)
	if v != nil && v.resolver != nil {
		resolver = v.resolver
	}
	ips, err := resolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		if isTimeoutErr(ctx, err) {
			return nil, errs.New(
				errs.CodeMediaUnreachable,
				"DNS lookup timed out",
				errs.WithDetails{"reason": "timeout"},
			)
		}
		return nil, errs.New(
			errs.CodeMediaUnreachable,
			"DNS lookup failed",
			errs.WithDetails{"reason": "dns"},
		)
	}
	if len(ips) == 0 {
		return nil, errs.New(
			errs.CodeMediaUnreachable,
			"DNS lookup returned no addresses",
			errs.WithDetails{"reason": "dns"},
		)
	}

	out := make([]netip.Addr, 0, len(ips))
	for _, ip := range ips {
		if err := v.CheckIP(ip); err != nil {
			return nil, err
		}
		out = append(out, ip.Unmap())
	}
	return out, nil
}

// New builds an SSRF-guarded *http.Client from an explicit Policy and options.
func New(p Policy, opts ...Option) *http.Client {
	cfg := buildConfig(p, opts)
	v := &Validator{
		allowHTTP:     cfg.policy.AllowHTTP,
		resolver:      cfg.resolver,
		allowPrefixes: cfg.allowPrefixes,
	}

	dialer := &net.Dialer{
		Timeout:   cfg.policy.Timeout,
		KeepAlive: 30 * time.Second,
		Control: func(_ string, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				return errs.New(
					errs.CodeURLBlocked,
					"invalid dial address",
					errs.WithDetails{"reason": "address"},
				)
			}
			return v.CheckIP(ap.Addr())
		},
	}

	transport := &http.Transport{
		Proxy: nil,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
			RootCAs:    cfg.rootCAs,
		},
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, errs.New(
					errs.CodeURLBlocked,
					"invalid target address",
					errs.WithDetails{"reason": "address"},
				)
			}
			ips, err := v.resolveAndCheckHost(ctx, host)
			if err != nil {
				return nil, err
			}
			if cfg.dialHook != nil {
				cfg.dialHook(ctx, network, addr)
			}

			var lastErr error
			for _, ip := range ips {
				target := net.JoinHostPort(ip.String(), port)
				conn, dialErr := dialer.DialContext(ctx, network, target)
				if dialErr == nil {
					return conn, nil
				}
				lastErr = dialErr
				if _, isDomainErr := errs.As(dialErr); isDomainErr {
					return nil, dialErr
				}
			}
			if lastErr != nil {
				if isTimeoutErr(ctx, lastErr) {
					return nil, errs.New(
						errs.CodeMediaUnreachable,
						"connection timed out",
						errs.WithDetails{"reason": "timeout"},
					)
				}
				return nil, lastErr
			}
			return nil, errs.New(
				errs.CodeMediaUnreachable,
				"no reachable address",
				errs.WithDetails{"reason": "dns"},
			)
		},
	}

	rt := &guardedRoundTripper{
		validator: v,
		base:      transport,
		maxBytes:  cfg.policy.MaxBytes,
		timeout:   cfg.policy.Timeout,
	}

	maxRedirects := cfg.policy.MaxRedirects
	return &http.Client{
		Transport: rt,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return errs.New(
					errs.CodeURLBlocked,
					fmt.Sprintf("exceeded maximum redirects (%d)", maxRedirects),
					errs.WithDetails{"reason": "redirects", "limit": maxRedirects},
				)
			}
			if err := v.CheckURL(req.Context(), req.URL.String()); err != nil {
				return err
			}
			if len(via) > 0 && via[0].URL.Host != req.URL.Host {
				req.Header.Del("Authorization")
				req.Header.Del("Cookie")
			}
			return nil
		},
	}
}

// NewClient builds an SSRF-guarded *http.Client with DefaultPolicy and opts.
func NewClient(opts ...Option) *http.Client {
	return New(DefaultPolicy(), opts...)
}

type guardedRoundTripper struct {
	validator *Validator
	base      http.RoundTripper
	maxBytes  int64
	timeout   time.Duration
}

func (g *guardedRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return nil, errs.New(errs.CodeURLBlocked, "request URL is nil", errs.WithDetails{"reason": "scheme"})
	}
	var cancel context.CancelFunc
	if g.timeout > 0 {
		var ctx context.Context
		ctx, cancel = context.WithTimeout(req.Context(), g.timeout)
		req = req.Clone(ctx)
	}
	cancelIfNeeded := func() {
		if cancel != nil {
			cancel()
		}
	}

	// Pre-validate scheme, credentials, and resolved IPs before any connection/TLS attempt.
	if err := g.validator.CheckURL(req.Context(), req.URL.String()); err != nil {
		cancelIfNeeded()
		return nil, err
	}

	resp, err := g.base.RoundTrip(req)
	if err != nil {
		timedOut := isTimeoutErr(req.Context(), err)
		cancelIfNeeded()
		if de, ok := errs.As(err); ok {
			if timedOut && de.Code != errs.CodeURLBlocked {
				return nil, errs.New(
					errs.CodeMediaUnreachable,
					"request timed out",
					errs.WithDetails{"reason": "timeout"},
				)
			}
			return nil, err
		}
		if timedOut {
			return nil, errs.New(
				errs.CodeMediaUnreachable,
				"request timed out",
				errs.WithDetails{"reason": "timeout"},
			)
		}
		return nil, err
	}

	if g.maxBytes > 0 && resp.ContentLength > g.maxBytes {
		_ = resp.Body.Close()
		cancelIfNeeded()
		return nil, errs.New(
			errs.CodeURLBlocked,
			fmt.Sprintf("response exceeds maximum size of %d bytes", g.maxBytes),
			errs.WithDetails{"reason": "too_large", "limit": g.maxBytes},
		)
	}
	resp.Body = &boundedReadCloser{
		rc:       resp.Body,
		maxBytes: g.maxBytes,
		ctx:      req.Context(),
		cancel:   cancel,
	}
	return resp, nil
}

type boundedReadCloser struct {
	rc       io.ReadCloser
	maxBytes int64
	read     int64
	ctx      context.Context
	cancel   context.CancelFunc
}

func (b *boundedReadCloser) Read(p []byte) (int, error) {
	if b.maxBytes > 0 {
		remaining := b.maxBytes - b.read
		if remaining < 0 {
			return 0, errs.New(
				errs.CodeURLBlocked,
				fmt.Sprintf("response exceeds maximum size of %d bytes", b.maxBytes),
				errs.WithDetails{"reason": "too_large", "limit": b.maxBytes},
			)
		}
		// Read at most remaining+1 bytes so we detect overflow without buffering unbounded input.
		limit := remaining + 1
		if int64(len(p)) > limit {
			p = p[:limit]
		}
	}
	n, err := b.rc.Read(p)
	b.read += int64(n)
	if b.maxBytes > 0 && b.read > b.maxBytes {
		return 0, errs.New(
			errs.CodeURLBlocked,
			fmt.Sprintf("response exceeds maximum size of %d bytes", b.maxBytes),
			errs.WithDetails{"reason": "too_large", "limit": b.maxBytes},
		)
	}
	if err != nil && !errors.Is(err, io.EOF) && isTimeoutErr(b.ctx, err) {
		return n, errs.New(
			errs.CodeMediaUnreachable,
			"response body timed out",
			errs.WithDetails{"reason": "timeout"},
		)
	}
	return n, err
}

func (b *boundedReadCloser) Close() error {
	err := b.rc.Close()
	if b.cancel != nil {
		b.cancel()
	}
	return err
}

// ReadAllBounded reads all bytes from r up to maxBytes. If r yields more than
// maxBytes bytes, it stops at maxBytes+1 and returns CodeURLBlocked{reason="too_large"}.
func ReadAllBounded(r io.Reader, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	limited := io.LimitReader(r, maxBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		if _, ok := errs.As(err); ok {
			return nil, err
		}
		if isTimeoutErr(context.Background(), err) {
			return nil, errs.New(
				errs.CodeMediaUnreachable,
				"response body timed out",
				errs.WithDetails{"reason": "timeout"},
			)
		}
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, errs.New(
			errs.CodeURLBlocked,
			fmt.Sprintf("response exceeds maximum size of %d bytes", maxBytes),
			errs.WithDetails{"reason": "too_large", "limit": maxBytes},
		)
	}
	return data, nil
}

func isTimeoutErr(ctx context.Context, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	return false
}

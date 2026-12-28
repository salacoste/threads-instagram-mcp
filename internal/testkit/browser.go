package testkit

import (
	"bytes"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// HTMLForm holds the parsed action, method, and form fields extracted by Browser.Form.
type HTMLForm struct {
	Action string
	Method string
	Fields url.Values
}

// BrowserOption configures a Browser created by NewBrowser.
type BrowserOption func(*Browser)

// WithHTTPTransport overrides the underlying http.RoundTripper used by Browser.
func WithHTTPTransport(rt http.RoundTripper) BrowserOption {
	return func(b *Browser) {
		if rt != nil {
			b.client.Transport = rt
		}
	}
}

// WithTLSClient copies the Transport from an httptest server's Client() so Browser trusts its TLS cert.
func WithTLSClient(c *http.Client) BrowserOption {
	return func(b *Browser) {
		if c != nil && c.Transport != nil {
			b.client.Transport = c.Transport
		}
	}
}

// Browser is a headless HTTP test client with a cookie jar, redirect control (StopAtHost, FollowUntil),
// and stdlib HTML form extraction for OAuth and approval-page flows (STORY-11-01).
type Browser struct {
	tb       testing.TB
	client   *http.Client
	jar      http.CookieJar
	stopHost string
	lastResp *http.Response
	lastBody []byte
}

// NewBrowser constructs a Browser with its own cookie jar and transport (never http.DefaultClient).
func NewBrowser(t testing.TB, opts ...BrowserOption) *Browser {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("testkit.NewBrowser: cookiejar: %v", err)
	}
	b := &Browser{
		tb:  t,
		jar: jar,
		client: &http.Client{
			Jar:       jar,
			Transport: &http.Transport{},
		},
	}
	b.client.CheckRedirect = b.checkRedirect
	for _, opt := range opts {
		if opt != nil {
			opt(b)
		}
	}
	return b
}

// StopAtHost configures Browser to stop following redirects when the redirect target's host
// (either hostname or host:port) matches host, returning the 3xx response without dialing host.
func (b *Browser) StopAtHost(host string) *Browser {
	b.stopHost = strings.TrimSpace(host)
	return b
}

func (b *Browser) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 20 {
		return http.ErrUseLastResponse
	}
	if b.matchesStopHost(req.URL) {
		return http.ErrUseLastResponse
	}
	return nil
}

func (b *Browser) matchesStopHost(u *url.URL) bool {
	if b.stopHost == "" || u == nil {
		return false
	}
	return strings.EqualFold(u.Host, b.stopHost) || strings.EqualFold(u.Hostname(), b.stopHost)
}

// Get sends an HTTP GET request, following redirects per StopAtHost.
func (b *Browser) Get(rawURL string) *http.Response {
	b.tb.Helper()
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		b.tb.Fatalf("testkit.Browser.Get(%q): %v", rawURL, err)
	}
	return b.do(req)
}

// PostForm sends an application/x-www-form-urlencoded POST request, following redirects per StopAtHost.
func (b *Browser) PostForm(rawURL string, vals url.Values) *http.Response {
	b.tb.Helper()
	req, err := http.NewRequest(http.MethodPost, rawURL, strings.NewReader(vals.Encode()))
	if err != nil {
		b.tb.Fatalf("testkit.Browser.PostForm(%q): %v", rawURL, err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return b.do(req)
}

// FollowUntil performs GET requests hop by hop starting at rawURL until pred(resp) returns true,
// the response is not a 3xx redirect, or the redirect targets StopAtHost.
func (b *Browser) FollowUntil(rawURL string, pred func(*http.Response) bool) *http.Response {
	b.tb.Helper()
	origCheck := b.client.CheckRedirect
	b.client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	defer func() { b.client.CheckRedirect = origCheck }()

	curURL := rawURL
	for hop := 0; hop < 20; hop++ {
		req, err := http.NewRequest(http.MethodGet, curURL, nil)
		if err != nil {
			b.tb.Fatalf("testkit.Browser.FollowUntil(%q): %v", curURL, err)
		}
		resp := b.do(req)
		if pred != nil && pred(resp) {
			return resp
		}
		if resp.StatusCode < 300 || resp.StatusCode >= 400 {
			return resp
		}
		loc := resp.Header.Get("Location")
		if loc == "" {
			return resp
		}
		nextURL, err := resp.Request.URL.Parse(loc)
		if err != nil {
			b.tb.Fatalf("testkit.Browser.FollowUntil: parse Location %q: %v", loc, err)
		}
		if b.matchesStopHost(nextURL) {
			return resp
		}
		curURL = nextURL.String()
	}
	return b.lastResp
}

func (b *Browser) do(req *http.Request) *http.Response {
	b.tb.Helper()
	resp, err := b.client.Do(req)
	if err != nil {
		b.tb.Fatalf("testkit.Browser: %s %s: %v", req.Method, req.URL.String(), err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		b.tb.Fatalf("testkit.Browser: read body %s: %v", req.URL.String(), err)
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	b.lastResp = resp
	b.lastBody = body
	return resp
}

// LastResponse returns the most recent HTTP response received by Browser.
func (b *Browser) LastResponse() *http.Response {
	return b.lastResp
}

// LastBody returns a copy of the body from the most recent HTTP response.
func (b *Browser) LastBody() []byte {
	cp := make([]byte, len(b.lastBody))
	copy(cp, b.lastBody)
	return cp
}

// Cookies returns the cookies stored in Browser's jar for rawURL.
func (b *Browser) Cookies(rawURL string) []*http.Cookie {
	b.tb.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		b.tb.Fatalf("testkit.Browser.Cookies(%q): %v", rawURL, err)
	}
	return b.jar.Cookies(u)
}

var (
	formBlockRe = regexp.MustCompile(`(?is)<form\b([^>]*)>(.*?)</form>`)
	inputTagRe  = regexp.MustCompile(`(?is)<(?:input|textarea|button)\b([^>]*)/?>`)
	attrRe      = regexp.MustCompile(`(?is)([a-zA-Z_:][-a-zA-Z0-9_:.]*)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>` + "`" + `]+)))?`)
)

// Form extracts an HTML form matching selector (supports "#<id>", "form", or empty for first form)
// from resp and returns its action, uppercase HTTP method (default "GET"), and named fields.
func (b *Browser) Form(resp *http.Response, selector string) HTMLForm {
	b.tb.Helper()
	var rawHTML string
	if resp == nil || resp == b.lastResp {
		rawHTML = string(b.lastBody)
	} else if resp.Body != nil {
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			b.tb.Fatalf("testkit.Browser.Form: read body: %v", err)
		}
		resp.Body = io.NopCloser(bytes.NewReader(body))
		rawHTML = string(body)
	}

	wantID := ""
	sel := strings.TrimSpace(selector)
	if strings.HasPrefix(sel, "#") {
		wantID = strings.TrimPrefix(sel, "#")
	}

	matches := formBlockRe.FindAllStringSubmatch(rawHTML, -1)
	for _, m := range matches {
		attrs := parseHTMLAttrs(m[1])
		if wantID != "" && attrs["id"] != wantID {
			continue
		}
		method := strings.ToUpper(strings.TrimSpace(attrs["method"]))
		if method == "" {
			method = http.MethodGet
		}
		fields := url.Values{}
		for _, inp := range inputTagRe.FindAllStringSubmatch(m[2], -1) {
			iAttrs := parseHTMLAttrs(inp[1])
			name := iAttrs["name"]
			if name == "" {
				continue
			}
			// Skip unchecked radio/checkbox inputs.
			inpType := strings.ToLower(iAttrs["type"])
			if (inpType == "checkbox" || inpType == "radio") && !hasAttr(inp[1], "checked") {
				continue
			}
			fields.Add(name, iAttrs["value"])
		}
		return HTMLForm{
			Action: attrs["action"],
			Method: method,
			Fields: fields,
		}
	}

	b.tb.Fatalf("testkit.Browser.Form: no form matching selector %q found", selector)
	return HTMLForm{}
}

func parseHTMLAttrs(raw string) map[string]string {
	out := make(map[string]string)
	for _, m := range attrRe.FindAllStringSubmatch(raw, -1) {
		key := strings.ToLower(m[1])
		val := m[2]
		if val == "" && m[3] != "" {
			val = m[3]
		}
		if val == "" && m[4] != "" {
			val = m[4]
		}
		out[key] = html.UnescapeString(val)
	}
	return out
}

func hasAttr(raw, name string) bool {
	for _, m := range attrRe.FindAllStringSubmatch(raw, -1) {
		if strings.EqualFold(m[1], name) {
			return true
		}
	}
	return false
}

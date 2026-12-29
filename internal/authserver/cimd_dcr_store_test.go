package authserver_test

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/authserver"
	"github.com/salacoste/threads-instagram-mcp/internal/netguard"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

func tlsCertPool(t *testing.T, srv *httptest.Server) *x509.CertPool {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	return pool
}

type staticResolver map[string][]netip.Addr

func (r staticResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	if ips, ok := r[host]; ok {
		return ips, nil
	}
	return nil, errors.New("unknown host")
}

// T-11-05-1
// FR-080 AC1, FR-084 AC1
func TestCIMD_ValidDocumentResolvesAndCaches(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)

	var fetches atomic.Int64
	var failFetches atomic.Bool
	var cimdURL string

	cimdSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetches.Add(1)
		if failFetches.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "max-age=600")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"client_id":                  cimdURL,
			"client_name":                "CIMD Test Client",
			"redirect_uris":              []string{"https://client.example/cb"},
			"token_endpoint_auth_method": "none",
		})
	}))
	t.Cleanup(cimdSrv.Close)
	cimdURL = cimdSrv.URL + "/client.json"

	hc := authserver.NewCIMDHTTPClient(
		netguard.WithAllowCIDRs("127.0.0.1/32", "::1/128"),
		netguard.WithRootCAs(tlsCertPool(t, cimdSrv)),
	)
	fetcher := authserver.NewCIMDFetcher(hc, db.DB, clk)
	resolver := authserver.NewClientResolver(fetcher, db.DB)

	// 1. Initial fetch caches in oauth_clients (kind='cimd').
	client, err := resolver.Resolve(ctx, cimdURL)
	if err != nil {
		t.Fatalf("Resolve initial: %v", err)
	}
	if client.ID != cimdURL || client.Kind != authserver.ClientKindCIMD || !client.HasRedirectURI("https://client.example/cb") {
		t.Fatalf("unexpected client: %+v", client)
	}
	if fetches.Load() != 1 {
		t.Fatalf("fetches = %d, want 1", fetches.Load())
	}

	var kind string
	if err := db.SQL().QueryRowContext(ctx, `SELECT kind FROM oauth_clients WHERE client_id = ?`, cimdURL).Scan(&kind); err != nil {
		t.Fatalf("query oauth_clients: %v", err)
	}
	if kind != authserver.ClientKindCIMD {
		t.Errorf("oauth_clients.kind = %q, want cimd", kind)
	}

	// 2. At T0+9m (within max-age=600s), no new fetch occurs even if origin is down.
	clk.Advance(9 * time.Minute)
	failFetches.Store(true)
	if _, err := resolver.Resolve(ctx, cimdURL); err != nil {
		t.Fatalf("Resolve cached at +9m: %v", err)
	}
	if fetches.Load() != 1 {
		t.Fatalf("fetches at +9m = %d, want 1 (cache hit)", fetches.Load())
	}

	// 3. At T0+11m (expired), new fetch occurs; failing origin rejects with client_metadata_unavailable.
	clk.Advance(2 * time.Minute)
	_, err = resolver.Resolve(ctx, cimdURL)
	if !errors.Is(err, authserver.ErrClientMetadataUnavailable) {
		t.Fatalf("Resolve expired+failing = %v, want ErrClientMetadataUnavailable", err)
	}
	if fetches.Load() != 2 {
		t.Fatalf("fetches at +11m = %d, want 2", fetches.Load())
	}
}

// T-11-05-2
// FR-084 AC1
func TestCIMD_SSRFTargetsBlocked(t *testing.T) {
	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	auditLog := audit.NewLog(db.DB, audit.WithClock(clk))

	var listenerHits atomic.Int64
	trapSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		listenerHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(trapSrv.Close)

	cases := []struct {
		name string
		host string
		ip   string
	}{
		{name: "rfc1918", host: "private.example", ip: "10.0.0.5"},
		{name: "link_local_metadata", host: "meta.example", ip: "169.254.169.254"},
		{name: "loopback_v4", host: "rebind4.example", ip: "127.0.0.1"},
		{name: "loopback_v6", host: "rebind6.example", ip: "::1"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Production netguard policy (no loopback allowlist) + fake DNS resolver simulating DNS rebinding.
			res := staticResolver{tc.host: {netip.MustParseAddr(tc.ip)}}
			hc := authserver.NewCIMDHTTPClient(netguard.WithResolver(res))
			fetcher := authserver.NewCIMDFetcher(hc, db.DB, clk, authserver.WithCIMDAudit(auditLog))

			srv := authserver.New(authserver.Config{
				PublicURL: testPublicURL,
				DB:        db.DB,
				Clock:     clk,
				Clients:   authserver.NewClientResolver(fetcher, db.DB),
			})

			rec := doAuthorize(t, srv, url.Values{
				"client_id":             {"https://" + tc.host + "/client.json"},
				"redirect_uri":          {"https://client.example/cb"},
				"response_type":         {"code"},
				"code_challenge":        {testChallenge},
				"code_challenge_method": {"S256"},
				"resource":              {testResourceURL},
				"state":                 {"s1"},
			})
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", rec.Code)
			}
			if !strings.Contains(rec.Body.String(), "client_metadata_blocked") {
				t.Errorf("body = %q, want client_metadata_blocked", rec.Body.String())
			}
			if listenerHits.Load() != 0 {
				t.Fatalf("listener hits = %d, want 0", listenerHits.Load())
			}
		})
	}
}

// T-11-05-3
// FR-084 AC1
func TestCIMD_InvalidDocumentsRejected(t *testing.T) {
	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)

	var mode string
	var baseURL string
	cimdSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode {
		case "redirect_not_listed":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"client_id":     baseURL + "/redirect_not_listed",
				"redirect_uris": []string{"https://other.example/cb"},
			})
		case "too_large":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"client_id":"` + baseURL + `/too_large","pad":"` + strings.Repeat("x", 5121) + `"}`))
		case "client_id_mismatch":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"client_id":     "https://different.example/client.json",
				"redirect_uris": []string{"https://client.example/cb"},
			})
		case "not_json":
			_, _ = w.Write([]byte("<html>not json</html>"))
		case "redirect_302":
			http.Redirect(w, r, baseURL+"/other", http.StatusFound)
		}
	}))
	t.Cleanup(cimdSrv.Close)
	baseURL = cimdSrv.URL

	hc := authserver.NewCIMDHTTPClient(
		netguard.WithAllowCIDRs("127.0.0.1/32", "::1/128"),
		netguard.WithRootCAs(tlsCertPool(t, cimdSrv)),
	)
	fetcher := authserver.NewCIMDFetcher(hc, db.DB, clk)
	srv := authserver.New(authserver.Config{
		PublicURL: testPublicURL,
		DB:        db.DB,
		Clock:     clk,
		Clients:   authserver.NewClientResolver(fetcher, db.DB),
	})

	cases := []struct {
		name       string
		clientID   string
		wantReason string
	}{
		{name: "redirect_not_listed", clientID: baseURL + "/redirect_not_listed", wantReason: "invalid_redirect_uri"},
		{name: "too_large", clientID: baseURL + "/too_large", wantReason: "client_metadata_too_large"},
		{name: "client_id_mismatch", clientID: baseURL + "/client_id_mismatch", wantReason: "client_id_mismatch"},
		{name: "not_json", clientID: baseURL + "/not_json", wantReason: "client_metadata_invalid"},
		{name: "plain_http", clientID: "http://127.0.0.1:8080/client.json", wantReason: "client_metadata_blocked"},
		{name: "redirect_302", clientID: baseURL + "/redirect_302", wantReason: "client_metadata_blocked"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mode = tc.name
			rec := doAuthorize(t, srv, url.Values{
				"client_id":             {tc.clientID},
				"redirect_uri":          {"https://client.example/cb"},
				"response_type":         {"code"},
				"code_challenge":        {testChallenge},
				"code_challenge_method": {"S256"},
				"resource":              {testResourceURL},
				"state":                 {"s1"},
			})
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body: %s)", rec.Code, rec.Body.String())
			}
			if rec.Header().Get("Location") != "" {
				t.Errorf("unexpected redirect Location = %q", rec.Header().Get("Location"))
			}
			if !strings.Contains(rec.Body.String(), tc.wantReason) {
				t.Errorf("body = %q, want reason %q", rec.Body.String(), tc.wantReason)
			}
		})
	}
}

// T-11-05-4
// FR-080 AC1
func TestDCR_RegisterAndRejections(t *testing.T) {
	srv, db, clk, reg, _ := setupTestASWithAudit(t)

	postRegister := func(body, remoteAddr string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/register", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = remoteAddr
		rec := httptest.NewRecorder()
		srv.RegisterHandler().ServeHTTP(rec, req)
		return rec
	}

	// Valid registration + full /authorize + /token flow.
	rec := postRegister(`{"redirect_uris":["http://127.0.0.1:9999/cb"],"client_name":"legacy","token_endpoint_auth_method":"none"}`, "198.51.100.10:1234")
	if rec.Code != http.StatusCreated {
		t.Fatalf("DCR status = %d, want 201 (body: %s)", rec.Code, rec.Body.String())
	}
	var regResp struct {
		ClientID         string   `json:"client_id"`
		ClientIDIssuedAt int64    `json:"client_id_issued_at"`
		RedirectURIs     []string `json:"redirect_uris"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &regResp); err != nil {
		t.Fatalf("decode DCR response: %v", err)
	}
	if !strings.HasPrefix(regResp.ClientID, "dcr_") {
		t.Fatalf("client_id = %q, want dcr_ prefix", regResp.ClientID)
	}

	// Complete /authorize + /token with the DCR client.
	authRec := doAuthorize(t, srv, url.Values{
		"client_id":             {regResp.ClientID},
		"redirect_uri":          {"http://127.0.0.1:9999/cb"},
		"response_type":         {"code"},
		"code_challenge":        {testChallenge},
		"code_challenge_method": {"S256"},
		"resource":              {testResourceURL},
		"state":                 {"dcr-st"},
	})
	if authRec.Code != http.StatusFound {
		t.Fatalf("DCR /authorize status = %d, want 302", authRec.Code)
	}
	loc, _ := url.Parse(authRec.Header().Get("Location"))
	tokRec := doToken(t, srv, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {loc.Query().Get("code")},
		"client_id":     {regResp.ClientID},
		"redirect_uri":  {"http://127.0.0.1:9999/cb"},
		"code_verifier": {testVerifier},
		"resource":      {testResourceURL},
	})
	if tokRec.Code != http.StatusOK {
		t.Fatalf("DCR /token status = %d, body = %s", tokRec.Code, tokRec.Body.String())
	}
	var pair tokenPair
	_ = json.Unmarshal(tokRec.Body.Bytes(), &pair)
	verifier := authserver.NewOpaqueVerifier(db.DB, clk, testResourceURL, reg)
	if _, _, err := verifier.Verify(context.Background(), pair.AccessToken); err != nil {
		t.Fatalf("DCR access token verification failed: %v", err)
	}

	// Rejections.
	badCases := []struct {
		name      string
		body      string
		wantError string
	}{
		{
			name:      "javascript_uri",
			body:      `{"redirect_uris":["javascript:alert(1)"]}`,
			wantError: "invalid_redirect_uri",
		},
		{
			name:      "foreign_http_host",
			body:      `{"redirect_uris":["http://evil.example/cb"]}`,
			wantError: "invalid_redirect_uri",
		},
		{
			name:      "secret_auth_method",
			body:      `{"redirect_uris":["https://ok.example/cb"],"token_endpoint_auth_method":"client_secret_basic"}`,
			wantError: "invalid_client_metadata",
		},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			r := postRegister(tc.body, "198.51.100.11:5555")
			if r.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", r.Code)
			}
			var body map[string]string
			_ = json.Unmarshal(r.Body.Bytes(), &body)
			if body["error"] != tc.wantError {
				t.Errorf("error = %q, want %q", body["error"], tc.wantError)
			}
		})
	}

	// Rate limit: 10 per IP per hour -> 11th call gets 429.
	for i := 0; i < 10; i++ {
		r := postRegister(`{"redirect_uris":["https://ok.example/cb"]}`, "203.0.113.7:1000")
		if r.Code != http.StatusCreated {
			t.Fatalf("call %d status = %d, want 201", i+1, r.Code)
		}
	}
	r11 := postRegister(`{"redirect_uris":["https://ok.example/cb"]}`, "203.0.113.7:1001")
	if r11.Code != http.StatusTooManyRequests {
		t.Fatalf("11th call status = %d, want 429", r11.Code)
	}
}

// T-30-04-2: Stateless HMAC-SHA256 DCR (zero DB writes, PKCE S256, tamper/expiry/redirect rejections).
func TestStatelessDCR_HMACFlowAndRejections(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)

	if _, err := db.SQL().ExecContext(ctx, `
		INSERT INTO principals (id, kind, subject, created_at)
		VALUES ('pr_0001', 'oauth_subject', 'threads:1001', ?)
	`, testkit.T0.Format(time.RFC3339Nano)); err != nil {
		t.Fatalf("seed principal: %v", err)
	}

	secret := []byte("0123456789abcdef0123456789abcdef")
	srv := authserver.New(authserver.Config{
		PublicURL:          testPublicURL,
		DB:                 db.DB,
		Clock:              clk,
		IDs:                testkit.SeqIDGen(),
		Auth:               &stubAuthenticator{principal: authserver.Principal{ID: "pr_0001", Subject: "threads:1001"}},
		StatelessDCR:       true,
		StatelessDCRSecret: secret,
		StatelessDCRTTL:    2 * time.Hour,
	})

	postRegister := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/register", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "198.51.100.42:5555"
		rec := httptest.NewRecorder()
		srv.RegisterHandler().ServeHTTP(rec, req)
		return rec
	}

	// 1. Register stateless client -> 201 Created, sdcr1.* token, ZERO rows in oauth_clients.
	regRec := postRegister(`{"redirect_uris":["http://127.0.0.1:9999/cb","https://app.example/cb"],"client_name":"stateless-cli","token_endpoint_auth_method":"none"}`)
	if regRec.Code != http.StatusCreated {
		t.Fatalf("stateless DCR status = %d, want 201 (body: %s)", regRec.Code, regRec.Body.String())
	}
	var regResp struct {
		ClientID          string   `json:"client_id"`
		ClientIDIssuedAt  int64    `json:"client_id_issued_at"`
		ClientIDExpiresAt int64    `json:"client_id_expires_at"`
		RedirectURIs      []string `json:"redirect_uris"`
	}
	if err := json.Unmarshal(regRec.Body.Bytes(), &regResp); err != nil {
		t.Fatalf("decode stateless DCR response: %v", err)
	}
	if !strings.HasPrefix(regResp.ClientID, authserver.StatelessDCRPrefix) {
		t.Fatalf("client_id = %q, want %q prefix", regResp.ClientID, authserver.StatelessDCRPrefix)
	}
	if regResp.ClientIDExpiresAt != testkit.T0.Add(2*time.Hour).Unix() {
		t.Fatalf("client_id_expires_at = %d, want %d", regResp.ClientIDExpiresAt, testkit.T0.Add(2*time.Hour).Unix())
	}

	var clientRows int
	if err := db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM oauth_clients`).Scan(&clientRows); err != nil {
		t.Fatalf("count oauth_clients: %v", err)
	}
	if clientRows != 0 {
		t.Fatalf("oauth_clients rows = %d, want 0 (zero DB writes)", clientRows)
	}

	// 2. Full PKCE S256 /authorize -> /token -> /token(refresh) succeeds.
	authRec := doAuthorize(t, srv, url.Values{
		"client_id":             {regResp.ClientID},
		"redirect_uri":          {"http://127.0.0.1:9999/cb"},
		"response_type":         {"code"},
		"code_challenge":        {testChallenge},
		"code_challenge_method": {"S256"},
		"resource":              {testResourceURL},
		"state":                 {"sdcr-st"},
	})
	if authRec.Code != http.StatusFound {
		t.Fatalf("stateless DCR /authorize status = %d, want 302 (body: %s)", authRec.Code, authRec.Body.String())
	}
	loc, _ := url.Parse(authRec.Header().Get("Location"))
	code := loc.Query().Get("code")
	if code == "" {
		t.Fatalf("missing authorization code in redirect %q", authRec.Header().Get("Location"))
	}

	// Wrong PKCE verifier is rejected.
	badPKCE := doToken(t, srv, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"client_id":     {regResp.ClientID},
		"redirect_uri":  {"http://127.0.0.1:9999/cb"},
		"code_verifier": {"wrong-verifier-value-that-is-at-least-43-characters-long"},
		"resource":      {testResourceURL},
	})
	if badPKCE.Code != http.StatusBadRequest {
		t.Fatalf("wrong PKCE status = %d, want 400", badPKCE.Code)
	}

	// Valid PKCE exchange succeeds.
	tokRec := doToken(t, srv, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"client_id":     {regResp.ClientID},
		"redirect_uri":  {"http://127.0.0.1:9999/cb"},
		"code_verifier": {testVerifier},
		"resource":      {testResourceURL},
	})
	if tokRec.Code != http.StatusOK {
		t.Fatalf("stateless DCR /token status = %d, want 200 (body: %s)", tokRec.Code, tokRec.Body.String())
	}
	var pair tokenPair
	_ = json.Unmarshal(tokRec.Body.Bytes(), &pair)

	// 3. Mismatched redirect_uri rejected on /authorize (400, no redirect).
	badRedir := doAuthorize(t, srv, url.Values{
		"client_id":             {regResp.ClientID},
		"redirect_uri":          {"https://evil.example/cb"},
		"response_type":         {"code"},
		"code_challenge":        {testChallenge},
		"code_challenge_method": {"S256"},
		"resource":              {testResourceURL},
	})
	if badRedir.Code != http.StatusBadRequest || badRedir.Header().Get("Location") != "" {
		t.Fatalf("mismatched redirect_uri status=%d loc=%q, want 400 without redirect", badRedir.Code, badRedir.Header().Get("Location"))
	}

	// 4. Tampered signature rejected on /authorize and /token.
	tampered := regResp.ClientID[:len(regResp.ClientID)-1]
	if regResp.ClientID[len(regResp.ClientID)-1] == 'A' {
		tampered += "B"
	} else {
		tampered += "A"
	}
	tamperedAuth := doAuthorize(t, srv, url.Values{
		"client_id":             {tampered},
		"redirect_uri":          {"http://127.0.0.1:9999/cb"},
		"response_type":         {"code"},
		"code_challenge":        {testChallenge},
		"code_challenge_method": {"S256"},
		"resource":              {testResourceURL},
	})
	if tamperedAuth.Code != http.StatusBadRequest {
		t.Fatalf("tampered /authorize status = %d, want 400", tamperedAuth.Code)
	}
	tamperedTok := doToken(t, srv, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {pair.RefreshToken},
		"client_id":     {tampered},
	})
	if tamperedTok.Code != http.StatusBadRequest {
		t.Fatalf("tampered /token status = %d, want 400", tamperedTok.Code)
	}

	// 5. Expired stateless client_id rejected on /authorize and /token.
	clk.Advance(2*time.Hour + time.Second)
	expAuth := doAuthorize(t, srv, url.Values{
		"client_id":             {regResp.ClientID},
		"redirect_uri":          {"http://127.0.0.1:9999/cb"},
		"response_type":         {"code"},
		"code_challenge":        {testChallenge},
		"code_challenge_method": {"S256"},
		"resource":              {testResourceURL},
	})
	if expAuth.Code != http.StatusBadRequest {
		t.Fatalf("expired stateless client_id /authorize status = %d, want 400", expAuth.Code)
	}
	expTok := doToken(t, srv, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {pair.RefreshToken},
		"client_id":     {regResp.ClientID},
	})
	if expTok.Code != http.StatusBadRequest {
		t.Fatalf("expired stateless client_id /token status = %d, want 400", expTok.Code)
	}
}

// T-11-05-5
// FR-084 AC1
func FuzzCIMDDocument(f *testing.F) {
	const u = "https://client.example/meta.json"
	f.Add(u, []byte(`{"client_id":"https://client.example/meta.json","redirect_uris":["https://client.example/cb"]}`))
	f.Add(u, []byte(strings.Repeat("a", 5*1024+1)))
	f.Add(u, []byte(`{"client_id":"https://evil.example/meta.json","redirect_uris":["https://client.example/cb"]}`))
	f.Add(u, []byte(`not-json`))

	f.Fuzz(func(t *testing.T, clientURL string, body []byte) {
		c, err := authserver.ParseCIMD(clientURL, body)
		if err == nil && c.ID != clientURL {
			t.Fatalf("ParseCIMD accepted mismatched client_id %q for url %q", c.ID, clientURL)
		}
		if err == nil && len(body) > authserver.CIMDMaxBytes {
			t.Fatalf("ParseCIMD accepted oversized document (%d bytes)", len(body))
		}
	})
}

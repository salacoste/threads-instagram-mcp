package authserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/authserver"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

type stubAuthenticator struct {
	principal authserver.Principal
}

func (s *stubAuthenticator) Begin(_ http.ResponseWriter, _ *http.Request, _ authserver.PendingAuthz) {}

func (s *stubAuthenticator) Complete(_ *http.Request) (authserver.Principal, authserver.PendingAuthz, error) {
	return s.principal, authserver.PendingAuthz{}, nil
}

const (
	testPublicURL   = "https://as.example.com"
	testResourceURL = "https://as.example.com/mcp"
	testClientID    = "static_client_1"
	testRedirectURI = "https://client.example.com/cb"
	testVerifier    = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	testChallenge   = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
)

func setupTestAS(t *testing.T) (*authserver.Server, *testkit.DB, *testkit.Clock, *obs.SecretRegistry) {
	t.Helper()
	ctx := context.Background()
	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	reg := obs.NewSecretRegistry()

	if _, err := db.SQL().ExecContext(ctx, `
		INSERT INTO principals (id, kind, subject, created_at)
		VALUES ('pr_0001', 'oauth_subject', 'threads:1001', ?)
	`, testkit.T0.Format(time.RFC3339Nano)); err != nil {
		t.Fatalf("seed principal: %v", err)
	}
	if err := authserver.RegisterStaticClient(ctx, db.DB, clk, authserver.Client{
		ID:           testClientID,
		Name:         "Static Test Client",
		RedirectURIs: []string{testRedirectURI},
	}); err != nil {
		t.Fatalf("RegisterStaticClient: %v", err)
	}

	srv := authserver.New(authserver.Config{
		PublicURL: testPublicURL,
		DB:        db.DB,
		Clock:     clk,
		IDs:       testkit.SeqIDGen(),
		Auth:      &stubAuthenticator{principal: authserver.Principal{ID: "pr_0001", Subject: "threads:1001"}},
		Clients:   authserver.NewClientResolver(nil, db.DB),
		Registry:  reg,
	})
	return srv, db, clk, reg
}

func doAuthorize(t *testing.T, srv *authserver.Server, q url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/authorize?"+q.Encode(), nil)
	rec := httptest.NewRecorder()
	srv.AuthorizeHandler().ServeHTTP(rec, req)
	return rec
}

func doToken(t *testing.T, srv *authserver.Server, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	srv.TokenHandler().ServeHTTP(rec, req)
	return rec
}

// T-11-03-7
// FR-080 AC2
func TestPKCE_S256Verify(t *testing.T) {
	// RFC 7636 Appendix B test vector.
	if got := authserver.ComputeS256(testVerifier); got != testChallenge {
		t.Fatalf("ComputeS256 = %q, want %q", got, testChallenge)
	}
	if !authserver.VerifyS256(testVerifier, testChallenge) {
		t.Error("VerifyS256 returned false for RFC 7636 Appendix B vector")
	}
	if authserver.VerifyS256("wrong-verifier-with-sufficient-length-1234567890", testChallenge) {
		t.Error("VerifyS256 accepted wrong verifier")
	}
	if authserver.VerifyS256("short", authserver.ComputeS256("short")) {
		t.Error("VerifyS256 accepted verifier shorter than 43 chars")
	}
}

// T-11-03-1
// FR-080 AC1
func TestASMetadata_Document(t *testing.T) {
	srv, _, _, _ := setupTestAS(t)
	mux := http.NewServeMux()
	srv.Routes(mux)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/.well-known/oauth-authorization-server", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var doc authserver.ASMetadataDocument
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode metadata: %v", err)
	}
	if doc.Issuer != testPublicURL {
		t.Errorf("issuer = %q, want %q", doc.Issuer, testPublicURL)
	}
	if doc.AuthorizationEndpoint != testPublicURL+"/authorize" {
		t.Errorf("authorization_endpoint = %q", doc.AuthorizationEndpoint)
	}
	if doc.TokenEndpoint != testPublicURL+"/token" {
		t.Errorf("token_endpoint = %q", doc.TokenEndpoint)
	}
	if doc.RegistrationEndpoint != testPublicURL+"/register" {
		t.Errorf("registration_endpoint = %q", doc.RegistrationEndpoint)
	}
	if !slices.Equal(doc.ResponseTypesSupported, []string{"code"}) {
		t.Errorf("response_types_supported = %v", doc.ResponseTypesSupported)
	}
	if !slices.Equal(doc.GrantTypesSupported, []string{"authorization_code", "refresh_token"}) {
		t.Errorf("grant_types_supported = %v", doc.GrantTypesSupported)
	}
	if !slices.Equal(doc.CodeChallengeMethodsSupported, []string{"S256"}) {
		t.Errorf("code_challenge_methods_supported = %v", doc.CodeChallengeMethodsSupported)
	}
	if !slices.Equal(doc.TokenEndpointAuthMethodsSupported, []string{"none"}) {
		t.Errorf("token_endpoint_auth_methods_supported = %v", doc.TokenEndpointAuthMethodsSupported)
	}
	if !doc.AuthorizationResponseIssParameterSupported {
		t.Error("authorization_response_iss_parameter_supported = false, want true")
	}
	if !doc.ClientIDMetadataDocumentSupported {
		t.Error("client_id_metadata_document_supported = false, want true")
	}
	if !slices.Equal(doc.ScopesSupported, []string{"mcp"}) {
		t.Errorf("scopes_supported = %v", doc.ScopesSupported)
	}
}

// T-11-03-2
// FR-080 AC2
func TestAuthorize_PKCEAndResourceRequired(t *testing.T) {
	srv, db, _, _ := setupTestAS(t)

	cases := []struct {
		name       string
		params     url.Values
		wantStatus int
		wantErr    string
		noRedirect bool
	}{
		{
			name: "no_challenge",
			params: url.Values{
				"client_id":     {testClientID},
				"redirect_uri":  {testRedirectURI},
				"response_type": {"code"},
				"resource":      {testResourceURL},
				"state":         {"st1"},
			},
			wantStatus: http.StatusFound,
			wantErr:    "invalid_request",
		},
		{
			name: "plain_method_rejected",
			params: url.Values{
				"client_id":             {testClientID},
				"redirect_uri":          {testRedirectURI},
				"response_type":         {"code"},
				"code_challenge":        {testVerifier},
				"code_challenge_method": {"plain"},
				"resource":              {testResourceURL},
				"state":                 {"st2"},
			},
			wantStatus: http.StatusFound,
			wantErr:    "invalid_request",
		},
		{
			name: "no_resource",
			params: url.Values{
				"client_id":             {testClientID},
				"redirect_uri":          {testRedirectURI},
				"response_type":         {"code"},
				"code_challenge":        {testChallenge},
				"code_challenge_method": {"S256"},
				"state":                 {"st3"},
			},
			wantStatus: http.StatusFound,
			wantErr:    "invalid_target",
		},
		{
			name: "foreign_resource",
			params: url.Values{
				"client_id":             {testClientID},
				"redirect_uri":          {testRedirectURI},
				"response_type":         {"code"},
				"code_challenge":        {testChallenge},
				"code_challenge_method": {"S256"},
				"resource":              {"https://evil.example/mcp"},
				"state":                 {"st4"},
			},
			wantStatus: http.StatusFound,
			wantErr:    "invalid_target",
		},
		{
			name: "unknown_client",
			params: url.Values{
				"client_id":             {"unknown_client"},
				"redirect_uri":          {testRedirectURI},
				"response_type":         {"code"},
				"code_challenge":        {testChallenge},
				"code_challenge_method": {"S256"},
				"resource":              {testResourceURL},
				"state":                 {"st5"},
			},
			wantStatus: http.StatusBadRequest,
			noRedirect: true,
		},
		{
			name: "wrong_redirect_uri",
			params: url.Values{
				"client_id":             {testClientID},
				"redirect_uri":          {"https://attacker.example/cb"},
				"response_type":         {"code"},
				"code_challenge":        {testChallenge},
				"code_challenge_method": {"S256"},
				"resource":              {testResourceURL},
				"state":                 {"st6"},
			},
			wantStatus: http.StatusBadRequest,
			noRedirect: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doAuthorize(t, srv, tc.params)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body: %s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.noRedirect {
				if rec.Header().Get("Location") != "" {
					t.Errorf("unexpected redirect Location = %q", rec.Header().Get("Location"))
				}
				return
			}
			loc, err := url.Parse(rec.Header().Get("Location"))
			if err != nil {
				t.Fatalf("parse Location: %v", err)
			}
			if loc.Query().Get("error") != tc.wantErr {
				t.Errorf("redirect error = %q, want %q", loc.Query().Get("error"), tc.wantErr)
			}
			if loc.Query().Get("state") != tc.params.Get("state") {
				t.Errorf("redirect state = %q, want %q", loc.Query().Get("state"), tc.params.Get("state"))
			}
			if loc.Query().Get("iss") != testPublicURL {
				t.Errorf("redirect iss = %q, want %q", loc.Query().Get("iss"), testPublicURL)
			}
		})
	}

	var codeCount int
	if err := db.SQL().QueryRowContext(context.Background(), `SELECT COUNT(*) FROM oauth_codes`).Scan(&codeCount); err != nil {
		t.Fatalf("count oauth_codes: %v", err)
	}
	if codeCount != 0 {
		t.Errorf("oauth_codes count = %d, want 0 after rejected /authorize calls", codeCount)
	}
}

// T-11-03-3
// FR-080 AC2
func TestAuthorize_SuccessCarriesCodeStateIss(t *testing.T) {
	srv, db, _, _ := setupTestAS(t)
	rec := doAuthorize(t, srv, url.Values{
		"client_id":             {testClientID},
		"redirect_uri":          {testRedirectURI},
		"response_type":         {"code"},
		"code_challenge":        {testChallenge},
		"code_challenge_method": {"S256"},
		"resource":              {testResourceURL},
		"state":                 {"xyz-state"},
	})
	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302", rec.Code)
	}
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse Location: %v", err)
	}
	code := loc.Query().Get("code")
	if code == "" {
		t.Fatal("missing code in redirect")
	}
	if loc.Query().Get("state") != "xyz-state" {
		t.Errorf("state = %q, want xyz-state", loc.Query().Get("state"))
	}
	if loc.Query().Get("iss") != testPublicURL {
		t.Errorf("iss = %q, want %q", loc.Query().Get("iss"), testPublicURL)
	}

	// Ensure raw code is never stored in oauth_codes (only sha256 hash).
	var rawCount int
	if err := db.SQL().QueryRowContext(context.Background(), `SELECT COUNT(*) FROM oauth_codes WHERE code_hash = ?`, code).Scan(&rawCount); err != nil {
		t.Fatalf("query raw code: %v", err)
	}
	if rawCount != 0 {
		t.Fatal("raw authorization code was stored unhashed in oauth_codes")
	}
}

func issueTestCode(t *testing.T, srv *authserver.Server) string {
	t.Helper()
	rec := doAuthorize(t, srv, url.Values{
		"client_id":             {testClientID},
		"redirect_uri":          {testRedirectURI},
		"response_type":         {"code"},
		"code_challenge":        {testChallenge},
		"code_challenge_method": {"S256"},
		"resource":              {testResourceURL},
		"state":                 {"s1"},
	})
	if rec.Code != http.StatusFound {
		t.Fatalf("authorize status = %d", rec.Code)
	}
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse redirect: %v", err)
	}
	return loc.Query().Get("code")
}

// T-11-03-4
// FR-080 AC3
func TestToken_ExchangeIssuesOneHourAccessToken(t *testing.T) {
	srv, db, clk, reg := setupTestAS(t)
	code := issueTestCode(t, srv)

	rec := doToken(t, srv, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"client_id":     {testClientID},
		"redirect_uri":  {testRedirectURI},
		"code_verifier": {testVerifier},
		"resource":      {testResourceURL},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("token status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		AccessToken  string `json:"access_token"`
		TokenType    string `json:"token_type"`
		ExpiresIn    int    `json:"expires_in"`
		RefreshToken string `json:"refresh_token"`
		Scope        string `json:"scope"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode token response: %v", err)
	}
	if resp.TokenType != "Bearer" || resp.ExpiresIn != 3600 || resp.Scope != "mcp" {
		t.Errorf("unexpected token metadata: %+v", resp)
	}
	if resp.AccessToken == "" || resp.RefreshToken == "" {
		t.Fatalf("empty access or refresh token: %+v", resp)
	}

	// Ensure raw tokens are never stored in oauth_tokens and are registered in SecretRegistry.
	var rawTokCount int
	if err := db.SQL().QueryRowContext(context.Background(), `SELECT COUNT(*) FROM oauth_tokens WHERE token_hash IN (?, ?)`, resp.AccessToken, resp.RefreshToken).Scan(&rawTokCount); err != nil {
		t.Fatalf("check raw tokens: %v", err)
	}
	if rawTokCount != 0 {
		t.Fatal("raw access or refresh token was stored unhashed in oauth_tokens")
	}
	if strings.Contains(reg.RedactString(resp.AccessToken+" "+resp.RefreshToken), resp.AccessToken) {
		t.Error("access_token not registered in SecretRegistry")
	}

	verifier := authserver.NewOpaqueVerifier(db.DB, clk, testResourceURL, reg)
	rs := authserver.RSMiddleware(verifier, authserver.PRMURL(testPublicURL), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// Valid at +59m.
	clk.Advance(59 * time.Minute)
	req59 := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req59.Header.Set("Authorization", "Bearer "+resp.AccessToken)
	rec59 := httptest.NewRecorder()
	rs.ServeHTTP(rec59, req59)
	if rec59.Code != http.StatusOK {
		t.Fatalf("RS at +59m status = %d, want 200", rec59.Code)
	}

	// Expired at +61m.
	clk.Advance(2 * time.Minute)
	req61 := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req61.Header.Set("Authorization", "Bearer "+resp.AccessToken)
	rec61 := httptest.NewRecorder()
	rs.ServeHTTP(rec61, req61)
	if rec61.Code != http.StatusUnauthorized {
		t.Fatalf("RS at +61m status = %d, want 401", rec61.Code)
	}
}

// T-11-03-5
// FR-080 AC2
func TestToken_ExchangeRejections(t *testing.T) {
	cases := []struct {
		name      string
		mutate    func(clk *testkit.Clock, form url.Values)
		wantError string
	}{
		{
			name:      "wrong_verifier",
			mutate:    func(_ *testkit.Clock, f url.Values) { f.Set("code_verifier", strings.Repeat("a", 43)) },
			wantError: "invalid_grant",
		},
		{
			name:      "wrong_redirect_uri",
			mutate:    func(_ *testkit.Clock, f url.Values) { f.Set("redirect_uri", "https://other.example/cb") },
			wantError: "invalid_grant",
		},
		{
			name:      "wrong_resource",
			mutate:    func(_ *testkit.Clock, f url.Values) { f.Set("resource", "https://other.example/mcp") },
			wantError: "invalid_target",
		},
		{
			name:      "expired_code",
			mutate:    func(clk *testkit.Clock, _ url.Values) { clk.Advance(61 * time.Second) },
			wantError: "invalid_grant",
		},
		{
			name:      "unsupported_grant_type",
			mutate:    func(_ *testkit.Clock, f url.Values) { f.Set("grant_type", "password") },
			wantError: "unsupported_grant_type",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _, clk, _ := setupTestAS(t)
			code := issueTestCode(t, srv)
			form := url.Values{
				"grant_type":    {"authorization_code"},
				"code":          {code},
				"client_id":     {testClientID},
				"redirect_uri":  {testRedirectURI},
				"code_verifier": {testVerifier},
				"resource":      {testResourceURL},
			}
			tc.mutate(clk, form)
			rec := doToken(t, srv, form)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body: %s)", rec.Code, rec.Body.String())
			}
			var body map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode error JSON: %v", err)
			}
			if body["error"] != tc.wantError {
				t.Errorf("error = %q, want %q", body["error"], tc.wantError)
			}
		})
	}
}

// T-11-03-6
// FR-080 AC3
func TestToken_CodeReuseRevokesIssuedTokens(t *testing.T) {
	srv, db, clk, reg := setupTestAS(t)
	code := issueTestCode(t, srv)

	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"client_id":     {testClientID},
		"redirect_uri":  {testRedirectURI},
		"code_verifier": {testVerifier},
		"resource":      {testResourceURL},
	}

	rec1 := doToken(t, srv, form)
	if rec1.Code != http.StatusOK {
		t.Fatalf("first exchange status = %d", rec1.Code)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(rec1.Body.Bytes(), &tok); err != nil {
		t.Fatalf("decode token: %v", err)
	}

	verifier := authserver.NewOpaqueVerifier(db.DB, clk, testResourceURL, reg)
	rs := authserver.RSMiddleware(verifier, authserver.PRMURL(testPublicURL), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// Access token works before code reuse.
	reqBefore := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	reqBefore.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	recBefore := httptest.NewRecorder()
	rs.ServeHTTP(recBefore, reqBefore)
	if recBefore.Code != http.StatusOK {
		t.Fatalf("RS before code reuse = %d, want 200", recBefore.Code)
	}

	// Second exchange of the same code -> 400 invalid_grant AND revokes issued access token.
	rec2 := doToken(t, srv, form)
	if rec2.Code != http.StatusBadRequest {
		t.Fatalf("reused code status = %d, want 400", rec2.Code)
	}
	var errBody map[string]string
	_ = json.Unmarshal(rec2.Body.Bytes(), &errBody)
	if errBody["error"] != "invalid_grant" {
		t.Errorf("error = %q, want invalid_grant", errBody["error"])
	}

	// Now the previously issued access token MUST get 401 on /mcp!
	reqAfter := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	reqAfter.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	recAfter := httptest.NewRecorder()
	rs.ServeHTTP(recAfter, reqAfter)
	if recAfter.Code != http.StatusUnauthorized {
		t.Fatalf("RS after code reuse = %d, want 401", recAfter.Code)
	}
}

package testkit_test

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

type jwksDoc struct {
	Keys []struct {
		Kty string `json:"kty"`
		Kid string `json:"kid"`
		Alg string `json:"alg"`
		N   string `json:"n"`
		E   string `json:"e"`
	} `json:"keys"`
}

func fetchJWKS(t *testing.T, idp *testkit.FakeIdP) jwksDoc {
	t.Helper()
	resp, err := idp.Client().Get(idp.URL + "/jwks.json")
	if err != nil {
		t.Fatalf("GET /jwks.json: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /jwks.json status = %d", resp.StatusCode)
	}
	var doc jwksDoc
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		t.Fatalf("decode JWKS: %v", err)
	}
	return doc
}

func verifyRS256WithJWKS(t *testing.T, token string, doc jwksDoc) (kid string, payload map[string]any) {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("expected 3 JWT segments, got %d", len(parts))
	}
	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatalf("decode header: %v", err)
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		t.Fatalf("unmarshal header: %v", err)
	}
	if hdr.Alg != "RS256" {
		t.Fatalf("alg = %q, want RS256", hdr.Alg)
	}

	var pub *rsa.PublicKey
	for _, k := range doc.Keys {
		if k.Kid == hdr.Kid {
			nBytes, err := base64.RawURLEncoding.DecodeString(k.N)
			if err != nil {
				t.Fatalf("decode n: %v", err)
			}
			eBytes, err := base64.RawURLEncoding.DecodeString(k.E)
			if err != nil {
				t.Fatalf("decode e: %v", err)
			}
			pub = &rsa.PublicKey{
				N: new(big.Int).SetBytes(nBytes),
				E: int(new(big.Int).SetBytes(eBytes).Int64()),
			}
			break
		}
	}
	if pub == nil {
		t.Fatalf("kid %q not found in JWKS", hdr.Kid)
	}

	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatalf("decode sig: %v", err)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig); err != nil {
		t.Fatalf("RS256 signature verification failed: %v", err)
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if err := json.Unmarshal(payloadBytes, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	return hdr.Kid, payload
}

// T-11-01-1
// FR-083 AC1
func TestFakeIdP_MintVerifiesAgainstJWKS(t *testing.T) {
	idp := testkit.NewFakeIdP(t)
	tok := idp.Mint(testkit.Claims{
		Iss:   idp.URL,
		Sub:   "user-1",
		Aud:   []string{"https://srv.example/mcp"},
		Scope: "mcp",
		Exp:   testkit.T0.Add(time.Hour),
		Iat:   testkit.T0,
	})

	doc := fetchJWKS(t, idp)
	kid, payload := verifyRS256WithJWKS(t, tok, doc)
	if kid != "k1" {
		t.Errorf("kid = %q, want k1", kid)
	}
	if payload["sub"] != "user-1" || payload["scope"] != "mcp" || payload["aud"] != "https://srv.example/mcp" {
		t.Errorf("unexpected payload: %+v", payload)
	}

	// Verify OIDC discovery document too.
	resp, err := idp.Client().Get(idp.URL + "/.well-known/openid-configuration")
	if err != nil {
		t.Fatalf("GET discovery: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var disc map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&disc); err != nil {
		t.Fatalf("decode discovery: %v", err)
	}
	if disc["issuer"] != idp.URL || disc["jwks_uri"] != idp.URL+"/jwks.json" {
		t.Errorf("unexpected discovery doc: %+v", disc)
	}
}

// T-11-01-2
// FR-083 AC1
func TestFakeIdP_RotateKeyPublishesBothKeys(t *testing.T) {
	idp := testkit.NewFakeIdP(t)
	tok1 := idp.Mint(testkit.Claims{Sub: "u1", Exp: testkit.T0.Add(time.Hour)})
	idp.RotateKey()
	tok2 := idp.Mint(testkit.Claims{Sub: "u2", Exp: testkit.T0.Add(time.Hour)})

	doc := fetchJWKS(t, idp)
	if len(doc.Keys) != 2 {
		t.Fatalf("JWKS keys count = %d, want 2", len(doc.Keys))
	}
	kid1, _ := verifyRS256WithJWKS(t, tok1, doc)
	kid2, _ := verifyRS256WithJWKS(t, tok2, doc)
	if kid1 != "k1" || kid2 != "k2" {
		t.Errorf("kids = (%q, %q), want (k1, k2)", kid1, kid2)
	}
}

// T-11-01-3
// FR-080 AC2
func TestBrowser_CookiesAndRedirects(t *testing.T) {
	var seenCookies []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /step1", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "sid", Value: "1", Path: "/"})
		http.Redirect(w, r, "/step2", http.StatusFound)
	})
	mux.HandleFunc("GET /step2", func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie("sid")
		if err == nil {
			seenCookies = append(seenCookies, c.Value)
		}
		http.Redirect(w, r, "/step3", http.StatusFound)
	})
	mux.HandleFunc("GET /step3", func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie("sid")
		if err == nil {
			seenCookies = append(seenCookies, c.Value)
		}
		http.Redirect(w, r, "https://client.example/callback?code=ok", http.StatusFound)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	br := testkit.NewBrowser(t).StopAtHost("client.example")
	resp := br.Get(srv.URL + "/step1")

	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want 302", resp.StatusCode)
	}
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatalf("parse Location: %v", err)
	}
	if loc.Hostname() != "client.example" {
		t.Errorf("Location host = %q, want client.example", loc.Hostname())
	}
	if len(seenCookies) != 2 || seenCookies[0] != "1" || seenCookies[1] != "1" {
		t.Errorf("seenCookies = %v, want [1 1]", seenCookies)
	}
	if br.LastResponse() != resp {
		t.Error("LastResponse() did not return the latest response")
	}
}

// T-11-01-4
// FR-086 AC1
func TestBrowser_FormExtraction(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "csrf="+r.Form.Get("csrf"))
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<!doctype html><html><body>
<form id="other" method="get" action="/other"><input name="x" value="1"></form>
<form id="approve" method="post" action="/x"><input type="hidden" name="csrf" value="abc"></form>
</body></html>`)
	}))
	t.Cleanup(srv.Close)

	br := testkit.NewBrowser(t)
	resp := br.Get(srv.URL + "/page")
	form := br.Form(resp, "#approve")

	if form.Action != "/x" {
		t.Errorf("Action = %q, want /x", form.Action)
	}
	if form.Method != http.MethodPost {
		t.Errorf("Method = %q, want POST", form.Method)
	}
	if got := form.Fields.Get("csrf"); got != "abc" {
		t.Errorf("Fields[csrf] = %q, want abc", got)
	}

	postResp := br.PostForm(srv.URL+form.Action, form.Fields)
	if postResp.StatusCode != http.StatusOK {
		t.Fatalf("PostForm status = %d, want 200", postResp.StatusCode)
	}
	if got := string(br.LastBody()); got != "csrf=abc" {
		t.Errorf("POST body = %q, want csrf=abc", got)
	}
}

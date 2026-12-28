package metafake

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// App is a registered Meta OAuth app in the fake.
type App struct {
	ClientID     string
	ClientSecret string
	RedirectURIs []string
}

type app struct {
	App
}

// SeedApp registers an OAuth app and its allowed redirect URIs.
func (f *Fake) SeedApp(a App) {
	if a.ClientID == "" {
		f.t.Fatalf("metafake: SeedApp needs a ClientID")
	}
	f.c.mu.Lock()
	defer f.c.mu.Unlock()
	cp := a
	cp.RedirectURIs = append([]string(nil), a.RedirectURIs...)
	f.c.apps[a.ClientID] = &app{App: cp}
}

// Grant controls what OAuthControl.Approve returns for an authorize URL.
type Grant struct {
	Scopes    []string
	Deny      bool
	AccountID string
}

type oauthCode struct {
	code        string
	clientID    string
	redirectURI string
	acctID      string
	scopes      []string
	used        bool
}

// OAuthControl drives Meta OAuth approvals in tests.
type OAuthControl struct{ c *core }

// OAuth returns the OAuth control surface.
func (f *Fake) OAuth() *OAuthControl { return &OAuthControl{f.c} }

// Approve validates authorizeURL (client_id, redirect_uri, state, scope), issues a one-time code
// (unless g.Deny is true), and returns the redirect URL carrying code (or error=access_denied) and state.
func (o *OAuthControl) Approve(authorizeURL string, g Grant) (string, error) {
	parsed, err := url.Parse(authorizeURL)
	if err != nil {
		return "", fmt.Errorf("metafake: invalid authorize URL: %w", err)
	}
	q := parsed.Query()
	clientID := q.Get("client_id")
	redirectURI := q.Get("redirect_uri")
	state := q.Get("state")
	scopeParam := q.Get("scope")

	if clientID == "" {
		return "", fmt.Errorf("metafake: authorize URL missing client_id")
	}
	if redirectURI == "" {
		return "", fmt.Errorf("metafake: authorize URL missing redirect_uri")
	}
	if state == "" {
		return "", fmt.Errorf("metafake: authorize URL missing state")
	}
	if scopeParam == "" {
		return "", fmt.Errorf("metafake: authorize URL missing scope")
	}

	redir, err := url.Parse(redirectURI)
	if err != nil || redir.Scheme == "" || redir.Host == "" {
		return "", fmt.Errorf("metafake: invalid redirect_uri %q", redirectURI)
	}

	o.c.mu.Lock()
	defer o.c.mu.Unlock()

	registered := o.c.apps[clientID]
	if registered == nil {
		return "", fmt.Errorf("metafake: unknown client_id %q", clientID)
	}
	if !slices.Contains(registered.RedirectURIs, redirectURI) {
		return "", fmt.Errorf("metafake: unregistered redirect_uri %q for client_id %q", redirectURI, clientID)
	}

	rq := redir.Query()
	rq.Set("state", state)
	if g.Deny {
		rq.Set("error", "access_denied")
		redir.RawQuery = rq.Encode()
		return redir.String(), nil
	}

	acctID := g.AccountID
	if acctID == "" {
		if len(o.c.accountOrder) > 0 {
			acctID = o.c.accountOrder[0]
		} else {
			acctID = OneAccountID
		}
	}

	var scopes []string
	if g.Scopes != nil {
		scopes = append([]string{}, g.Scopes...)
	} else {
		for _, s := range strings.Split(scopeParam, ",") {
			if s = strings.TrimSpace(s); s != "" {
				scopes = append(scopes, s)
			}
		}
	}

	o.c.nCode++
	code := fmt.Sprintf("mf_code_%04d", o.c.nCode)
	o.c.oauthCodes[code] = &oauthCode{
		code:        code,
		clientID:    clientID,
		redirectURI: redirectURI,
		acctID:      acctID,
		scopes:      scopes,
	}

	rq.Set("code", code)
	redir.RawQuery = rq.Encode()
	return redir.String(), nil
}

// handleOAuthAccessToken serves POST /oauth/access_token. Each issued code is accepted once;
// a second exchange returns the oauth_code_used fixture error.
func handleOAuthAccessToken(x *exchange) response {
	code := x.params.Get("code")
	oc := x.c.oauthCodes[code]
	if oc == nil {
		return x.fail("error_invalid_param")
	}
	if oc.used {
		return x.fail("oauth_code_used")
	}
	oc.used = true

	a := x.c.accounts[oc.acctID]
	if a == nil {
		return x.fail("error_invalid_param")
	}
	// Reconnecting clears the private-profile flag (STORY-03-07 AC4).
	a.Private = false
	x.acct = a

	x.c.nToken++
	tokVal := fmt.Sprintf("mf_short_tok_%04d", x.c.nToken)
	x.c.tokens[tokVal] = &token{
		acct:           a.ID,
		scopes:         append([]string{}, oc.scopes...),
		shortLived:     true,
		expiresAt:      x.now.Add(time.Hour),
		grantExpiresAt: x.now.Add(90 * 24 * time.Hour),
	}

	body := x.tmpl("oauth_access_token")
	set(body, "access_token", tokVal)
	set(body, "token_type", "bearer")
	if uid, err := strconv.ParseInt(a.ID, 10, 64); err == nil {
		set(body, "user_id", uid)
	} else {
		set(body, "user_id", a.ID)
	}
	return x.ok(body)
}

// handleDebugToken serves GET /debug_token?input_token=<tok>.
func handleDebugToken(x *exchange) response {
	inputVal := x.params.Get("input_token")
	if inputVal == "" {
		inputVal = x.tokenValue
	}
	target := x.c.tokens[inputVal]
	if target == nil {
		return x.fail("error_token_expired")
	}
	acct := x.c.accounts[target.acct]
	if acct == nil {
		return x.fail("error_token_expired")
	}
	x.acct = acct

	body := x.tmpl("debug_token_valid")
	data := obj(body, "data")
	if data != nil {
		set(data, "user_id", target.acct)
		set(data, "is_valid", !target.expired && x.now.Before(target.expiresAt))
		set(data, "expires_at", target.expiresAt.Unix())
		if !target.grantExpiresAt.IsZero() {
			set(data, "data_access_expires_at", target.grantExpiresAt.Unix())
		} else {
			delete(data, "data_access_expires_at")
		}
		scopes := target.effectiveScopes(acct)
		outScopes := make([]any, len(scopes))
		for i, s := range scopes {
			outScopes[i] = s
		}
		set(data, "scopes", outScopes)
	}
	return x.ok(body)
}

// hasScope reports whether the current token/account holds the named Threads permission.
func (x *exchange) hasScope(scope string) bool {
	if x.tok == nil || x.acct == nil {
		return false
	}
	return slices.Contains(x.tok.effectiveScopes(x.acct), scope)
}

func (t *token) effectiveScopes(a *account) []string {
	if t.scopes != nil {
		return t.scopes
	}
	if a != nil {
		return a.Scopes
	}
	return nil
}

// failGraph renders a Graph error response with the given HTTP status, code, optional subcode, and message.
func (x *exchange) failGraph(status, code, subcode int, msg string) response {
	errObj := map[string]any{
		"message":    msg,
		"type":       "OAuthException",
		"code":       code,
		"fbtrace_id": "A0000000000",
	}
	if subcode != 0 {
		errObj["error_subcode"] = subcode
	}
	x.outcome = "error:" + strconv.Itoa(code)
	return response{status: status, body: encodeJSON(map[string]any{"error": errObj})}
}

// Unused import guard for http.
var _ = http.StatusOK

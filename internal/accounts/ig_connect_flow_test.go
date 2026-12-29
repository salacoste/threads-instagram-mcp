package accounts_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

func newIGTestEnv(t *testing.T) (*testkit.DB, *accounts.Registry, *accounts.TokenStore, *audit.Log, *metafake.Fake) {
	t.Helper()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t)
	idg := testkit.SeqIDGen()
	mf := metafake.New(t)
	secReg := obs.NewSecretRegistry()
	env := secrets.NewEnvelope(secrets.StaticKEK("kek_test", bytes.Repeat([]byte{0x33}, secrets.KEKSize)))
	toks := accounts.NewTokenStore(db.DB, env, clk, secReg)
	al := audit.NewLog(db.DB, audit.WithClock(clk), audit.WithRegistry(secReg))
	reg := accounts.NewRegistry(
		db.DB,
		toks,
		clk,
		idg,
		accounts.WithIGDoer(&http.Client{Transport: mf.RoundTripper()}),
		accounts.WithAuditLog(al),
	)
	return db, reg, toks, al, mf
}

// T-16-03-4
// FR-110 AC1
func TestFlow_IGConnectUnified_Success(t *testing.T) {
	ctx := context.Background()
	db, reg, _, _, mf := newIGTestEnv(t)
	mf.Seed("ig-unified-one")

	refs, err := reg.ConnectInstagram(ctx, domain.AuthUnified, accounts.Credential{
		PrincipalID: "local",
		AccessToken: metafake.IGUnifiedToken,
	})
	if err != nil {
		t.Fatalf("ConnectInstagram(unified): %v", err)
	}
	if len(refs) != 1 {
		t.Fatalf("len(refs) = %d, want 1", len(refs))
	}
	acct, err := reg.Get(ctx, "local", refs[0].ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if acct.Platform != accounts.PlatformInstagram {
		t.Errorf("Platform = %q, want instagram", acct.Platform)
	}
	if acct.AuthProfile != string(domain.AuthUnified) {
		t.Errorf("AuthProfile = %q, want unified", acct.AuthProfile)
	}
	if acct.MetaUserID != metafake.IGUnifiedAccountID {
		t.Errorf("MetaUserID = %q, want %q", acct.MetaUserID, metafake.IGUnifiedAccountID)
	}
	if !acct.IsDefault {
		t.Errorf("first IG account should become IG default")
	}

	// Token stored in vault as ciphertext only (plaintext must not appear in DB).
	var ct []byte
	if err := db.SQL().QueryRowContext(ctx, `SELECT ct FROM tokens WHERE account_id = ?`, acct.ID).Scan(&ct); err != nil {
		t.Fatalf("query token ct: %v", err)
	}
	if len(ct) == 0 || bytes.Contains(ct, []byte(metafake.IGUnifiedToken)) {
		t.Fatalf("token ciphertext must be non-empty and must not contain plaintext token")
	}
}

// T-16-03-5
// FR-110 AC1
func TestFlow_IGConnectFBLoginPage_TwoPages(t *testing.T) {
	ctx := context.Background()
	_, reg, _, _, mf := newIGTestEnv(t)

	// Seed two IG business accounts linked to two Facebook Pages under the same user token.
	const secondIGID = "17841400000010099"
	mf.SeedIGAccount(metafake.IGAccount{
		IGUserID:    secondIGID,
		Username:    "metafake_ig_fbpage_2",
		Name:        "Metafake IG FB Page 2",
		AccountType: "BUSINESS",
		Profile:     metafake.IGProfileFBLoginPage,
		PageID:      "109876543210002",
		PageName:    "Metafake Linked Page 2",
	})
	mf.SeedIGAccount(metafake.IGAccount{
		IGUserID:    metafake.IGFBPageAccountID,
		Username:    metafake.IGFBPageUsername,
		Name:        "Metafake IG FB Page 1",
		AccountType: "BUSINESS",
		Profile:     metafake.IGProfileFBLoginPage,
		PageID:      metafake.IGFBPageID,
		PageName:    metafake.IGFBPageName,
		Token:       metafake.IGFBPageToken,
		ExtraPages: []metafake.IGPageLink{
			{
				PageID:   "109876543210002",
				PageName: "Metafake Linked Page 2",
				IGUserID: secondIGID,
			},
		},
	})

	refs, err := reg.ConnectInstagram(ctx, domain.AuthFBLoginPage, accounts.Credential{
		PrincipalID: "local",
		AccessToken: metafake.IGFBPageToken,
	})
	if err != nil {
		t.Fatalf("ConnectInstagram(fb_login_page): %v", err)
	}
	if len(refs) != 2 {
		t.Fatalf("len(refs) = %d, want 2", len(refs))
	}

	a1, err := reg.Get(ctx, "local", refs[0].ID)
	if err != nil {
		t.Fatalf("Get(a1): %v", err)
	}
	a2, err := reg.Get(ctx, "local", refs[1].ID)
	if err != nil {
		t.Fatalf("Get(a2): %v", err)
	}
	if a1.AuthProfile != string(domain.AuthFBLoginPage) || a2.AuthProfile != string(domain.AuthFBLoginPage) {
		t.Errorf("auth_profiles = (%q, %q), want fb_login_page", a1.AuthProfile, a2.AuthProfile)
	}
	if !a1.IsDefault || a2.IsDefault {
		t.Errorf("defaults = (a1=%v, a2=%v), want (true, false)", a1.IsDefault, a2.IsDefault)
	}

	// Reconnecting a third account must NOT steal default when an IG default already exists.
	mf.SeedIGAccount(metafake.IGAccount{
		IGUserID:    "17841400000010100",
		Username:    "metafake_ig_fbpage_3",
		AccountType: "BUSINESS",
		Profile:     metafake.IGProfileFBLoginPage,
		PageID:      "109876543210003",
		PageName:    "Metafake Linked Page 3",
		Token:       "FAKE_FB_PAGE_TOK_0003",
	})
	refs3, err := reg.ConnectInstagram(ctx, domain.AuthFBLoginPage, accounts.Credential{
		PrincipalID: "local",
		AccessToken: "FAKE_FB_PAGE_TOK_0003",
	})
	if err != nil {
		t.Fatalf("ConnectInstagram(3rd): %v", err)
	}
	a3, _ := reg.Get(ctx, "local", refs3[0].ID)
	if a3.IsDefault {
		t.Errorf("3rd IG account stole default; want IsDefault=false")
	}
}

// T-16-03-6
// FR-110 AC1
func TestFlow_IGConnectIGLogin_ExchangeAndNoApp(t *testing.T) {
	ctx := context.Background()
	db, reg, _, _, mf := newIGTestEnv(t)
	mf.Seed("ig-login-one")

	// Case 1: no ig_login-capable meta_app configured -> invalid_argument with deprecation hint.
	_, err := reg.ConnectInstagram(ctx, domain.AuthIGLogin, accounts.Credential{
		PrincipalID: "local",
		Code:        "short_code_1",
		RedirectURI: "http://127.0.0.1:8787/oauth/meta/callback",
	})
	e, ok := errs.As(err)
	if !ok || e.Code != errs.CodeInvalidArgument {
		t.Fatalf("without meta_app err = %v, want invalid_argument", err)
	}
	wantHint := "Instagram Login works only for apps created before November 2026; use fb_login_page or unified"
	if !strings.Contains(e.Hint, wantHint) {
		t.Errorf("Hint = %q, want to contain %q", e.Hint, wantHint)
	}

	// Case 2: configure an instagram meta_app and exchange short-lived code -> long-lived IGAA token.
	if _, err := db.SQL().ExecContext(ctx, `
		INSERT INTO meta_apps (id, platform, client_id, client_secret_ct, redirect_uri)
		VALUES ('ig_app_1', 'instagram', 'ig_client_1', X'736563726574', 'http://127.0.0.1:8787/oauth/meta/callback')
	`); err != nil {
		t.Fatalf("insert meta_apps: %v", err)
	}

	refs, err := reg.ConnectInstagram(ctx, domain.AuthIGLogin, accounts.Credential{
		PrincipalID: "local",
		Code:        "short_code_2",
		RedirectURI: "http://127.0.0.1:8787/oauth/meta/callback",
	})
	if err != nil {
		t.Fatalf("ConnectInstagram(ig_login): %v", err)
	}
	if len(refs) != 1 {
		t.Fatalf("len(refs) = %d, want 1", len(refs))
	}
	acct, err := reg.Get(ctx, "local", refs[0].ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if acct.AuthProfile != string(domain.AuthIGLogin) {
		t.Errorf("AuthProfile = %q, want ig_login", acct.AuthProfile)
	}
	if acct.MetaUserID != metafake.IGLoginAccountID {
		t.Errorf("MetaUserID = %q, want %q", acct.MetaUserID, metafake.IGLoginAccountID)
	}
}

// T-16-03-7
// FR-110 AC3
func TestFlow_IGConnect_PersonalAccountRejected(t *testing.T) {
	ctx := context.Background()
	db, reg, _, _, mf := newIGTestEnv(t)
	mf.Seed("ig-personal")

	_, err := reg.ConnectInstagram(ctx, domain.AuthUnified, accounts.Credential{
		PrincipalID: "local",
		AccessToken: metafake.IGPersonalToken,
	})
	e, ok := errs.As(err)
	if !ok || e.Code != errs.CodeAccountIneligible {
		t.Fatalf("ConnectInstagram(personal) err = %v, want account_ineligible", err)
	}
	if !strings.Contains(e.Hint, "convert the account to a professional account") {
		t.Errorf("Hint = %q, want professional-account hint", e.Hint)
	}

	var acctCount, tokCount, auditCount int
	_ = db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts`).Scan(&acctCount)
	_ = db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM tokens`).Scan(&tokCount)
	_ = db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_log WHERE action = ?`, audit.ActAccountConnectRejected).Scan(&auditCount)
	if acctCount != 0 {
		t.Errorf("accounts row count = %d, want 0", acctCount)
	}
	if tokCount != 0 {
		t.Errorf("tokens row count = %d, want 0", tokCount)
	}
	if auditCount != 1 {
		t.Errorf("audit_log account.connect_rejected count = %d, want 1", auditCount)
	}
}

// T-16-03-8
// FR-110 AC1
func TestFlow_IGClient_HostBinding(t *testing.T) {
	ctx := context.Background()
	db, reg, _, _, mf := newIGTestEnv(t)
	mf.Seed("ig-login-one")
	mf.Seed("ig-unified-one")

	if _, err := db.SQL().ExecContext(ctx, `
		INSERT INTO meta_apps (id, platform, client_id, client_secret_ct, redirect_uri)
		VALUES ('ig_app_1', 'instagram', 'ig_client_1', X'736563726574', 'http://127.0.0.1:8787/oauth/meta/callback')
	`); err != nil {
		t.Fatalf("insert meta_apps: %v", err)
	}

	igLoginRefs, err := reg.ConnectInstagram(ctx, domain.AuthIGLogin, accounts.Credential{
		PrincipalID: "local",
		AccessToken: metafake.IGLoginToken,
	})
	if err != nil {
		t.Fatalf("ConnectInstagram(ig_login): %v", err)
	}
	unifiedRefs, err := reg.ConnectInstagram(ctx, domain.AuthUnified, accounts.Credential{
		PrincipalID: "local",
		AccessToken: metafake.IGUnifiedToken,
	})
	if err != nil {
		t.Fatalf("ConnectInstagram(unified): %v", err)
	}

	// Clear connect calls and verify IGClient host + /v22.0 prefix for each profile.
	cLogin, profLogin, err := reg.IGClient(ctx, domain.AccountID(igLoginRefs[0].ID))
	if err != nil {
		t.Fatalf("IGClient(ig_login): %v", err)
	}
	if profLogin.Host != "graph.instagram.com" {
		t.Errorf("profLogin.Host = %q, want graph.instagram.com", profLogin.Host)
	}
	beforeLogin := len(mf.Inspect().Calls())
	if _, err := cLogin.Me(ctx); err != nil {
		t.Fatalf("ig_login Me: %v", err)
	}
	loginCall := mf.Inspect().Calls()[beforeLogin]
	if loginCall.Host != "graph.instagram.com" || !strings.HasPrefix(loginCall.Path, "/v22.0/") {
		t.Errorf("ig_login call = (%s, %s), want (graph.instagram.com, /v22.0/...)", loginCall.Host, loginCall.Path)
	}

	cUnified, profUnified, err := reg.IGClient(ctx, domain.AccountID(unifiedRefs[0].ID))
	if err != nil {
		t.Fatalf("IGClient(unified): %v", err)
	}
	if profUnified.Host != "graph.facebook.com" {
		t.Errorf("profUnified.Host = %q, want graph.facebook.com", profUnified.Host)
	}
	beforeUnified := len(mf.Inspect().Calls())
	if _, err := cUnified.Me(ctx); err != nil {
		t.Fatalf("unified Me: %v", err)
	}
	unifiedCall := mf.Inspect().Calls()[beforeUnified]
	if unifiedCall.Host != "graph.facebook.com" || !strings.HasPrefix(unifiedCall.Path, "/v22.0/") {
		t.Errorf("unified call = (%s, %s), want (graph.facebook.com, /v22.0/...)", unifiedCall.Host, unifiedCall.Path)
	}
}

type igRoundTripFunc func(*http.Request) (*http.Response, error)

func (f igRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func igJSONResp(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

// T-24-05-3
// FR-220 AC2
func TestFlow_IGConnectFBLoginPage_BusinessManagerDiscoveryAndWarning(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t)
	idg := testkit.SeqIDGen()
	secReg := obs.NewSecretRegistry()
	env := secrets.NewEnvelope(secrets.StaticKEK("kek_test", bytes.Repeat([]byte{0x44}, secrets.KEKSize)))
	toks := accounts.NewTokenStore(db.DB, env, clk, secReg)
	al := audit.NewLog(db.DB, audit.WithClock(clk), audit.WithRegistry(secReg))

	fixBytes, err := os.ReadFile(filepath.Join("..", "..", "testdata", "fixtures", "instagram", "businesses_pages.json"))
	if err != nil {
		t.Fatalf("read businesses_pages.json: %v", err)
	}
	var fix struct {
		Body struct {
			Businesses  json.RawMessage `json:"businesses"`
			OwnedPages  json.RawMessage `json:"owned_pages"`
			ClientPages json.RawMessage `json:"client_pages"`
		} `json:"body"`
	}
	if err := json.Unmarshal(fixBytes, &fix); err != nil {
		t.Fatalf("unmarshal businesses_pages.json: %v", err)
	}

	reg := accounts.NewRegistry(
		db.DB,
		toks,
		clk,
		idg,
		accounts.WithIGDoer(&http.Client{Transport: igRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			p := strings.TrimPrefix(r.URL.Path, "/v22.0/")
			switch p {
			case "debug_token":
				return igJSONResp(http.StatusOK, `{
					"data": {
						"is_valid": true,
						"user_id": "fb_user_1",
						"expires_at": 1800000000,
						"scopes": ["instagram_basic", "pages_show_list", "business_management"]
					}
				}`), nil
			case "me/accounts":
				return igJSONResp(http.StatusOK, `{
					"data": [
						{"id": "109876543210101", "name": "BM Owned Page 1", "access_token": "FAKE_PAGE_TOK_BM_0101", "instagram_business_account": {"id": "17841400000020001"}}
					]
				}`), nil
			case "me/businesses":
				return igJSONResp(http.StatusOK, string(fix.Body.Businesses)), nil
			case "biz_100001/owned_pages":
				return igJSONResp(http.StatusOK, string(fix.Body.OwnedPages)), nil
			case "biz_100001/client_pages":
				return igJSONResp(http.StatusOK, string(fix.Body.ClientPages)), nil
			case "17841400000020001":
				return igJSONResp(http.StatusOK, `{"id":"17841400000020001","username":"bm_owned_ig","account_type":"BUSINESS"}`), nil
			case "17841400000020002":
				return igJSONResp(http.StatusOK, `{"id":"17841400000020002","username":"bm_client_ig","account_type":"MEDIA_CREATOR"}`), nil
			default:
				return igJSONResp(http.StatusNotFound, `{"error":{"message":"unexpected","code":100}}`), nil
			}
		})}),
		accounts.WithAuditLog(al),
	)

	refs, err := reg.ConnectInstagram(ctx, domain.AuthFBLoginPage, accounts.Credential{
		PrincipalID: "local",
		AccessToken: "FAKE_FB_BM_USER_TOK",
	})
	if err != nil {
		t.Fatalf("ConnectInstagram(fb_login_page with BM): %v", err)
	}
	if len(refs) != 2 {
		t.Fatalf("len(refs) = %d, want 2 (deduped across /me/accounts + owned_pages + client_pages)", len(refs))
	}
	if refs[0].MetaUserID != "17841400000020001" || refs[1].MetaUserID != "17841400000020002" {
		t.Errorf("refs MetaUserIDs = (%s, %s)", refs[0].MetaUserID, refs[1].MetaUserID)
	}

	// Verify structured warning was recorded in audit_log for client_pages missing page access_token.
	var warnCount int
	var warnDetail string
	if err := db.SQL().QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(MAX(detail_json), '') FROM audit_log WHERE action = 'account.page_discovery_warning'`,
	).Scan(&warnCount, &warnDetail); err != nil {
		t.Fatalf("query audit_log: %v", err)
	}
	if warnCount != 1 {
		t.Fatalf("page discovery warning audit count = %d, want 1", warnCount)
	}
	if !strings.Contains(warnDetail, "missing_page_access_token") || !strings.Contains(warnDetail, "109876543210102") {
		t.Errorf("unexpected warning detail_json: %s", warnDetail)
	}
}

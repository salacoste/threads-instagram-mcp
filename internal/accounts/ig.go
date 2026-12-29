package accounts

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
)

const (
	hintIGLoginDeprecated  = "Instagram Login works only for apps created before November 2026; use fb_login_page or unified"
	hintIGConvertPro       = "convert the account to a professional account"
	hintNotInstagramAcct   = "account is not an Instagram account"
	defaultLocalPrincipal  = "local"
)

// Credential carries authentication material for Registry.ConnectInstagram.
type Credential struct {
	PrincipalID  string
	AccessToken  string // SUAT for unified, or pre-exchanged OAuth token
	Code         string // OAuth authorization code for ig_login / fb_login_page
	RedirectURI  string // OAuth redirect URI used during authorization
	ClientID     string // optional override; looked up from meta_apps when empty
	ClientSecret string // optional override; looked up from meta_apps when empty
}

// ConnectInstagram validates credentials for the given Instagram auth profile,
// discovers all linked IG professional accounts, verifies eligibility (rejecting
// personal accounts with account_ineligible and an audit event), persists the
// account rows and encrypted tokens, and sets the first account as IG default
// only if no IG default already exists (STORY-16-03 AC1..4).
func (r *Registry) ConnectInstagram(ctx context.Context, p domain.AuthProfile, cred Credential) ([]domain.AccountRef, error) {
	if r == nil || r.db == nil || r.tokens == nil {
		return nil, errs.New(errs.CodeInternal, "registry not initialized")
	}
	prof, ok := instagram.ProfileFor(p)
	if !ok {
		return nil, errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("unsupported Instagram auth profile %q", p),
			errs.WithDetails{"field": "profile"},
			errs.WithHint("use one of: unified, fb_login_page, ig_login"),
		)
	}

	principalID := strings.TrimSpace(cred.PrincipalID)
	if principalID == "" {
		principalID = defaultLocalPrincipal
	}

	// Register any provided secret material immediately so it can never leak.
	if tok := strings.TrimSpace(cred.AccessToken); tok != "" {
		r.tokens.RegisterSecret(tok)
	}
	if code := strings.TrimSpace(cred.Code); code != "" {
		r.tokens.RegisterSecret(code)
	}
	if secret := strings.TrimSpace(cred.ClientSecret); secret != "" {
		r.tokens.RegisterSecret(secret)
	}

	now := r.clk.Now().UTC()
	var (
		tokVal         string
		tokenExpiresAt time.Time
		grantExpiresAt time.Time
		grantedScopes  []string
		tokenSource    string
		discovered     []instagram.AccountRef
	)

	switch p {
	case domain.AuthUnified:
		tokVal = strings.TrimSpace(cred.AccessToken)
		if tokVal == "" {
			return nil, errs.InvalidArgument("token", "SUAT access token is required for unified profile")
		}
		tokenSource = TokenSourceImported
		client := r.newIGClient(prof, tokVal, "")
		dbg, err := client.DebugToken(ctx, tokVal)
		if err != nil {
			return nil, err
		}
		if !dbg.IsValid {
			return nil, errs.InvalidArgument("token", "token is not valid")
		}
		grantedScopes = normalizeScopes(dbg.Scopes)
		if dbg.ExpiresAt > 0 {
			tokenExpiresAt = time.Unix(dbg.ExpiresAt, 0).UTC()
		}
		if dbg.DataAccessExpiresAt > 0 {
			grantExpiresAt = time.Unix(dbg.DataAccessExpiresAt, 0).UTC()
		}
		assigned, err := client.AssignedAccounts(ctx)
		if err != nil {
			return nil, err
		}
		discovered = assigned

	case domain.AuthFBLoginPage:
		tokenSource = TokenSourceOAuth
		tokVal = strings.TrimSpace(cred.AccessToken)
		if tokVal == "" {
			code := strings.TrimSpace(cred.Code)
			if code == "" {
				return nil, errs.InvalidArgument("code", "OAuth code or access token is required for fb_login_page profile")
			}
			exClient := r.newIGClient(prof, "", "")
			exTok, err := exClient.ExchangeCode(ctx, instagram.ExchangeCodeRequest{
				ClientID:     cred.ClientID,
				ClientSecret: cred.ClientSecret,
				RedirectURI:  cred.RedirectURI,
				Code:         code,
			})
			if err != nil {
				return nil, err
			}
			tokVal = strings.TrimSpace(exTok.AccessToken)
			r.tokens.RegisterSecret(tokVal)
			if exTok.ExpiresIn > 0 {
				tokenExpiresAt = now.Add(time.Duration(exTok.ExpiresIn) * time.Second)
			}
		}
		client := r.newIGClient(prof, tokVal, "")
		dbg, err := client.DebugToken(ctx, tokVal)
		if err != nil {
			return nil, err
		}
		if !dbg.IsValid {
			return nil, errs.InvalidArgument("token", "token is not valid")
		}
		grantedScopes = normalizeScopes(dbg.Scopes)
		if tokenExpiresAt.IsZero() && dbg.ExpiresAt > 0 {
			tokenExpiresAt = time.Unix(dbg.ExpiresAt, 0).UTC()
		}
		if dbg.DataAccessExpiresAt > 0 {
			grantExpiresAt = time.Unix(dbg.DataAccessExpiresAt, 0).UTC()
		}
		if discoverer, ok := client.(instagram.BusinessPageDiscoverer); ok {
			res, err := discoverer.DiscoverPageAccounts(ctx, grantedScopes)
			if err != nil {
				return nil, err
			}
			for _, w := range res.Warnings {
				r.recordIGPageDiscoveryWarning(ctx, principalID, p, w)
			}
			discovered = res.Accounts
		} else {
			pages, err := client.PageAccounts(ctx)
			if err != nil {
				return nil, err
			}
			discovered = pages
		}

	case domain.AuthIGLogin:
		tokenSource = TokenSourceOAuth
		appClientID, appClientSecret, appRedirectURI, err := r.lookupIGLoginApp(ctx)
		if err != nil {
			return nil, err
		}
		if appClientID == "" {
			return nil, errs.New(
				errs.CodeInvalidArgument,
				"no ig_login-capable Instagram meta_app configured",
				errs.WithDetails{"field": "profile"},
				errs.WithHint(hintIGLoginDeprecated),
			)
		}
		clientID := strings.TrimSpace(cred.ClientID)
		if clientID == "" {
			clientID = appClientID
		}
		clientSecret := strings.TrimSpace(cred.ClientSecret)
		if clientSecret == "" {
			clientSecret = appClientSecret
		}
		redirectURI := strings.TrimSpace(cred.RedirectURI)
		if redirectURI == "" {
			redirectURI = appRedirectURI
		}

		tokVal = strings.TrimSpace(cred.AccessToken)
		if tokVal == "" {
			code := strings.TrimSpace(cred.Code)
			if code == "" {
				return nil, errs.InvalidArgument("code", "OAuth code is required for ig_login profile")
			}
			exClient := r.newIGClient(prof, "", "")
			shortTok, err := exClient.ExchangeCode(ctx, instagram.ExchangeCodeRequest{
				ClientID:     clientID,
				ClientSecret: clientSecret,
				RedirectURI:  redirectURI,
				Code:         code,
			})
			if err != nil {
				return nil, err
			}
			r.tokens.RegisterSecret(shortTok.AccessToken)
			longTok, err := exClient.ExchangeLongLived(ctx, shortTok.AccessToken, clientSecret)
			if err != nil {
				return nil, err
			}
			tokVal = strings.TrimSpace(longTok.AccessToken)
			r.tokens.RegisterSecret(tokVal)
			if longTok.ExpiresIn > 0 {
				tokenExpiresAt = now.Add(time.Duration(longTok.ExpiresIn) * time.Second)
			}
		}
		client := r.newIGClient(prof, tokVal, "")
		dbg, err := client.DebugToken(ctx, tokVal)
		if err != nil {
			return nil, err
		}
		if !dbg.IsValid {
			return nil, errs.InvalidArgument("token", "token is not valid")
		}
		grantedScopes = normalizeScopes(dbg.Scopes)
		if tokenExpiresAt.IsZero() && dbg.ExpiresAt > 0 {
			tokenExpiresAt = time.Unix(dbg.ExpiresAt, 0).UTC()
		}
		if dbg.DataAccessExpiresAt > 0 {
			grantExpiresAt = time.Unix(dbg.DataAccessExpiresAt, 0).UTC()
		}
		discovered = []instagram.AccountRef{{ID: strings.TrimSpace(dbg.UserID)}}

	case domain.AuthThreads:
		return nil, errs.InvalidArgument("profile", "threads is not an Instagram auth profile")
	}

	if len(discovered) == 0 {
		return nil, errs.New(
			errs.CodeAccountIneligible,
			"no eligible Instagram professional account found",
			errs.WithHint(hintIGConvertPro),
		)
	}

	// Verify eligibility for every discovered account BEFORE persisting anything.
	eligible := make([]instagram.Me, 0, len(discovered))
	checkClient := r.newIGClient(prof, tokVal, "")
	for _, d := range discovered {
		me, err := checkClient.MeByID(ctx, d.ID)
		if err != nil {
			if e, ok := errs.As(err); ok && e.Code == errs.CodeAccountIneligible {
				r.recordIGConnectRejected(ctx, principalID, p, d.ID, "meta_error_10")
				return nil, errs.New(
					errs.CodeAccountIneligible,
					"Instagram personal accounts are not supported",
					errs.WithHint(hintIGConvertPro),
				)
			}
			return nil, err
		}
		acctType := strings.ToUpper(strings.TrimSpace(me.AccountType))
		if acctType != "BUSINESS" && acctType != "MEDIA_CREATOR" {
			r.recordIGConnectRejected(ctx, principalID, p, me.ID, "account_type:"+acctType)
			return nil, errs.New(
				errs.CodeAccountIneligible,
				fmt.Sprintf("Instagram account @%s has unsupported account_type %q", me.Username, me.AccountType),
				errs.WithHint(hintIGConvertPro),
			)
		}
		eligible = append(eligible, me)
	}

	// Check whether an IG default account already exists for this principal.
	hasIGDefault, err := r.hasDefaultForPlatform(ctx, principalID, PlatformInstagram)
	if err != nil {
		return nil, err
	}

	refs := make([]domain.AccountRef, 0, len(eligible))
	for i, me := range eligible {
		acct, err := r.UpsertAccount(ctx, UpsertAccountParams{
			PrincipalID:    principalID,
			Platform:       PlatformInstagram,
			MetaUserID:     me.ID,
			Handle:         me.Username,
			AuthProfile:    string(p),
			Status:         StatusActive,
			GrantExpiresAt: grantExpiresAt,
		})
		if err != nil {
			return nil, err
		}
		if err := r.tokens.Put(ctx, Token{
			AccountID:   acct.ID,
			Kind:        TokenKindLongLived,
			Value:       tokVal,
			ExpiresAt:   tokenExpiresAt,
			RefreshedAt: now,
			Scopes:      grantedScopes,
			Source:      tokenSource,
		}); err != nil {
			return nil, err
		}
		if !hasIGDefault && i == 0 {
			if _, err := r.SetDefault(ctx, principalID, acct.ID); err != nil {
				return nil, err
			}
			hasIGDefault = true
		}
		refs = append(refs, acct.Ref())
	}

	return refs, nil
}

// IGClient returns an instagram.Client bound to the account's auth profile host
// and decrypted vault token (STORY-16-03 AC7, STORY-16-04).
func (r *Registry) IGClient(ctx context.Context, id domain.AccountID) (instagram.Client, instagram.Profile, error) {
	if r == nil || r.db == nil || r.tokens == nil {
		return nil, instagram.Profile{}, errs.New(errs.CodeInternal, "registry not initialized")
	}
	acctID := strings.TrimSpace(string(id))
	if acctID == "" {
		return nil, instagram.Profile{}, errs.New(errs.CodeNotFound, "account not found")
	}

	var (
		principalID string
		platform    string
		metaUserID  string
		handle      string
		authProfile string
		status      string
	)
	err := r.db.SQL().QueryRowContext(ctx, `
		SELECT principal_id, platform, meta_user_id, handle, auth_profile, status
		FROM accounts
		WHERE id = ?
	`, acctID).Scan(&principalID, &platform, &metaUserID, &handle, &authProfile, &status)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, instagram.Profile{}, errs.New(errs.CodeNotFound, "account not found")
		}
		return nil, instagram.Profile{}, fmt.Errorf("accounts: ig_client lookup %q: %w", acctID, err)
	}

	if platform != PlatformInstagram {
		return nil, instagram.Profile{}, errs.New(
			errs.CodeInvalidArgument,
			hintNotInstagramAcct,
			errs.WithDetails{"field": "account"},
			errs.WithHint(hintNotInstagramAcct),
		)
	}
	switch status {
	case StatusDisconnected:
		return nil, instagram.Profile{}, errs.New(errs.CodeNotFound, "account is disconnected")
	case StatusReauthRequired:
		return nil, instagram.Profile{}, reauthRequiredError(handle, nil)
	case StatusIneligible:
		return nil, instagram.Profile{}, errs.New(errs.CodeAccountIneligible, fmt.Sprintf("account @%s is ineligible", handle), errs.WithHint(hintIGConvertPro))
	}

	prof, ok := instagram.ProfileFor(domain.AuthProfile(authProfile))
	if !ok {
		return nil, instagram.Profile{}, errs.InvalidArgument("auth_profile", fmt.Sprintf("unknown Instagram auth profile %q", authProfile))
	}

	tok, err := r.tokens.Get(ctx, principalID, acctID, TokenKindLongLived)
	if err != nil {
		return nil, instagram.Profile{}, err
	}

	return r.newIGClient(prof, tok.Value, metaUserID), prof, nil
}

// ResolveInstagram selects one non-disconnected Instagram account owned by principalID.
// Passing a Threads account ID returns invalid_argument with hint "account is not an Instagram account".
func (r *Registry) ResolveInstagram(ctx context.Context, principalID, arg string) (domain.AccountRef, error) {
	return r.ResolvePlatform(ctx, principalID, PlatformInstagram, arg)
}

// ResolvePlatform selects one non-disconnected account of the given platform owned by principalID.
func (r *Registry) ResolvePlatform(ctx context.Context, principalID, platform, arg string) (domain.AccountRef, error) {
	accts, err := r.List(ctx, principalID)
	if err != nil {
		return domain.AccountRef{}, err
	}

	trimmed := strings.TrimSpace(arg)
	if trimmed != "" {
		handleQuery := strings.TrimPrefix(trimmed, "@")
		for _, a := range accts {
			if a.ID == trimmed || strings.EqualFold(a.Handle, handleQuery) {
				if a.Platform != platform {
					hint := fmt.Sprintf("account is not a %s account", platform)
					if platform == PlatformInstagram {
						hint = hintNotInstagramAcct
					}
					return domain.AccountRef{}, errs.New(
						errs.CodeInvalidArgument,
						hint,
						errs.WithDetails{"field": "account"},
						errs.WithHint(hint),
					)
				}
				return a.Ref(), nil
			}
		}
		return domain.AccountRef{}, errs.New(errs.CodeNotFound, "account not found")
	}

	filtered := make([]Account, 0, len(accts))
	for _, a := range accts {
		if a.Platform == platform {
			filtered = append(filtered, a)
		}
	}

	switch len(filtered) {
	case 0:
		return domain.AccountRef{}, errs.New(
			errs.CodeAccountRequired,
			fmt.Sprintf("no connected %s account", platform),
			errs.WithDetails{"handles": []string{}},
			errs.WithHint("No connected account found; connect an account first."),
		)
	case 1:
		return filtered[0].Ref(), nil
	default:
		for _, a := range filtered {
			if a.IsDefault {
				return a.Ref(), nil
			}
		}
		handles := make([]string, 0, len(filtered))
		for _, a := range filtered {
			handles = append(handles, a.Handle)
		}
		sort.Strings(handles)
		return domain.AccountRef{}, errs.New(
			errs.CodeAccountRequired,
			fmt.Sprintf("multiple %s accounts connected and no default is set", platform),
			errs.WithDetails{"handles": handles},
			errs.WithHint("pass `account`, or call accounts_set_default"),
		)
	}
}

func (r *Registry) newIGClient(prof instagram.Profile, token, igUserID string) instagram.Client {
	if r.igClientFactory != nil {
		return r.igClientFactory(prof, token, igUserID)
	}
	doer := r.igDoer
	if doer == nil {
		doer = &http.Client{Timeout: 30 * time.Second}
	}
	return instagram.NewClient(instagram.ClientConfig{
		Doer:          doer,
		Profile:       prof,
		Token:         token,
		IGUserID:      igUserID,
		APIVersion:    r.igAPIVersion,
		BaseURL:       r.igBaseURL,
		Clock:         r.clk,
		DMRateLimiter: r.igDMLimiter,
	})
}

func (r *Registry) hasDefaultForPlatform(ctx context.Context, principalID, platform string) (bool, error) {
	var count int
	err := r.db.SQL().QueryRowContext(ctx, `
		SELECT COUNT(1)
		FROM accounts
		WHERE principal_id = ? AND platform = ? AND is_default = 1 AND status != ?
	`, principalID, platform, StatusDisconnected).Scan(&count)
	if err != nil {
		return false, fmt.Errorf("accounts: check default for %s: %w", platform, err)
	}
	return count > 0, nil
}

func (r *Registry) lookupIGLoginApp(ctx context.Context) (clientID, clientSecret, redirectURI string, err error) {
	var secretCT []byte
	err = r.db.SQL().QueryRowContext(ctx, `
		SELECT client_id, client_secret_ct, redirect_uri
		FROM meta_apps
		WHERE platform = ?
		ORDER BY id ASC
		LIMIT 1
	`, PlatformInstagram).Scan(&clientID, &secretCT, &redirectURI)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", "", "", nil
		}
		return "", "", "", fmt.Errorf("accounts: lookup ig_login meta_app: %w", err)
	}
	if len(secretCT) > 0 {
		clientSecret = string(secretCT)
	}
	return clientID, clientSecret, redirectURI, nil
}

// HasIGLoginApp reports whether an ig_login-capable Instagram meta_app is configured in DB.
func (r *Registry) HasIGLoginApp(ctx context.Context) (bool, error) {
	if r == nil || r.db == nil {
		return false, errs.New(errs.CodeInternal, "registry not initialized")
	}
	cid, _, _, err := r.lookupIGLoginApp(ctx)
	if err != nil {
		return false, err
	}
	return cid != "", nil
}

func (r *Registry) recordIGPageDiscoveryWarning(ctx context.Context, principalID string, p domain.AuthProfile, w instagram.PageDiscoveryWarning) {
	slog.WarnContext(ctx, "instagram_page_discovery_warning",
		"code", w.Code,
		"page_id", w.PageID,
		"source", w.Source,
	)
	al := r.auditLog
	if al == nil && r.db != nil {
		al = audit.NewLog(r.db, audit.WithClock(r.clk))
	}
	if al == nil {
		return
	}
	target := w.PageID
	if target == "" {
		target = string(p)
	}
	_, _ = al.Append(ctx, audit.Entry{
		At:          r.clk.Now().UTC(),
		PrincipalID: principalID,
		Actor:       "accounts",
		Action:      "account.page_discovery_warning",
		Target:      target,
		Detail: map[string]any{
			"platform":     PlatformInstagram,
			"auth_profile": string(p),
			"warning_code": w.Code,
			"page_id":      w.PageID,
			"page_name":    w.PageName,
			"source":       w.Source,
			"message":      w.Message,
		},
	})
}

func (r *Registry) recordIGConnectRejected(ctx context.Context, principalID string, p domain.AuthProfile, target, reason string) {
	al := r.auditLog
	if al == nil && r.db != nil {
		al = audit.NewLog(r.db, audit.WithClock(r.clk))
	}
	if al == nil {
		return
	}
	_, _ = al.Append(ctx, audit.Entry{
		At:          r.clk.Now().UTC(),
		PrincipalID: principalID,
		Actor:       "accounts",
		Action:      audit.ActAccountConnectRejected,
		Target:      target,
		Detail: map[string]any{
			"platform":     PlatformInstagram,
			"auth_profile": string(p),
			"reason":       reason,
		},
	})
}

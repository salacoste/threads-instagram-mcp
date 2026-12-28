package accounts

import (
	"context"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
)

// ImportConfig configures Importer validation rules.
type ImportConfig struct {
	ExpectedAppID    string        // optional; if non-empty, debug_token.app_id must match
	RequiredToolsets []string      // optional; used to compute missing_scopes
	MinValidity      time.Duration // optional; defaults to DefaultMinImportValidity (24h)
}

// Importer validates and stores manually imported long-lived Meta tokens (STORY-03-05).
type Importer struct {
	registry *Registry
	tokens   *TokenStore
	api      threads.ThreadsAPI
	clk      clock.Clock
	cfg      ImportConfig
}

// NewImporter constructs an Importer.
func NewImporter(registry *Registry, tokens *TokenStore, api threads.ThreadsAPI, clk clock.Clock, cfg ImportConfig) *Importer {
	if clk == nil {
		clk = clock.Real{}
	}
	if cfg.MinValidity <= 0 {
		cfg.MinValidity = DefaultMinImportValidity
	}
	return &Importer{
		registry: registry,
		tokens:   tokens,
		api:      api,
		clk:      clk,
		cfg:      cfg,
	}
}

// ImportToken validates rawToken via debug_token and /me, upserts the account,
// and stores the token with source='imported' (STORY-03-05 AC1..3).
// It never echoes rawToken in any error or return value.
func (imp *Importer) ImportToken(ctx context.Context, principalID, platform, rawToken, label string) (ConnectResult, error) {
	if imp == nil || imp.registry == nil || imp.tokens == nil || imp.api == nil {
		return ConnectResult{}, errs.New(errs.CodeInternal, "importer not initialized")
	}
	if strings.TrimSpace(principalID) == "" {
		return ConnectResult{}, errs.InvalidArgument("principal_id", "principal_id is required")
	}
	if strings.TrimSpace(platform) == "" {
		platform = PlatformThreads
	}
	if platform != PlatformThreads {
		return ConnectResult{}, errs.InvalidArgument("platform", "unsupported platform; expected 'threads'")
	}

	tokVal := strings.TrimSpace(rawToken)
	if tokVal == "" {
		return ConnectResult{}, errs.InvalidArgument("token", "token is required")
	}

	// Register immediately so rawToken is always scrubbed even on error paths.
	imp.tokens.RegisterSecret(tokVal)

	// 1. Validate via debug_token.
	dbg, err := imp.api.DebugToken(ctx, tokVal, tokVal)
	if err != nil {
		if e, ok := errs.As(err); ok && (e.Code == errs.CodeReauthRequired || e.Code == errs.CodeInvalidArgument) {
			return ConnectResult{}, errs.New(
				errs.CodeInvalidArgument,
				"token rejected by Meta debug_token",
				errs.WithDetails{"field": "token"},
				errs.WithHint("token rejected by Meta debug_token"),
			)
		}
		return ConnectResult{}, err
	}
	if !dbg.IsValid {
		return ConnectResult{}, errs.New(
			errs.CodeInvalidArgument,
			"token is not valid",
			errs.WithDetails{"field": "token"},
			errs.WithHint("token rejected by Meta debug_token"),
		)
	}
	if imp.cfg.ExpectedAppID != "" && dbg.AppID != "" && dbg.AppID != imp.cfg.ExpectedAppID {
		return ConnectResult{}, errs.New(
			errs.CodeInvalidArgument,
			"token belongs to a different Meta app",
			errs.WithDetails{"field": "token"},
			errs.WithHint("token rejected by Meta debug_token"),
		)
	}

	now := imp.clk.Now().UTC()
	if dbg.ExpiresAt <= 0 {
		return ConnectResult{}, errs.New(
			errs.CodeInvalidArgument,
			"token expiry missing",
			errs.WithDetails{"field": "token"},
			errs.WithHint("long-lived token required"),
		)
	}
	expiresAt := time.Unix(dbg.ExpiresAt, 0).UTC()
	if expiresAt.Sub(now) < imp.cfg.MinValidity {
		return ConnectResult{}, errs.New(
			errs.CodeInvalidArgument,
			"short-lived token cannot be imported",
			errs.WithDetails{"field": "token"},
			errs.WithHint("long-lived token required"),
		)
	}

	// 2. Fetch /me for Meta user ID and handle.
	profile, err := imp.api.Me(ctx, tokVal)
	if err != nil {
		return ConnectResult{}, err
	}

	metaUserID := strings.TrimSpace(profile.ID)
	if metaUserID == "" {
		metaUserID = strings.TrimSpace(dbg.UserID)
	}
	handle := strings.TrimSpace(profile.Username)
	if handle == "" {
		handle = strings.TrimSpace(label)
	}

	var grantExpiresAt time.Time
	if dbg.DataAccessExpiresAt > 0 {
		grantExpiresAt = time.Unix(dbg.DataAccessExpiresAt, 0).UTC()
	} else {
		grantExpiresAt = now.Add(DefaultGrantDuration)
	}

	// 3. Upsert account (same UNIQUE(principal_id, platform, meta_user_id) rule).
	acct, err := imp.registry.UpsertAccount(ctx, UpsertAccountParams{
		PrincipalID:    principalID,
		Platform:       platform,
		MetaUserID:     metaUserID,
		Handle:         handle,
		AuthProfile:    AuthProfileThreadsOAuth,
		Status:         StatusActive,
		GrantExpiresAt: grantExpiresAt,
	})
	if err != nil {
		return ConnectResult{}, err
	}

	// 4. Store token with source='imported'.
	grantedScopes := normalizeScopes(dbg.Scopes)
	if err := imp.tokens.Put(ctx, Token{
		AccountID:   acct.ID,
		Kind:        TokenKindLongLived,
		Value:       tokVal,
		ExpiresAt:   expiresAt,
		RefreshedAt: now,
		Scopes:      grantedScopes,
		Source:      TokenSourceImported,
	}); err != nil {
		return ConnectResult{}, err
	}

	var missing []string
	if len(imp.cfg.RequiredToolsets) > 0 {
		missing = MissingScopes(grantedScopes, RequiredScopes(imp.cfg.RequiredToolsets))
	} else {
		missing = []string{}
	}
	hint := missingScopesHint(missing)

	acct.TokenExpiresAt = expiresAt
	acct.TokenSource = TokenSourceImported
	acct.Scopes = grantedScopes
	acct.MissingScopes = missing
	acct.Warnings = AccountWarnings(acct, now)

	return ConnectResult{
		Account:       acct,
		MissingScopes: missing,
		Hint:          hint,
	}, nil
}

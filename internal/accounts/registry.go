package accounts

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/idgen"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/graph"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

// IGClientFactory constructs an instagram.Client bound to a profile, token, and IG user ID.
type IGClientFactory func(profile instagram.Profile, token, igUserID string) instagram.Client

// RegistryOption configures a Registry.
type RegistryOption func(*Registry)

// WithNotifier configures the domain.Notifier called after SetDefault or Disconnect commits.
func WithNotifier(n domain.Notifier) RegistryOption {
	return func(r *Registry) { r.notifier = n }
}

// WithRequiredToolsets configures the enabled toolsets used to compute MissingScopes on List/Get.
func WithRequiredToolsets(toolsets []string) RegistryOption {
	return func(r *Registry) {
		r.requiredToolsets = append([]string(nil), toolsets...)
	}
}

// WithIGClientFactory overrides the factory used to create Instagram Graph API clients.
func WithIGClientFactory(fn IGClientFactory) RegistryOption {
	return func(r *Registry) { r.igClientFactory = fn }
}

// WithIGDoer configures the HTTP Doer used by the default Instagram client factory.
func WithIGDoer(d graph.Doer) RegistryOption {
	return func(r *Registry) { r.igDoer = d }
}

// WithIGBaseURL overrides the Instagram Graph API base URL (used for local fake servers).
func WithIGBaseURL(baseURL string) RegistryOption {
	return func(r *Registry) { r.igBaseURL = strings.TrimSpace(baseURL) }
}

// WithIGAPIVersion overrides the Instagram Graph API version (defaults to instagram.DefaultAPIVersion).
func WithIGAPIVersion(ver string) RegistryOption {
	return func(r *Registry) { r.igAPIVersion = strings.TrimSpace(ver) }
}

// WithAuditLog configures the audit log used for account connection rejection events.
func WithAuditLog(a *audit.Log) RegistryOption {
	return func(r *Registry) { r.auditLog = a }
}

// WithOnDisconnect registers an optional callback invoked after Disconnect commits.
func WithOnDisconnect(fn func(ctx context.Context, accountID string)) RegistryOption {
	return func(r *Registry) { r.onDisconnect = fn }
}

// UpsertAccountParams supplies fields to create or update an account row.
type UpsertAccountParams struct {
	PrincipalID    string
	Platform       string
	MetaUserID     string
	Handle         string
	AuthProfile    string
	Status         string
	GrantExpiresAt time.Time
}

// Registry manages principal-scoped accounts, default selection, disconnect,
// account resolution, and Use() sticky-status enforcement (STORY-03-06..09).
type Registry struct {
	db               *store.DB
	tokens           *TokenStore
	clk              clock.Clock
	idg              idgen.IDGen
	notifier         domain.Notifier
	requiredToolsets []string
	igClientFactory  IGClientFactory
	igDoer           graph.Doer
	igBaseURL        string
	igAPIVersion     string
	igDMLimiter      *instagram.DMRateLimiter
	auditLog         *audit.Log
	onDisconnect     func(ctx context.Context, accountID string)
}

// NewRegistry returns a Registry backed by db and tokens.
func NewRegistry(db *store.DB, tokens *TokenStore, clk clock.Clock, idg idgen.IDGen, opts ...RegistryOption) *Registry {
	if clk == nil {
		clk = clock.Real{}
	}
	if idg == nil {
		idg = idgen.NewULID(clk, nil)
	}
	r := &Registry{
		db:          db,
		tokens:      tokens,
		clk:         clk,
		idg:         idg,
		igDMLimiter: instagram.NewDMRateLimiter(clk),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	return r
}

// UpsertAccount inserts a new account or updates the existing row matching (principal_id, platform, meta_user_id).
// On reconnect, the existing account ID and is_default flag are preserved while handle, auth_profile,
// status, and grant_expires_at are updated (STORY-03-04 AC5, STORY-03-07 AC4).
func (r *Registry) UpsertAccount(ctx context.Context, p UpsertAccountParams) (Account, error) {
	if r == nil || r.db == nil {
		return Account{}, errs.New(errs.CodeInternal, "registry not initialized")
	}
	if strings.TrimSpace(p.PrincipalID) == "" {
		return Account{}, errs.InvalidArgument("principal_id", "principal_id is required")
	}
	if strings.TrimSpace(p.Platform) == "" {
		p.Platform = PlatformThreads
	}
	if strings.TrimSpace(p.MetaUserID) == "" {
		return Account{}, errs.InvalidArgument("meta_user_id", "meta_user_id is required")
	}
	if p.AuthProfile == "" {
		p.AuthProfile = AuthProfileThreadsOAuth
	}
	if p.Status == "" {
		p.Status = StatusActive
	}

	tx, err := r.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return Account{}, fmt.Errorf("accounts: upsert begin tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	var existingID string
	var isDefaultInt int
	err = tx.QueryRowContext(ctx, `
		SELECT id, is_default
		FROM accounts
		WHERE principal_id = ? AND platform = ? AND meta_user_id = ?
	`, p.PrincipalID, p.Platform, p.MetaUserID).Scan(&existingID, &isDefaultInt)

	grantStr := formatTime(p.GrantExpiresAt)
	var acctID string
	switch {
	case errors.Is(err, sql.ErrNoRows):
		acctID = r.idg.New("acc")
		isDefaultInt = 0
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO accounts (id, principal_id, platform, meta_user_id, handle, auth_profile, is_default, status, grant_expires_at)
			VALUES (?, ?, ?, ?, ?, ?, 0, ?, ?)
		`, acctID, p.PrincipalID, p.Platform, p.MetaUserID, p.Handle, p.AuthProfile, p.Status, grantStr); err != nil {
			return Account{}, fmt.Errorf("accounts: upsert insert: %w", err)
		}
	case err != nil:
		return Account{}, fmt.Errorf("accounts: upsert lookup: %w", err)
	default:
		acctID = existingID
		if _, err := tx.ExecContext(ctx, `
			UPDATE accounts
			SET handle = ?, auth_profile = ?, status = ?, grant_expires_at = ?
			WHERE principal_id = ? AND id = ?
		`, p.Handle, p.AuthProfile, p.Status, grantStr, p.PrincipalID, acctID); err != nil {
			return Account{}, fmt.Errorf("accounts: upsert update: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return Account{}, fmt.Errorf("accounts: upsert commit: %w", err)
	}
	committed = true

	acct := Account{
		ID:             acctID,
		PrincipalID:    p.PrincipalID,
		Platform:       p.Platform,
		MetaUserID:     p.MetaUserID,
		Handle:         p.Handle,
		AuthProfile:    p.AuthProfile,
		IsDefault:      isDefaultInt != 0,
		Status:         p.Status,
		GrantExpiresAt: p.GrantExpiresAt.UTC(),
		MissingScopes:  []string{},
	}
	acct.Warnings = AccountWarnings(acct, r.clk.Now())
	return acct, nil
}

// Get returns the account with id scoped to principalID.
// A missing or foreign-principal account returns errs.CodeNotFound (never permission).
func (r *Registry) Get(ctx context.Context, principalID, accountID string) (Account, error) {
	if r == nil || r.db == nil {
		return Account{}, errs.New(errs.CodeInternal, "registry not initialized")
	}
	if strings.TrimSpace(principalID) == "" || strings.TrimSpace(accountID) == "" {
		return Account{}, errs.New(errs.CodeNotFound, "account not found")
	}

	var (
		a         Account
		isDef     int
		grantStr  string
		tokExp    sql.NullString
		tokScopes sql.NullString
		tokSource sql.NullString
	)
	err := r.db.SQL().QueryRowContext(ctx, `
		SELECT a.id, a.principal_id, a.platform, a.meta_user_id, a.handle, a.auth_profile,
		       a.is_default, a.status, a.grant_expires_at,
		       t.expires_at, t.scopes, t.source
		FROM accounts a
		LEFT JOIN tokens t ON t.account_id = a.id AND t.kind = ?
		WHERE a.principal_id = ? AND a.id = ?
	`, TokenKindLongLived, principalID, accountID).Scan(
		&a.ID, &a.PrincipalID, &a.Platform, &a.MetaUserID, &a.Handle, &a.AuthProfile,
		&isDef, &a.Status, &grantStr,
		&tokExp, &tokScopes, &tokSource,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Account{}, errs.New(errs.CodeNotFound, "account not found")
		}
		return Account{}, fmt.Errorf("accounts: get %q: %w", accountID, err)
	}
	r.hydrate(&a, isDef, grantStr, tokExp, tokScopes, tokSource)
	return a, nil
}

// List returns all non-disconnected accounts owned by principalID, ordered by (handle, id).
// Token material and kek_id are never read or returned (STORY-03-08 AC1).
func (r *Registry) List(ctx context.Context, principalID string) ([]Account, error) {
	if r == nil || r.db == nil {
		return nil, errs.New(errs.CodeInternal, "registry not initialized")
	}
	if strings.TrimSpace(principalID) == "" {
		return []Account{}, nil
	}

	rows, err := r.db.SQL().QueryContext(ctx, `
		SELECT a.id, a.principal_id, a.platform, a.meta_user_id, a.handle, a.auth_profile,
		       a.is_default, a.status, a.grant_expires_at,
		       t.expires_at, t.scopes, t.source
		FROM accounts a
		LEFT JOIN tokens t ON t.account_id = a.id AND t.kind = ?
		WHERE a.principal_id = ? AND a.status != ?
		ORDER BY a.handle ASC, a.id ASC
	`, TokenKindLongLived, principalID, StatusDisconnected)
	if err != nil {
		return nil, fmt.Errorf("accounts: list: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]Account, 0)
	for rows.Next() {
		var (
			a         Account
			isDef     int
			grantStr  string
			tokExp    sql.NullString
			tokScopes sql.NullString
			tokSource sql.NullString
		)
		if err := rows.Scan(
			&a.ID, &a.PrincipalID, &a.Platform, &a.MetaUserID, &a.Handle, &a.AuthProfile,
			&isDef, &a.Status, &grantStr,
			&tokExp, &tokScopes, &tokSource,
		); err != nil {
			return nil, fmt.Errorf("accounts: list scan: %w", err)
		}
		r.hydrate(&a, isDef, grantStr, tokExp, tokScopes, tokSource)
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("accounts: list rows: %w", err)
	}
	return out, nil
}

// SetStatus updates accounts.status for (principalID, accountID).
func (r *Registry) SetStatus(ctx context.Context, principalID, accountID, status string) error {
	if r == nil || r.db == nil {
		return errs.New(errs.CodeInternal, "registry not initialized")
	}
	res, err := r.db.SQL().ExecContext(ctx, `
		UPDATE accounts SET status = ? WHERE principal_id = ? AND id = ?
	`, status, principalID, accountID)
	if err != nil {
		return fmt.Errorf("accounts: set status: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("accounts: set status rows affected: %w", err)
	}
	if n == 0 {
		return errs.New(errs.CodeNotFound, "account not found")
	}
	return nil
}

// SetDefault atomically sets one non-disconnected account of principalID as default
// and clears is_default on all other accounts of the same (principal_id, platform).
// Emits a resource-updated notification after commit if a Notifier is configured (STORY-03-08 AC2, STORY-03-09 AC6).
func (r *Registry) SetDefault(ctx context.Context, principalID, accountArg string) (Account, error) {
	if r == nil || r.db == nil {
		return Account{}, errs.New(errs.CodeInternal, "registry not initialized")
	}
	if strings.TrimSpace(accountArg) == "" {
		return Account{}, errs.InvalidArgument("account", "account is required")
	}

	ref, err := r.Resolve(ctx, principalID, accountArg)
	if err != nil {
		return Account{}, err
	}

	tx, err := r.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return Account{}, fmt.Errorf("accounts: set_default begin tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if _, err := tx.ExecContext(ctx, `
		UPDATE accounts
		SET is_default = 0
		WHERE principal_id = ? AND platform = ? AND is_default = 1
	`, principalID, ref.Platform); err != nil {
		return Account{}, fmt.Errorf("accounts: set_default clear: %w", err)
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE accounts
		SET is_default = 1
		WHERE principal_id = ? AND id = ? AND status != ?
	`, principalID, ref.ID, StatusDisconnected)
	if err != nil {
		return Account{}, fmt.Errorf("accounts: set_default set: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Account{}, fmt.Errorf("accounts: set_default rows affected: %w", err)
	}
	if n == 0 {
		return Account{}, errs.New(errs.CodeNotFound, "account not found")
	}

	if err := tx.Commit(); err != nil {
		return Account{}, fmt.Errorf("accounts: set_default commit: %w", err)
	}
	committed = true

	// Notify strictly AFTER commit (STORY-03-08).
	if r.notifier != nil {
		if err := r.notifier.Notify(ctx, domain.Notification{
			Kind:    "resources/updated",
			Message: AccountsResourceURI,
		}); err != nil {
			return Account{}, fmt.Errorf("accounts: set_default notify: %w", err)
		}
	}

	return r.Get(ctx, principalID, ref.ID)
}

// Disconnect purges the account's tokens, inbox_items, and quota_snapshots and sets
// accounts.status = 'disconnected' with is_default = 0 in one atomic transaction.
// The account row is retained for audit trail integrity (STORY-03-08 AC4, NFR-COMP-2).
func (r *Registry) Disconnect(ctx context.Context, principalID, accountArg string) (Account, error) {
	if r == nil || r.db == nil {
		return Account{}, errs.New(errs.CodeInternal, "registry not initialized")
	}
	if strings.TrimSpace(accountArg) == "" {
		return Account{}, errs.InvalidArgument("account", "account is required")
	}

	ref, err := r.Resolve(ctx, principalID, accountArg)
	if err != nil {
		return Account{}, err
	}

	tx, err := r.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return Account{}, fmt.Errorf("accounts: disconnect begin tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if _, err := tx.ExecContext(ctx, `DELETE FROM tokens WHERE account_id = ?`, ref.ID); err != nil {
		return Account{}, fmt.Errorf("accounts: disconnect purge tokens: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM inbox_items WHERE account_id = ?`, ref.ID); err != nil {
		return Account{}, fmt.Errorf("accounts: disconnect purge inbox_items: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM quota_snapshots WHERE account_id = ?`, ref.ID); err != nil {
		return Account{}, fmt.Errorf("accounts: disconnect purge quota_snapshots: %w", err)
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE accounts
		SET status = ?, is_default = 0
		WHERE principal_id = ? AND id = ? AND status != ?
	`, StatusDisconnected, principalID, ref.ID, StatusDisconnected)
	if err != nil {
		return Account{}, fmt.Errorf("accounts: disconnect update account: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Account{}, fmt.Errorf("accounts: disconnect rows affected: %w", err)
	}
	if n == 0 {
		return Account{}, errs.New(errs.CodeNotFound, "account not found")
	}

	if err := tx.Commit(); err != nil {
		return Account{}, fmt.Errorf("accounts: disconnect commit: %w", err)
	}
	committed = true

	if r.onDisconnect != nil {
		r.onDisconnect(ctx, ref.ID)
	}

	if r.notifier != nil {
		if err := r.notifier.Notify(ctx, domain.Notification{
			Kind:    "resources/updated",
			Message: AccountsResourceURI,
		}); err != nil {
			return Account{}, fmt.Errorf("accounts: disconnect notify: %w", err)
		}
	}

	return r.Get(ctx, principalID, ref.ID)
}

// Resolve selects one non-disconnected account owned by principalID (STORY-03-09).
//   - If arg is non-empty, matches exact account ID, handle, or @handle (case-insensitive).
//     Unknown, disconnected, or foreign-principal accounts return errs.CodeNotFound (never permission).
//   - If arg is empty: uses the sole account if 1 exists, or the default account if >1 exist;
//     otherwise returns errs.CodeAccountRequired with sorted details.handles and an actionable hint.
func (r *Registry) Resolve(ctx context.Context, principalID, arg string) (domain.AccountRef, error) {
	accts, err := r.List(ctx, principalID)
	if err != nil {
		return domain.AccountRef{}, err
	}

	trimmed := strings.TrimSpace(arg)
	if trimmed != "" {
		handleQuery := strings.TrimPrefix(trimmed, "@")
		for _, a := range accts {
			if a.ID == trimmed || strings.EqualFold(a.Handle, handleQuery) {
				return a.Ref(), nil
			}
		}
		return domain.AccountRef{}, errs.New(errs.CodeNotFound, "account not found")
	}

	switch len(accts) {
	case 0:
		return domain.AccountRef{}, errs.New(
			errs.CodeAccountRequired,
			"no connected account",
			errs.WithDetails{"handles": []string{}},
			errs.WithHint("No connected account found; call accounts_connect to connect an account."),
		)
	case 1:
		return accts[0].Ref(), nil
	default:
		for _, a := range accts {
			if a.IsDefault {
				return a.Ref(), nil
			}
		}
		handles := make([]string, 0, len(accts))
		for _, a := range accts {
			handles = append(handles, a.Handle)
		}
		sort.Strings(handles)
		return domain.AccountRef{}, errs.New(
			errs.CodeAccountRequired,
			"multiple accounts connected and no default is set",
			errs.WithDetails{"handles": handles},
			errs.WithHint("pass `account`, or call accounts_set_default"),
		)
	}
}

// Use is the single guarded execution path for Meta API calls (STORY-03-06 AC5, STORY-03-07 AC4..5).
//   - Short-circuits without calling fn when status is reauth_required or ineligible.
//   - Persists status=reauth_required when fn returns errs.CodeReauthRequired.
//   - From 2027-03-22T00:00:00Z UTC onward, persists status=ineligible when fn returns
//     errs.CodeAccountIneligible; before that date returns the error without changing status.
func (r *Registry) Use(ctx context.Context, principalID string, ref domain.AccountRef, fn func(ctx context.Context, tok Token) error) error {
	if r == nil || r.db == nil || r.tokens == nil {
		return errs.New(errs.CodeInternal, "registry not initialized")
	}
	if fn == nil {
		return errs.New(errs.CodeInternal, "use callback is nil")
	}

	acct, err := r.Get(ctx, principalID, ref.ID)
	if err != nil {
		return err
	}
	switch acct.Status {
	case StatusDisconnected:
		return errs.New(errs.CodeNotFound, "account is disconnected")
	case StatusReauthRequired:
		return reauthRequiredError(acct.Handle, nil)
	case StatusIneligible:
		return accountIneligibleError(acct.Handle, nil)
	case StatusActive:
		// proceed
	default:
		// proceed for any other active-like status
	}

	tok, err := r.tokens.Get(ctx, principalID, acct.ID, TokenKindLongLived)
	if err != nil {
		return err
	}

	callErr := fn(ctx, tok)
	if callErr == nil {
		return nil
	}

	e, ok := errs.As(callErr)
	if !ok {
		return callErr
	}

	if e.Code == errs.CodeReauthRequired {
		if setErr := r.SetStatus(ctx, principalID, acct.ID, StatusReauthRequired); setErr != nil {
			return fmt.Errorf("accounts: persist reauth_required: %w", setErr)
		}
		return reauthRequiredError(acct.Handle, e.Upstream)
	}
	if e.Code == errs.CodeAccountIneligible {
		if !r.clk.Now().UTC().Before(Rule2027Date) {
			if setErr := r.SetStatus(ctx, principalID, acct.ID, StatusIneligible); setErr != nil {
				return fmt.Errorf("accounts: persist ineligible: %w", setErr)
			}
		}
		return accountIneligibleError(acct.Handle, e.Upstream)
	}
	return callErr
}

func (r *Registry) listActiveForRefresh(ctx context.Context) ([]Account, error) {
	rows, err := r.db.SQL().QueryContext(ctx, `
		SELECT id, principal_id, platform, meta_user_id, handle, auth_profile, is_default, status, grant_expires_at
		FROM accounts
		WHERE status = ?
		ORDER BY principal_id ASC, id ASC
	`, StatusActive)
	if err != nil {
		return nil, fmt.Errorf("accounts: list active for refresh: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []Account
	for rows.Next() {
		var (
			a        Account
			isDef    int
			grantStr string
		)
		if err := rows.Scan(
			&a.ID, &a.PrincipalID, &a.Platform, &a.MetaUserID, &a.Handle, &a.AuthProfile,
			&isDef, &a.Status, &grantStr,
		); err != nil {
			return nil, fmt.Errorf("accounts: scan active for refresh: %w", err)
		}
		a.IsDefault = isDef != 0
		a.GrantExpiresAt = parseTime(grantStr)
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("accounts: active for refresh rows: %w", err)
	}
	return out, nil
}

func (r *Registry) hydrate(a *Account, isDef int, grantStr string, tokExp, tokScopes, tokSource sql.NullString) {
	a.IsDefault = isDef != 0
	a.GrantExpiresAt = parseTime(grantStr)
	if tokExp.Valid {
		a.TokenExpiresAt = parseTime(tokExp.String)
	}
	if tokScopes.Valid {
		a.Scopes = decodeScopes(tokScopes.String)
	}
	if tokSource.Valid {
		a.TokenSource = tokSource.String
	}
	if len(r.requiredToolsets) > 0 {
		a.MissingScopes = MissingScopes(a.Scopes, RequiredScopes(r.requiredToolsets))
	} else {
		a.MissingScopes = []string{}
	}
	a.Warnings = AccountWarnings(*a, r.clk.Now())
}

func reauthRequiredError(handle string, upstream *errs.UpstreamError) *errs.Error {
	opts := []errs.Option{
		errs.WithDetails{"account": handle},
		errs.WithHint(fmt.Sprintf("The account token expired or was revoked; call accounts_connect for @%s to reconnect.", handle)),
	}
	if upstream != nil {
		opts = append(opts, errs.WithUpstream(*upstream))
	}
	return errs.New(errs.CodeReauthRequired, fmt.Sprintf("account @%s requires reauthentication", handle), opts...)
}

func accountIneligibleError(handle string, upstream *errs.UpstreamError) *errs.Error {
	opts := []errs.Option{
		errs.WithDetails{"account": handle},
	}
	if upstream != nil {
		opts = append(opts, errs.WithUpstream(*upstream))
	}
	return errs.New(errs.CodeAccountIneligible, fmt.Sprintf("account @%s is ineligible for Threads API access", handle), opts...)
}

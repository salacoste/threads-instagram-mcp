package accounts

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

// PrincipalKindOAuthSubject is the principals.kind value for federated and external OAuth principals.
const PrincipalKindOAuthSubject = "oauth_subject"

// UpsertFromFederation atomically looks up or creates a principal (kind=oauth_subject)
// and its Threads account for (principal_id, platform="threads", meta_user_id) in one
// SQLite transaction (STORY-11-06 / FR-082 AC1).
//
// Principal identity is keyed strictly by subject (defaulting to "threads:<metaUserID>"
// when subject is empty) and never by handle. Re-login of the same user reuses the
// existing principal and account IDs, preserves is_default, and resets status to active.
func (r *Registry) UpsertFromFederation(ctx context.Context, subject, handle, metaUserID string) (principalID string, acct Account, err error) {
	if r == nil || r.db == nil {
		return "", Account{}, errs.New(errs.CodeInternal, "registry not initialized")
	}
	metaUserID = strings.TrimSpace(metaUserID)
	if metaUserID == "" {
		return "", Account{}, errs.InvalidArgument("meta_user_id", "meta_user_id is required")
	}
	subject = strings.TrimSpace(subject)
	if subject == "" {
		subject = PlatformThreads + ":" + metaUserID
	}
	handle = strings.TrimSpace(handle)
	now := r.clk.Now().UTC()
	nowStr := formatTime(now)

	tx, err := r.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return "", Account{}, fmt.Errorf("accounts: federation begin tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	err = tx.QueryRowContext(ctx, `
		SELECT id
		FROM principals
		WHERE kind = ? AND subject = ?
	`, PrincipalKindOAuthSubject, subject).Scan(&principalID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		principalID = r.idg.New("pr")
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO principals (id, kind, subject, created_at)
			VALUES (?, ?, ?, ?)
		`, principalID, PrincipalKindOAuthSubject, subject, nowStr); err != nil {
			return "", Account{}, fmt.Errorf("accounts: federation insert principal: %w", err)
		}
	case err != nil:
		return "", Account{}, fmt.Errorf("accounts: federation lookup principal: %w", err)
	}

	var existingAcctID string
	var isDefaultInt int
	var existingGrantStr string
	err = tx.QueryRowContext(ctx, `
		SELECT id, is_default, grant_expires_at
		FROM accounts
		WHERE principal_id = ? AND platform = ? AND meta_user_id = ?
	`, principalID, PlatformThreads, metaUserID).Scan(&existingAcctID, &isDefaultInt, &existingGrantStr)

	var acctID string
	switch {
	case errors.Is(err, sql.ErrNoRows):
		acctID = r.idg.New("acc")
		isDefaultInt = 0
		existingGrantStr = formatTime(now.Add(DefaultGrantDuration))
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO accounts (id, principal_id, platform, meta_user_id, handle, auth_profile, is_default, status, grant_expires_at)
			VALUES (?, ?, ?, ?, ?, ?, 0, ?, ?)
		`, acctID, principalID, PlatformThreads, metaUserID, handle, AuthProfileThreadsOAuth, StatusActive, existingGrantStr); err != nil {
			return "", Account{}, fmt.Errorf("accounts: federation insert account: %w", err)
		}
	case err != nil:
		return "", Account{}, fmt.Errorf("accounts: federation lookup account: %w", err)
	default:
		acctID = existingAcctID
		if _, err := tx.ExecContext(ctx, `
			UPDATE accounts
			SET handle = ?, auth_profile = ?, status = ?
			WHERE principal_id = ? AND id = ?
		`, handle, AuthProfileThreadsOAuth, StatusActive, principalID, acctID); err != nil {
			return "", Account{}, fmt.Errorf("accounts: federation update account: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return "", Account{}, fmt.Errorf("accounts: federation commit: %w", err)
	}
	committed = true

	acct = Account{
		ID:             acctID,
		PrincipalID:    principalID,
		Platform:       PlatformThreads,
		MetaUserID:     metaUserID,
		Handle:         handle,
		AuthProfile:    AuthProfileThreadsOAuth,
		IsDefault:      isDefaultInt != 0,
		Status:         StatusActive,
		GrantExpiresAt: parseTime(existingGrantStr),
		MissingScopes:  []string{},
	}
	acct.Warnings = AccountWarnings(acct, now)
	return principalID, acct, nil
}

package accounts

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

// TokenStore encrypts and stores Meta access tokens in the SQLite tokens table
// using an AEAD Envelope (aad = account_id || 0x00 || kind) and registers every
// secret token put or opened into *obs.SecretRegistry (STORY-03-01, STORY-03-02).
type TokenStore struct {
	db  *store.DB
	env *secrets.Envelope
	clk clock.Clock
	reg *obs.SecretRegistry
}

// NewTokenStore creates a TokenStore backed by db and sealed via env.
// If clk is nil, clock.Real{} is used. If reg is nil, obs.DefaultRegistry() is used.
func NewTokenStore(db *store.DB, env *secrets.Envelope, clk clock.Clock, reg *obs.SecretRegistry) *TokenStore {
	if clk == nil {
		clk = clock.Real{}
	}
	if reg == nil {
		reg = obs.DefaultRegistry()
	}
	return &TokenStore{
		db:  db,
		env: env,
		clk: clk,
		reg: reg,
	}
}

// TokenAAD builds the canonical AEAD additional authenticated data:
// account_id || 0x00 || kind.
func TokenAAD(accountID, kind string) []byte {
	aad := make([]byte, 0, len(accountID)+1+len(kind))
	aad = append(aad, accountID...)
	aad = append(aad, 0x00)
	aad = append(aad, kind...)
	return aad
}

// RegisterSecret registers a raw secret token string in the TokenStore's SecretRegistry.
func (s *TokenStore) RegisterSecret(secret string) {
	if s != nil && s.reg != nil && secret != "" {
		s.reg.Register(secret)
	}
}

// Put seals tok.Value with AAD account_id||0x00||kind and upserts the row into tokens.
// tok.Value is registered in SecretRegistry before encryption.
func (s *TokenStore) Put(ctx context.Context, tok Token) error {
	if s == nil || s.db == nil || s.env == nil {
		return errs.New(errs.CodeInternal, "token store not initialized")
	}
	if strings.TrimSpace(tok.AccountID) == "" {
		return errs.InvalidArgument("account_id", "account_id is required")
	}
	if tok.Value == "" {
		return errs.InvalidArgument("token", "token value is required")
	}
	if tok.Kind == "" {
		tok.Kind = TokenKindLongLived
	}
	if tok.Source == "" {
		tok.Source = TokenSourceOAuth
	}
	if tok.Source != TokenSourceOAuth && tok.Source != TokenSourceImported {
		return errs.InvalidArgument("source", "token source must be 'oauth' or 'imported'")
	}

	// Register secret immediately for redaction (STORY-03-02).
	s.RegisterSecret(tok.Value)

	plain := []byte(tok.Value)
	defer clear(plain)

	ct, err := s.env.Seal(ctx, plain, TokenAAD(tok.AccountID, tok.Kind))
	if err != nil {
		return err
	}
	kekID, err := secrets.ExtractKEKID(ct)
	if err != nil {
		return fmt.Errorf("accounts: token extract kek_id: %w", err)
	}

	_, err = s.db.SQL().ExecContext(ctx, `
		INSERT INTO tokens (account_id, kind, ct, kek_id, expires_at, refreshed_at, scopes, source)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(account_id, kind) DO UPDATE SET
			ct = excluded.ct,
			kek_id = excluded.kek_id,
			expires_at = excluded.expires_at,
			refreshed_at = excluded.refreshed_at,
			scopes = excluded.scopes,
			source = excluded.source
	`,
		tok.AccountID,
		tok.Kind,
		ct,
		kekID,
		formatTime(tok.ExpiresAt),
		formatTime(tok.RefreshedAt),
		encodeScopes(tok.Scopes),
		tok.Source,
	)
	if err != nil {
		return fmt.Errorf("accounts: token put (%s/%s): %w", tok.AccountID, tok.Kind, err)
	}
	return nil
}

// Get fetches and decrypts the token for (accountID, kind) scoped to principalID.
// A missing token or an account belonging to another principal returns errs.CodeNotFound.
// Decryption failure returns secrets.ErrDecrypt; missing KEK returns errs.CodeKEKUnavailable.
func (s *TokenStore) Get(ctx context.Context, principalID, accountID, kind string) (Token, error) {
	if s == nil || s.db == nil || s.env == nil {
		return Token{}, errs.New(errs.CodeInternal, "token store not initialized")
	}
	if strings.TrimSpace(principalID) == "" || strings.TrimSpace(accountID) == "" {
		return Token{}, errs.New(errs.CodeNotFound, "token not found")
	}
	if kind == "" {
		kind = TokenKindLongLived
	}

	var (
		ct          []byte
		kekID       string
		expiresAt   string
		refreshedAt string
		scopesStr   string
		source      string
	)
	err := s.db.SQL().QueryRowContext(ctx, `
		SELECT t.ct, t.kek_id, t.expires_at, t.refreshed_at, t.scopes, t.source
		FROM tokens t
		JOIN accounts a ON a.id = t.account_id
		WHERE a.principal_id = ? AND t.account_id = ? AND t.kind = ?
	`, principalID, accountID, kind).Scan(&ct, &kekID, &expiresAt, &refreshedAt, &scopesStr, &source)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Token{}, errs.New(errs.CodeNotFound, "token not found")
		}
		return Token{}, fmt.Errorf("accounts: token get (%s/%s): %w", accountID, kind, err)
	}

	plain, err := s.env.Open(ctx, ct, TokenAAD(accountID, kind))
	if err != nil {
		return Token{}, err
	}
	val := string(plain)
	clear(plain)

	// Register opened secret in SecretRegistry (STORY-03-02).
	s.RegisterSecret(val)

	return Token{
		AccountID:   accountID,
		Kind:        kind,
		Value:       val,
		KEKID:       kekID,
		ExpiresAt:   parseTime(expiresAt),
		RefreshedAt: parseTime(refreshedAt),
		Scopes:      decodeScopes(scopesStr),
		Source:      source,
	}, nil
}

// Delete removes the token for (accountID, kind) scoped to principalID.
// Deleting a non-existent or foreign-principal token is a no-op.
func (s *TokenStore) Delete(ctx context.Context, principalID, accountID, kind string) error {
	if s == nil || s.db == nil {
		return errs.New(errs.CodeInternal, "token store not initialized")
	}
	if strings.TrimSpace(principalID) == "" || strings.TrimSpace(accountID) == "" {
		return nil
	}
	if kind == "" {
		kind = TokenKindLongLived
	}
	_, err := s.db.SQL().ExecContext(ctx, `
		DELETE FROM tokens
		WHERE account_id = ? AND kind = ?
		  AND EXISTS (
			SELECT 1 FROM accounts a
			WHERE a.id = tokens.account_id AND a.principal_id = ?
		  )
	`, accountID, kind, principalID)
	if err != nil {
		return fmt.Errorf("accounts: token delete (%s/%s): %w", accountID, kind, err)
	}
	return nil
}

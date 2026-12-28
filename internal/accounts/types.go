// Package accounts manages connected Meta Threads accounts, encrypted token
// storage, KEK rotation, OAuth connection, manual token import, token refresh,
// grant/2027-rule warnings, and principal-scoped account resolution (EPIC-03).
package accounts

import (
	"sort"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
)

const (
	// PlatformThreads identifies Meta Threads accounts.
	PlatformThreads = "threads"
	// PlatformInstagram identifies Meta Instagram professional accounts.
	PlatformInstagram = "instagram"

	// AuthProfileThreadsOAuth is the default auth_profile for connected Threads accounts.
	AuthProfileThreadsOAuth = string(domain.AuthThreads)

	// Account statuses persisted in accounts.status.
	StatusActive         = "active"
	StatusReauthRequired = "reauth_required"
	StatusIneligible     = "ineligible"
	StatusDisconnected   = "disconnected"

	// TokenKindLongLived is the kind for 60-day Threads long-lived access tokens.
	TokenKindLongLived = "long_lived"

	// Token sources persisted in tokens.source (checked by SQLite triggers in 0002_vault.sql).
	TokenSourceOAuth    = "oauth"
	TokenSourceImported = "imported"

	// AccountsResourceURI is the MCP resource URI notified when account state changes.
	AccountsResourceURI = "threads-instagram-mcp://accounts"

	// DefaultLongLivedDuration is the fallback 60-day lifetime for long-lived Threads tokens.
	DefaultLongLivedDuration = 60 * 24 * time.Hour

	// DefaultGrantDuration is the fallback 90-day data-access grant lifetime.
	DefaultGrantDuration = 90 * 24 * time.Hour

	// DefaultOAuthStateTTL is the 10-minute lifetime of one-time OAuth anti-CSRF states.
	DefaultOAuthStateTTL = 10 * time.Minute

	// DefaultMinImportValidity is the minimum remaining lifetime required for manually imported tokens.
	DefaultMinImportValidity = 24 * time.Hour
)

// Account is a connected (or previously connected) social account owned by a principal.
// It never carries secret token material or kek_id.
type Account struct {
	ID             string    `json:"account_id"`
	PrincipalID    string    `json:"-"`
	Platform       string    `json:"platform"`
	MetaUserID     string    `json:"meta_user_id,omitempty"`
	Handle         string    `json:"handle"`
	AuthProfile    string    `json:"auth_profile"`
	IsDefault      bool      `json:"is_default"`
	Status         string    `json:"status"`
	TokenExpiresAt time.Time `json:"token_expires_at,omitempty"`
	GrantExpiresAt time.Time `json:"grant_expires_at,omitempty"`
	TokenSource    string    `json:"token_source,omitempty"`
	Scopes         []string  `json:"scopes,omitempty"`
	MissingScopes  []string  `json:"missing_scopes"`
	Warnings       []Warning `json:"warnings"`
}

// Ref converts the Account to a lightweight domain.AccountRef.
func (a Account) Ref() domain.AccountRef {
	return domain.AccountRef{
		ID:         a.ID,
		Platform:   a.Platform,
		MetaUserID: a.MetaUserID,
		Handle:     a.Handle,
	}
}

// Token holds a decrypted token record from TokenStore.
type Token struct {
	AccountID   string
	Kind        string
	Value       string
	KEKID       string
	ExpiresAt   time.Time
	RefreshedAt time.Time
	Scopes      []string
	Source      string // "oauth" | "imported"
}

// String redacts Token.Value if a Token is ever formatted.
func (t Token) String() string {
	return "Token{AccountID:" + t.AccountID + ", Kind:" + t.Kind + ", Source:" + t.Source + ", Value:[REDACTED]}"
}

// Warning describes an actionable account health warning (grant expiry or 2027-03-22 rule).
type Warning struct {
	Code    string         `json:"code"`
	Account string         `json:"account"`
	Message string         `json:"message"`
	Hint    string         `json:"hint"`
	Details map[string]any `json:"details,omitempty"`
}

// StartConnectResult is returned by Connector.StartConnect.
type StartConnectResult struct {
	AuthorizeURL string
	State        string
	Scopes       []string
	ExpiresAt    time.Time
}

// ConnectResult is returned by Connector.Callback and Importer.ImportToken.
type ConnectResult struct {
	Account       Account
	MissingScopes []string
	Hint          string
}

// RotateReport summarizes a KEK rotation across all encrypted tables.
type RotateReport struct {
	Rows     int
	ByTable  map[string]int
	OldKEKID string
	NewKEKID string
}

// RefreshDecision is the pure policy result of RefreshDue.
type RefreshDecision int

const (
	// RefreshSkip means the token does not need refreshing yet.
	RefreshSkip RefreshDecision = iota
	// RefreshNeeded means the token is eligible and due for refresh.
	RefreshNeeded
	// RefreshExpired means the token has already expired and requires reauthentication.
	RefreshExpired
)

// String returns a human-readable name for d.
func (d RefreshDecision) String() string {
	switch d {
	case RefreshSkip:
		return "Skip"
	case RefreshNeeded:
		return "Refresh"
	case RefreshExpired:
		return "Expired"
	default:
		return "Unknown"
	}
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC()
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC()
	}
	return time.Time{}
}

func encodeScopes(scopes []string) string {
	clean := normalizeScopes(scopes)
	return strings.Join(clean, ",")
}

func decodeScopes(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return normalizeScopes(strings.Split(s, ","))
}

func normalizeScopes(scopes []string) []string {
	if len(scopes) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(scopes))
	out := make([]string, 0, len(scopes))
	for _, raw := range scopes {
		sc := strings.TrimSpace(raw)
		if sc == "" {
			continue
		}
		if _, ok := seen[sc]; ok {
			continue
		}
		seen[sc] = struct{}{}
		out = append(out, sc)
	}
	sort.Strings(out)
	return out
}

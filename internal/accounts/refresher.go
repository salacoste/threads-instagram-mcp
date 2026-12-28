package accounts

import (
	"context"
	"log/slog"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
)

const (
	// DefaultRefreshThreshold is the default 7-day lead window before expiry (168h, OQ-11).
	DefaultRefreshThreshold = 7 * 24 * time.Hour

	// DefaultRefreshCheckInterval is the default 1-hour refresh check cadence (OQ-11).
	DefaultRefreshCheckInterval = 1 * time.Hour

	// MinTokenAgeForRefresh is Meta's 24-hour minimum token age before refreshing.
	MinTokenAgeForRefresh = 24 * time.Hour
)

// RefreshDue is the pure token-refresh policy (STORY-03-06 AC1):
//   - RefreshExpired when expires_at <= now.
//   - RefreshSkip when the token is younger than 24h (now - refreshed_at < 24h).
//   - RefreshNeeded when expires_at - now <= threshold.
//   - RefreshSkip otherwise.
func RefreshDue(tok Token, now time.Time, threshold time.Duration) RefreshDecision {
	if threshold <= 0 {
		threshold = DefaultRefreshThreshold
	}
	if tok.ExpiresAt.IsZero() {
		return RefreshSkip
	}
	nowUTC := now.UTC()
	expUTC := tok.ExpiresAt.UTC()

	if !expUTC.After(nowUTC) {
		return RefreshExpired
	}
	if !tok.RefreshedAt.IsZero() && nowUTC.Sub(tok.RefreshedAt.UTC()) < MinTokenAgeForRefresh {
		return RefreshSkip
	}
	if expUTC.Sub(nowUTC) <= threshold {
		return RefreshNeeded
	}
	return RefreshSkip
}

// Refresher periodically checks active accounts and refreshes long-lived tokens
// before they expire, marking revoked/expired accounts as reauth_required (STORY-03-06).
type Refresher struct {
	registry  *Registry
	tokens    *TokenStore
	api       threads.ThreadsAPI
	clk       clock.Clock
	threshold time.Duration
	interval  time.Duration
	logger    *slog.Logger
}

// NewRefresher constructs a TokenRefresher with defaults for nil/zero parameters.
func NewRefresher(
	registry *Registry,
	tokens *TokenStore,
	api threads.ThreadsAPI,
	clk clock.Clock,
	threshold, interval time.Duration,
	logger *slog.Logger,
) *Refresher {
	if clk == nil {
		clk = clock.Real{}
	}
	if threshold <= 0 {
		threshold = DefaultRefreshThreshold
	}
	if interval <= 0 {
		interval = DefaultRefreshCheckInterval
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Refresher{
		registry:  registry,
		tokens:    tokens,
		api:       api,
		clk:       clk,
		threshold: threshold,
		interval:  interval,
		logger:    logger,
	}
}

// Run performs an immediate check and then runs CheckOnce every interval on clk until ctx is cancelled.
func (r *Refresher) Run(ctx context.Context) error {
	if r == nil {
		return errs.New(errs.CodeInternal, "refresher not initialized")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	_ = r.CheckOnce(ctx)

	for {
		timer := r.clk.NewTimer(r.interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C():
			_ = r.CheckOnce(ctx)
		}
	}
}

// CheckOnce scans all active accounts once and refreshes any due long-lived tokens.
func (r *Refresher) CheckOnce(ctx context.Context) error {
	if r == nil || r.registry == nil || r.tokens == nil || r.api == nil {
		return errs.New(errs.CodeInternal, "refresher not initialized")
	}
	accts, err := r.registry.listActiveForRefresh(ctx)
	if err != nil {
		return err
	}

	now := r.clk.Now().UTC()
	for _, acct := range accts {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		tok, err := r.tokens.Get(ctx, acct.PrincipalID, acct.ID, TokenKindLongLived)
		if err != nil {
			r.logger.Warn("accounts refresher: failed to load token",
				slog.String("account_id", acct.ID),
				slog.String("error", err.Error()),
			)
			continue
		}

		decision := RefreshDue(tok, now, r.threshold)
		switch decision {
		case RefreshSkip:
			continue
		case RefreshExpired:
			if setErr := r.registry.SetStatus(ctx, acct.PrincipalID, acct.ID, StatusReauthRequired); setErr != nil {
				r.logger.Warn("accounts refresher: failed to mark expired account reauth_required",
					slog.String("account_id", acct.ID),
					slog.String("error", setErr.Error()),
				)
			}
		case RefreshNeeded:
			r.refreshAccount(ctx, acct, tok, now)
		default:
			continue
		}
	}
	return nil
}

func (r *Refresher) refreshAccount(ctx context.Context, acct Account, tok Token, now time.Time) {
	refreshed, err := r.api.RefreshToken(ctx, tok.Value)
	if err != nil {
		if e, ok := errs.As(err); ok && e.Code == errs.CodeReauthRequired {
			if setErr := r.registry.SetStatus(ctx, acct.PrincipalID, acct.ID, StatusReauthRequired); setErr != nil {
				r.logger.Warn("accounts refresher: failed to mark reauth_required",
					slog.String("account_id", acct.ID),
					slog.String("error", setErr.Error()),
				)
			}
			return
		}
		// Transient error (unavailable, retryable upstream_error, etc.): keep status active and retry on next tick.
		r.logger.Warn("accounts refresher: transient refresh error, will retry",
			slog.String("account_id", acct.ID),
			slog.String("error", err.Error()),
		)
		return
	}

	newExp := now.Add(DefaultLongLivedDuration)
	if refreshed.ExpiresIn > 0 {
		newExp = now.Add(time.Duration(refreshed.ExpiresIn) * time.Second)
	}

	// Preserve tok.Source (oauth | imported) and tok.Scopes.
	updated := Token{
		AccountID:   tok.AccountID,
		Kind:        tok.Kind,
		Value:       refreshed.AccessToken,
		ExpiresAt:   newExp,
		RefreshedAt: now,
		Scopes:      tok.Scopes,
		Source:      tok.Source,
	}
	if putErr := r.tokens.Put(ctx, updated); putErr != nil {
		r.logger.Warn("accounts refresher: failed to store refreshed token",
			slog.String("account_id", acct.ID),
			slog.String("error", putErr.Error()),
		)
	}
}

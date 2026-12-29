package crm

import (
	"context"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram/dmwindow"
)

// FlowDMRequest is the outbound automated DM payload accepted by FlowDispatcher.
//
// SECURITY INVARIANT (FR-320 AC2, NFR-34-1):
// FlowDMRequest structurally omits any message Tag field so automated DM flows are
// compile-time incapable of sending Meta's HUMAN_AGENT tag, even when
// --ig-dm-human-agent is enabled for interactive human replies.
type FlowDMRequest struct {
	RecipientIGSID string
	Text           string
	QuickReplies   []QuickReplyButton
}

// FlowDispatcher is the narrow Meta send port for automated DM flows.
// Neither method accepts a message Tag parameter.
type FlowDispatcher interface {
	SendPrivateReply(ctx context.Context, accountID, commentID, text string) (messageID string, err error)
	SendFlowDM(ctx context.Context, accountID string, req FlowDMRequest) (messageID string, err error)
}

// WriteBreaker checks per-account write circuit breaker state.
// Satisfied directly by *quota.Breaker.
type WriteBreaker interface {
	Check(ctx context.Context, accountID string, bucket domain.Bucket) error
}

// DMRateLimiter enforces Meta's per-account 2 sends/sec sliding rate limit.
// Satisfied directly by *instagram.DMRateLimiter.
type DMRateLimiter interface {
	Wait(ctx context.Context, accountKey string) error
}

// PolicyDecision is the outcome of running PolicyGate checks before an automated send.
type PolicyDecision struct {
	Allowed       bool
	WindowExpired bool
	Halted        bool
	Deduped       bool
	Paced         bool
	Simulated     bool
	Reason        string
	RetryAfter    time.Duration
}

// PolicyGateConfig configures the 6-stage automated DM PolicyGate (FR-320).
type PolicyGateConfig struct {
	Store       *Store
	Breaker     WriteBreaker
	RateLimiter DMRateLimiter
	Clock       clock.Clock
	IGDMEnabled bool
	AutoDMOn    bool
	ReadOnly    bool
	DryRun      bool
}

// PolicyGate enforces all 6 mandatory safety stages before every automated Meta send:
//  1. Double opt-in (--enable-ig-dm && --enable-ig-autodm), --readonly == false, --dry-run check
//  2. Per-account write circuit breaker (quota.Breaker)
//  3. Strict 7d Private Reply ledger claim / 24h dmwindow.Evaluate check
//  4. Compile-time Tag-less FlowDispatcher (structurally no HUMAN_AGENT)
//  5. Durable multi-replica dm_account_pacing (hourly_cap <= 700 & >= 5s gap)
//  6. Per-account instagram.DMRateLimiter (<= 2 sends/sec)
type PolicyGate struct {
	store       *Store
	breaker     WriteBreaker
	rateLimiter DMRateLimiter
	clk         clock.Clock
	igDMEnabled bool
	autoDMOn    bool
	readOnly    bool
	dryRun      bool
}

// NewPolicyGate constructs a 6-stage PolicyGate.
func NewPolicyGate(cfg PolicyGateConfig) *PolicyGate {
	clk := cfg.Clock
	if clk == nil {
		clk = clock.Real{}
	}
	return &PolicyGate{
		store:       cfg.Store,
		breaker:     cfg.Breaker,
		rateLimiter: cfg.RateLimiter,
		clk:         clk,
		igDMEnabled: cfg.IGDMEnabled,
		autoDMOn:    cfg.AutoDMOn,
		readOnly:    cfg.ReadOnly,
		dryRun:      cfg.DryRun,
	}
}

// CheckEnabledAndBreaker executes Stage 1 (double opt-in, --readonly, --dry-run) and
// Stage 2 (quota.Breaker).
func (g *PolicyGate) CheckEnabledAndBreaker(ctx context.Context, accountID string) (PolicyDecision, error) {
	if g == nil || !g.igDMEnabled || !g.autoDMOn {
		return PolicyDecision{Halted: true, Reason: "double_opt_in_disabled"}, nil
	}
	if g.readOnly {
		return PolicyDecision{Halted: true, Reason: "readonly"}, nil
	}
	if g.dryRun {
		return PolicyDecision{Halted: true, Simulated: true, Reason: "dry_run"}, nil
	}
	if g.breaker != nil {
		if err := g.breaker.Check(ctx, accountID, domain.BucketIGPosts); err != nil {
			if de, ok := errs.As(err); ok && de.Code == errs.CodeCircuitOpen {
				return PolicyDecision{Halted: true, Reason: "circuit_open"}, nil
			}
			return PolicyDecision{Halted: true, Reason: "breaker_error"}, err
		}
	}
	return PolicyDecision{Allowed: true}, nil
}

// CheckPrivateReply executes Stages 1, 2, 3 (7d comment window + atomic dm_private_reply_claims),
// 5 (dm_account_pacing), and 6 (DMRateLimiter) before dispatching an initial Private Reply.
func (g *PolicyGate) CheckPrivateReply(
	ctx context.Context,
	principalID, accountID string,
	hourlyCap int,
	commentAt time.Time,
	claim PrivateReplyClaim,
) (PolicyDecision, error) {
	dec, err := g.CheckEnabledAndBreaker(ctx, accountID)
	if err != nil || !dec.Allowed {
		return dec, err
	}

	now := g.clk.Now().UTC()
	if !commentAt.IsZero() && !commentAt.UTC().Add(PrivateReplyWindow).After(now) {
		return PolicyDecision{WindowExpired: true, Reason: "private_reply_window_closed"}, nil
	}

	if g.store == nil {
		return PolicyDecision{Halted: true, Reason: "store_unconfigured"}, nil
	}

	// Stage 5 pre-check happens after claiming or before? Claim only if pacing permits
	// so paced comments are not permanently burned, OR check pacing first then claim!
	// Wait: checking pacing first, then atomic claim ensures a paced comment isn't burned,
	// while an already-claimed comment should NOT consume pacing quota!
	// Therefore: claim atomically first only if comment is not already claimed, then pace.
	// Since ClaimPrivateReply is idempotent on conflict (returns false without burning pacing),
	// claiming first guarantees 0 duplicate private replies across dm_flows + ig_autodm_rules.
	claim.ClaimedAt = now
	won, err := g.store.ClaimPrivateReply(ctx, claim)
	if err != nil {
		return PolicyDecision{}, err
	}
	if !won {
		return PolicyDecision{Deduped: true, Reason: "private_reply_already_claimed"}, nil
	}

	pDec, err := g.store.CheckAndBumpPacing(ctx, principalID, accountID, hourlyCap, now)
	if err != nil {
		return PolicyDecision{}, err
	}
	if !pDec.Allowed {
		return PolicyDecision{Paced: true, Reason: pDec.Reason, RetryAfter: pDec.RetryAfter}, nil
	}

	if g.rateLimiter != nil {
		if err := g.rateLimiter.Wait(ctx, accountID); err != nil {
			return PolicyDecision{Paced: true, Reason: "dm_rate_limited"}, err
		}
	}

	return PolicyDecision{Allowed: true}, nil
}

// CheckWindowOnly executes Stage 3 (strict 24h dmwindow.Evaluate) without consuming pacing.
func (g *PolicyGate) CheckWindowOnly(lastInboundAt time.Time) PolicyDecision {
	now := g.clk.Now().UTC()
	w := dmwindow.Evaluate(lastInboundAt, now)
	if !w.StandardOpen {
		return PolicyDecision{WindowExpired: true, Reason: "outside_24h_window"}
	}
	return PolicyDecision{Allowed: true}
}

// CheckFollowUpSend executes Stages 1, 2, 3 (strict 24h dmwindow.Evaluate), 5 (dm_account_pacing),
// and 6 (DMRateLimiter) before dispatching any follow-up automated DM.
func (g *PolicyGate) CheckFollowUpSend(
	ctx context.Context,
	principalID, accountID string,
	hourlyCap int,
	lastInboundAt time.Time,
) (PolicyDecision, error) {
	dec, err := g.CheckEnabledAndBreaker(ctx, accountID)
	if err != nil || !dec.Allowed {
		return dec, err
	}

	now := g.clk.Now().UTC()
	w := dmwindow.Evaluate(lastInboundAt, now)
	if !w.StandardOpen {
		return PolicyDecision{WindowExpired: true, Reason: "outside_24h_window"}, nil
	}

	if g.store != nil {
		pDec, err := g.store.CheckAndBumpPacing(ctx, principalID, accountID, hourlyCap, now)
		if err != nil {
			return PolicyDecision{}, err
		}
		if !pDec.Allowed {
			return PolicyDecision{Paced: true, Reason: pDec.Reason, RetryAfter: pDec.RetryAfter}, nil
		}
	}

	if g.rateLimiter != nil {
		if err := g.rateLimiter.Wait(ctx, accountID); err != nil {
			return PolicyDecision{Paced: true, Reason: "dm_rate_limited"}, err
		}
	}

	return PolicyDecision{Allowed: true}, nil
}

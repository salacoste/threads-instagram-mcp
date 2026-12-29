package doctor

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
)

const (
	scopeThreadsProfileDiscovery    = "threads_profile_discovery"
	scopeIGBasic                    = "instagram_basic"
	scopeIGContentPublish           = "instagram_content_publish"
	scopeIGBusinessBasic            = "instagram_business_basic"
	scopeIGBusinessContentPublish   = "instagram_business_content_publish"
	scopeIGManageMessages           = "instagram_manage_messages"
	scopeIGBusinessManageMessages   = "instagram_business_manage_messages"
	scopePagesShowList              = "pages_show_list"
	scopeHumanAgent                 = "human_agent"
)

// AppReviewScopeProber optionally probes live granted scopes (for example via Meta's
// debug_token endpoint) for a connected account. When nil or when a probe returns an
// empty slice or error, the runner falls back to the stored token scopes on the account.
type AppReviewScopeProber interface {
	ProbeScopes(ctx context.Context, acct accounts.Account) ([]string, error)
}

// AppReviewScopeProbeFunc adapts a function to AppReviewScopeProber.
type AppReviewScopeProbeFunc func(ctx context.Context, acct accounts.Account) ([]string, error)

// ProbeScopes invokes f(ctx, acct).
func (f AppReviewScopeProbeFunc) ProbeScopes(ctx context.Context, acct accounts.Account) ([]string, error) {
	return f(ctx, acct)
}

// RunnerOption configures optional Runner capabilities.
type RunnerOption func(*Runner)

// WithCheckFilter sets a default check filter (for example "app-review") used when
// Runner.Run is invoked with an empty filter string.
func WithCheckFilter(filter string) RunnerOption {
	return func(r *Runner) {
		r.checkFilter = strings.TrimSpace(filter)
	}
}

// WithAppReviewProber injects a live scope prober (e.g. Meta debug_token) for the app_review check.
func WithAppReviewProber(p AppReviewScopeProber) RunnerOption {
	return func(r *Runner) {
		r.appReviewProber = p
	}
}

func (r *Runner) checkAppReview(ctx context.Context, accts []accounts.Account, loaded bool) []Check {
	if !loaded {
		return []Check{{
			Name:    "app_review",
			Status:  StatusWarn,
			Code:    CodeAppReviewScopeMissing,
			Message: "unable to inspect connected accounts for Meta App Review readiness",
			Hint:    "verify database migrations and connectivity, then re-run 'threads-instagram-mcp doctor --check=app-review'",
		}}
	}
	if len(accts) == 0 {
		return []Check{{
			Name:    "app_review",
			Status:  StatusWarn,
			Code:    CodeAppReviewScopeMissing,
			Message: "no connected accounts found to evaluate Meta App Review readiness",
			Hint:    "connect an account via OAuth or 'threads-instagram-mcp accounts import', then re-run 'doctor --check=app-review'",
		}}
	}

	var findings []Check
	familySummary := make([]map[string]any, 0, len(accts))

	for _, a := range accts {
		granted, source := r.resolveAppReviewScopes(ctx, a)
		scopeSet := normalizeScopeSet(granted)

		platform := strings.ToLower(strings.TrimSpace(a.Platform))
		if platform == "" {
			platform = accounts.PlatformThreads
		}

		var acctFindings []Check
		var families map[string]string

		switch platform {
		case accounts.PlatformInstagram:
			acctFindings, families = evaluateIGAppReview(a, scopeSet, r.deps.Config.IGDM.HumanAgentEnabled)
		default:
			acctFindings, families = evaluateThreadsAppReview(a, scopeSet)
		}

		for i := range acctFindings {
			if acctFindings[i].Details == nil {
				acctFindings[i].Details = map[string]any{}
			}
			acctFindings[i].Details["scope_source"] = source
		}
		findings = append(findings, acctFindings...)

		familySummary = append(familySummary, map[string]any{
			"account":      a.Handle,
			"platform":     platform,
			"auth_profile": a.AuthProfile,
			"scope_source": source,
			"families":     families,
		})
	}

	if len(findings) == 0 {
		return []Check{{
			Name:    "app_review",
			Status:  StatusOK,
			Code:    CodeAppReviewOK,
			Message: fmt.Sprintf("all %d connected account(s) satisfy Meta App Review feature-family scopes", len(accts)),
			Details: map[string]any{
				"accounts": len(accts),
				"summary":  familySummary,
			},
		}}
	}
	return findings
}

func (r *Runner) resolveAppReviewScopes(ctx context.Context, acct accounts.Account) ([]string, string) {
	if r.appReviewProber != nil {
		if probed, err := r.appReviewProber.ProbeScopes(ctx, acct); err == nil && len(probed) > 0 {
			return probed, "debug_token"
		}
	}
	return acct.Scopes, "stored_token"
}

func normalizeScopeSet(scopes []string) map[string]bool {
	set := make(map[string]bool, len(scopes))
	for _, raw := range scopes {
		sc := strings.ToLower(strings.TrimSpace(raw))
		if sc != "" {
			set[sc] = true
		}
	}
	return set
}

func evaluateThreadsAppReview(a accounts.Account, have map[string]bool) ([]Check, map[string]string) {
	families := map[string]string{
		"standard_publish":          "ready",
		"threads_profile_discovery": "ready",
	}
	var findings []Check

	var missingPublish []string
	for _, sc := range []string{accounts.ScopeThreadsBasic, accounts.ScopeThreadsContentPublish} {
		if !have[sc] {
			missingPublish = append(missingPublish, sc)
		}
	}
	if len(missingPublish) > 0 {
		sort.Strings(missingPublish)
		families["standard_publish"] = "pending"
		findings = append(findings, Check{
			Name:    "app_review",
			Status:  StatusWarn,
			Code:    CodeAppReviewScopeMissing,
			Message: fmt.Sprintf("Threads account @%s missing standard publish scopes: %s", a.Handle, strings.Join(missingPublish, ", ")),
			Hint:    fmt.Sprintf("request %s in Meta App Review and reconnect @%s", strings.Join(missingPublish, ", "), a.Handle),
			Details: map[string]any{
				"account":        a.Handle,
				"platform":       accounts.PlatformThreads,
				"feature_family": "standard_publish",
				"missing_scopes": missingPublish,
			},
		})
	}

	if !have[scopeThreadsProfileDiscovery] {
		families["threads_profile_discovery"] = "pending"
		findings = append(findings, Check{
			Name:    "app_review",
			Status:  StatusWarn,
			Code:    CodeAppReviewDiscoveryPending,
			Message: fmt.Sprintf("Threads account @%s missing %s (Threads Profile Discovery requires Meta App Review Advanced Access)", a.Handle, scopeThreadsProfileDiscovery),
			Hint:    fmt.Sprintf("complete Meta App Review for %s and reconnect @%s (see docs/meta-app-review.md)", scopeThreadsProfileDiscovery, a.Handle),
			Details: map[string]any{
				"account":        a.Handle,
				"platform":       accounts.PlatformThreads,
				"feature_family": "threads_profile_discovery",
				"missing_scopes": []string{scopeThreadsProfileDiscovery},
			},
		})
	}

	return findings, families
}

func evaluateIGAppReview(a accounts.Account, have map[string]bool, humanAgentEnabled bool) ([]Check, map[string]string) {
	families := map[string]string{
		"standard_publish": "ready",
		"ig_discovery":     "ready",
		"ig_dm":            "ready",
	}
	var findings []Check

	profile := domain.AuthProfile(strings.ToLower(strings.TrimSpace(a.AuthProfile)))

	// 1. Standard Publish
	var missingPublish []string
	switch profile {
	case domain.AuthIGLogin:
		if !have[scopeIGBusinessBasic] && !have[scopeIGBasic] {
			missingPublish = append(missingPublish, scopeIGBusinessBasic)
		}
		if !have[scopeIGBusinessContentPublish] && !have[scopeIGContentPublish] {
			missingPublish = append(missingPublish, scopeIGBusinessContentPublish)
		}
	case domain.AuthFBLoginPage:
		for _, sc := range []string{scopeIGBasic, scopeIGContentPublish, scopePagesShowList} {
			if !have[sc] {
				missingPublish = append(missingPublish, sc)
			}
		}
	case domain.AuthUnified, domain.AuthThreads:
		for _, sc := range []string{scopeIGBasic, scopeIGContentPublish} {
			if !have[sc] {
				missingPublish = append(missingPublish, sc)
			}
		}
	default:
		for _, sc := range []string{scopeIGBasic, scopeIGContentPublish} {
			if !have[sc] {
				missingPublish = append(missingPublish, sc)
			}
		}
	}
	if len(missingPublish) > 0 {
		sort.Strings(missingPublish)
		families["standard_publish"] = "pending"
		findings = append(findings, Check{
			Name:    "app_review",
			Status:  StatusWarn,
			Code:    CodeAppReviewScopeMissing,
			Message: fmt.Sprintf("Instagram account @%s missing standard publish scopes: %s", a.Handle, strings.Join(missingPublish, ", ")),
			Hint:    fmt.Sprintf("request %s in Meta App Review and reconnect @%s", strings.Join(missingPublish, ", "), a.Handle),
			Details: map[string]any{
				"account":        a.Handle,
				"platform":       accounts.PlatformInstagram,
				"auth_profile":   string(profile),
				"feature_family": "standard_publish",
				"missing_scopes": missingPublish,
			},
		})
	}

	// 2. IG Discovery (business_discovery / hashtag search)
	var discoveryReason string
	var missingDiscovery []string
	switch profile {
	case domain.AuthIGLogin:
		discoveryReason = "ig_login auth profile does not support business_discovery or hashtag search"
	case domain.AuthFBLoginPage:
		for _, sc := range []string{scopeIGBasic, scopePagesShowList} {
			if !have[sc] {
				missingDiscovery = append(missingDiscovery, sc)
			}
		}
	case domain.AuthUnified, domain.AuthThreads:
		if !have[scopeIGBasic] {
			missingDiscovery = append(missingDiscovery, scopeIGBasic)
		}
	default:
		if !have[scopeIGBasic] {
			missingDiscovery = append(missingDiscovery, scopeIGBasic)
		}
	}
	if discoveryReason != "" || len(missingDiscovery) > 0 {
		sort.Strings(missingDiscovery)
		families["ig_discovery"] = "pending"
		msg := fmt.Sprintf("Instagram account @%s not ready for IG Discovery (business_discovery/hashtag): %s", a.Handle, discoveryReason)
		if discoveryReason == "" {
			msg = fmt.Sprintf("Instagram account @%s missing IG Discovery scopes: %s", a.Handle, strings.Join(missingDiscovery, ", "))
		}
		findings = append(findings, Check{
			Name:    "app_review",
			Status:  StatusWarn,
			Code:    CodeAppReviewDiscoveryPending,
			Message: msg,
			Hint:    fmt.Sprintf("connect @%s via fb_login_page or unified profile with instagram_basic approved in Meta App Review", a.Handle),
			Details: map[string]any{
				"account":        a.Handle,
				"platform":       accounts.PlatformInstagram,
				"auth_profile":   string(profile),
				"feature_family": "ig_discovery",
				"missing_scopes": missingDiscovery,
			},
		})
	}

	// 3. IG DMs (instagram_manage_messages / HUMAN_AGENT)
	var missingDM []string
	hasDMScope := have[scopeIGManageMessages] || have[scopeIGBusinessManageMessages]
	if !hasDMScope {
		if profile == domain.AuthIGLogin {
			missingDM = append(missingDM, scopeIGBusinessManageMessages)
		} else {
			missingDM = append(missingDM, scopeIGManageMessages)
		}
	}
	if humanAgentEnabled && !have[scopeHumanAgent] {
		missingDM = append(missingDM, "HUMAN_AGENT")
	}
	if len(missingDM) > 0 {
		sort.Strings(missingDM)
		families["ig_dm"] = "pending"
		findings = append(findings, Check{
			Name:    "app_review",
			Status:  StatusWarn,
			Code:    CodeAppReviewDMPending,
			Message: fmt.Sprintf("Instagram account @%s pending Meta App Review for IG DMs: missing %s", a.Handle, strings.Join(missingDM, ", ")),
			Hint:    fmt.Sprintf("complete Meta App Review for %s and reconnect @%s (see docs/meta-app-review.md)", strings.Join(missingDM, ", "), a.Handle),
			Details: map[string]any{
				"account":        a.Handle,
				"platform":       accounts.PlatformInstagram,
				"auth_profile":   string(profile),
				"feature_family": "ig_dm",
				"missing_scopes": missingDM,
			},
		})
	}

	return findings, families
}

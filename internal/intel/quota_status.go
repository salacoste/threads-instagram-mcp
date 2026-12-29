package intel

import (
	"context"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

// QuotaStatusInput supplies dependencies for computing unified intelligence quota headroom (FR-327).
type QuotaStatusInput struct {
	DB               *store.DB
	PrincipalID      string
	IGAccountID      string
	ThreadsAccountID string
	Usage            *UsageTracker
	Vault            *secrets.Vault
	AdLibraryReady   *bool // optional override when Vault is not injected
	OEmbedReady      bool
	BYOKEnabled      bool
	Now              time.Time
}

// IGHashtagQuotaView summarizes rolling 7-day Instagram hashtag search budget and reserve floor.
type IGHashtagQuotaView struct {
	AccountID               string `json:"account_id,omitempty"`
	Used                    int    `json:"used"`
	Limit                   int    `json:"limit"`
	Remaining               int    `json:"remaining"`
	ReserveFloor            int    `json:"reserve_floor"`
	AutoPollBudgetAvailable int    `json:"auto_poll_budget_available"`
	ResetsAt                string `json:"resets_at,omitempty"`
}

// IGBUCUsageView summarizes observed Meta Business Use Case / App Usage header utilization.
type IGBUCUsageView struct {
	AccountID         string `json:"account_id,omitempty"`
	MaxPct            int    `json:"max_pct"`
	DeferThresholdPct int    `json:"defer_threshold_pct"`
}

// ThreadsBucketQuotaView summarizes a rolling 24h Threads discovery quota bucket.
type ThreadsBucketQuotaView struct {
	AccountID      string `json:"account_id,omitempty"`
	Bucket         string `json:"bucket"`
	Used           int    `json:"used"`
	Limit          int    `json:"limit"`
	Remaining      int    `json:"remaining"`
	DeferThreshold int    `json:"defer_threshold"`
	Window         string `json:"window"`
}

// QuotaStatusReport is the unified payload returned by intel_quota_status (FR-327).
type QuotaStatusReport struct {
	IGHashtagBudget      IGHashtagQuotaView     `json:"ig_hashtag_budget"`
	IGBUCUsage           IGBUCUsageView         `json:"ig_buc_usage"`
	ThreadsKeywordSearch ThreadsBucketQuotaView `json:"threads_keyword_search"`
	ThreadsProfileLookup ThreadsBucketQuotaView `json:"threads_profile_lookup"`
	ActiveWatchlists     int                    `json:"active_watchlists"`
	ActiveRadars         int                    `json:"active_radars"`
	AdLibraryReady       bool                   `json:"ad_library_ready"`
	OEmbedReady          bool                   `json:"oembed_ready"`
	BYOKEnabled          bool                   `json:"byok_enabled"`
	GeneratedAt          string                 `json:"generated_at"`
}

// ComputeQuotaStatus aggregates live headroom across HashtagBudgetStore, IG BUC telemetry,
// Threads 24h keyword_search & profile_lookup buckets, active watchlists/radars, Ad Library, and oEmbed.
func ComputeQuotaStatus(ctx context.Context, in QuotaStatusInput) (QuotaStatusReport, error) {
	now := in.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()

	principal := strings.TrimSpace(in.PrincipalID)
	if principal == "" {
		principal = "local"
	}

	rep := QuotaStatusReport{
		IGHashtagBudget: IGHashtagQuotaView{
			AccountID:    strings.TrimSpace(in.IGAccountID),
			Limit:        store.IGHashtagBudgetLimit,
			Remaining:    store.IGHashtagBudgetLimit,
			ReserveFloor: IntelHashtagReserveFloor,
		},
		IGBUCUsage: IGBUCUsageView{
			AccountID:         strings.TrimSpace(in.IGAccountID),
			DeferThresholdPct: IGUsageDeferThresholdPct,
		},
		ThreadsKeywordSearch: ThreadsBucketQuotaView{
			AccountID:      strings.TrimSpace(in.ThreadsAccountID),
			Bucket:         string(domain.BucketKeywordSearch),
			Limit:          ThreadsKeywordSearchLimit,
			Remaining:      ThreadsKeywordSearchLimit,
			DeferThreshold: (ThreadsKeywordSearchLimit * ThreadsKeywordSearchDeferPct) / 100,
			Window:         "24h",
		},
		ThreadsProfileLookup: ThreadsBucketQuotaView{
			AccountID:      strings.TrimSpace(in.ThreadsAccountID),
			Bucket:         string(BucketProfileLookup),
			Limit:          DefaultThreadsProfileLookupLimit,
			Remaining:      DefaultThreadsProfileLookupLimit,
			DeferThreshold: (DefaultThreadsProfileLookupLimit * ThreadsProfileLookupDeferPct) / 100,
			Window:         "24h",
		},
		OEmbedReady: in.OEmbedReady,
		BYOKEnabled: in.BYOKEnabled,
		GeneratedAt: now.Format(time.RFC3339),
	}

	if in.AdLibraryReady != nil {
		rep.AdLibraryReady = *in.AdLibraryReady
	} else if in.Vault != nil {
		rep.AdLibraryReady = HasVaultAdLibraryToken(ctx, in.Vault)
	}

	if in.Usage != nil && rep.IGBUCUsage.AccountID != "" {
		rep.IGBUCUsage.MaxPct = in.Usage.MaxPct(rep.IGBUCUsage.AccountID, now)
	}

	if in.DB != nil && in.DB.SQL() != nil {
		// 1. IG Hashtag budget (30/7d).
		if rep.IGHashtagBudget.AccountID != "" {
			hbs := store.NewHashtagBudgetStore(in.DB)
			if st, err := hbs.BudgetStatus(ctx, principal, rep.IGHashtagBudget.AccountID, now); err == nil {
				rep.IGHashtagBudget.Used = st.Used
				rep.IGHashtagBudget.Limit = st.Limit
				rep.IGHashtagBudget.Remaining = st.Remaining
				if !st.ResetsAt.IsZero() {
					rep.IGHashtagBudget.ResetsAt = st.ResetsAt.UTC().Format(time.RFC3339)
				}
			}
		}

		// 2. Threads 24h buckets from quota_ledger.
		if rep.ThreadsKeywordSearch.AccountID != "" {
			since := formatTime(now.Add(-24 * time.Hour))
			var kwUsed, plUsed int
			if err := in.DB.SQL().QueryRowContext(ctx, `
SELECT COUNT(*) FROM quota_ledger
WHERE account_id = ? AND bucket = ? AND state IN ('reserved', 'committed') AND at > ?`,
				rep.ThreadsKeywordSearch.AccountID, string(domain.BucketKeywordSearch), since,
			).Scan(&kwUsed); err == nil {
				rep.ThreadsKeywordSearch.Used = kwUsed
				rep.ThreadsKeywordSearch.Remaining = maxInt(0, rep.ThreadsKeywordSearch.Limit-kwUsed)
			}
			if err := in.DB.SQL().QueryRowContext(ctx, `
SELECT COUNT(*) FROM quota_ledger
WHERE account_id = ? AND bucket = ? AND state IN ('reserved', 'committed') AND at > ?`,
				rep.ThreadsProfileLookup.AccountID, string(BucketProfileLookup), since,
			).Scan(&plUsed); err == nil {
				rep.ThreadsProfileLookup.Used = plUsed
				rep.ThreadsProfileLookup.Remaining = maxInt(0, rep.ThreadsProfileLookup.Limit-plUsed)
			}
		}

		// 3. Active watchlists & radars counts (best-effort if tables exist).
		var wlCount, radCount int
		if err := in.DB.SQL().QueryRowContext(ctx,
			`SELECT COUNT(*) FROM competitor_watchlists WHERE principal_id = ? AND status = ?`,
			principal, StatusActive,
		).Scan(&wlCount); err == nil {
			rep.ActiveWatchlists = wlCount
		}
		if err := in.DB.SQL().QueryRowContext(ctx,
			`SELECT COUNT(*) FROM trend_radars WHERE principal_id = ? AND status = ?`,
			principal, StatusActive,
		).Scan(&radCount); err == nil {
			rep.ActiveRadars = radCount
		}
	}

	autoAvail := rep.IGHashtagBudget.Remaining - rep.IGHashtagBudget.ReserveFloor
	if autoAvail < 0 {
		autoAvail = 0
	}
	rep.IGHashtagBudget.AutoPollBudgetAvailable = autoAvail

	return rep, nil
}

// CompactIntelDiagnostics returns a compact summary map suitable for server_diagnostics.intel_status.
func CompactIntelDiagnostics(ctx context.Context, in QuotaStatusInput) map[string]any {
	rep, _ := ComputeQuotaStatus(ctx, in)
	return map[string]any{
		"active_watchlists":               rep.ActiveWatchlists,
		"active_radars":                   rep.ActiveRadars,
		"ig_hashtag_remaining":            rep.IGHashtagBudget.Remaining,
		"ig_hashtag_reserve_floor":        rep.IGHashtagBudget.ReserveFloor,
		"threads_keyword_search_used_24h": rep.ThreadsKeywordSearch.Used,
		"threads_profile_lookup_used_24h": rep.ThreadsProfileLookup.Used,
		"ad_library_ready":                rep.AdLibraryReady,
		"oembed_ready":                    rep.OEmbedReady,
		"byok_enabled":                    rep.BYOKEnabled,
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

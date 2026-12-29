package mcpserver

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/intel"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/adlibrary"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

// IntelV15Deps supplies optional Wave-11 (v1.5.0) dependencies for Gate 11 hub wiring
// without modifying Server.Options in this track.
type IntelV15Deps struct {
	AdLibrary adlibrary.Client
	Vault     *secrets.Vault
	Usage     *intel.UsageTracker
}

// IntelV15Handlers returns the 4 Wave-11 EPIC-35 handler bindings for Gate 11 registration.
func (s *Server) IntelV15Handlers(deps IntelV15Deps) map[string]Handler {
	h := &intelV15HandlerSet{srv: s, deps: deps}
	return map[string]Handler{
		"intel_trend_radar_manage": h.handleTrendRadarManage,
		"intel_trend_radar":        h.handleTrendRadar,
		"meta_ad_library_search":   h.handleAdLibrarySearch,
		"intel_quota_status":       h.handleQuotaStatus,
	}
}

// IntelStatusDiagnostics returns the compact intel_status summary block for server_diagnostics.
func (s *Server) IntelStatusDiagnostics(ctx context.Context, deps IntelV15Deps) map[string]any {
	principal := s.principalForDraftCall(ctx)
	igID, thID := s.resolveDefaultIntelAccountIDs(ctx, principal, "", "", "")
	return intel.CompactIntelDiagnostics(ctx, intel.QuotaStatusInput{
		DB:               s.opts.DB,
		PrincipalID:      principal,
		IGAccountID:      igID,
		ThreadsAccountID: thID,
		Usage:            deps.Usage,
		Vault:            deps.Vault,
		OEmbedReady:      s.opts.OEmbed != nil,
		BYOKEnabled:      s.opts.Config.IntelBYOK.Active(),
		Now:              s.now(),
	})
}

type intelV15HandlerSet struct {
	srv  *Server
	deps IntelV15Deps
}

// ---- intel_trend_radar_manage --------------------------------------------------------

type trendRadarView struct {
	ID                string `json:"id"`
	AccountID         string `json:"account_id"`
	Platform          string `json:"platform"`
	Kind              string `json:"kind"`
	Query             string `json:"query"`
	SearchMode        string `json:"search_mode"`
	PollIntervalHours int    `json:"poll_interval_hours"`
	Status            string `json:"status"`
	ResolvedHashtagID string `json:"resolved_hashtag_id,omitempty"`
	LastPolledAt      string `json:"last_polled_at,omitempty"`
	CreatedAt         string `json:"created_at"`
	UpdatedAt         string `json:"updated_at"`
}

func toTrendRadarView(r intel.TrendRadar) trendRadarView {
	v := trendRadarView{
		ID:                r.ID,
		AccountID:         r.AccountID,
		Platform:          r.Platform,
		Kind:              r.Kind,
		Query:             r.Query,
		SearchMode:        r.SearchMode,
		PollIntervalHours: r.PollIntervalHours,
		Status:            r.Status,
		ResolvedHashtagID: r.ResolvedHashtagID,
		CreatedAt:         r.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:         r.UpdatedAt.UTC().Format(time.RFC3339),
	}
	if !r.LastPolledAt.IsZero() {
		v.LastPolledAt = r.LastPolledAt.UTC().Format(time.RFC3339)
	}
	return v
}

type intelTrendRadarManageOutput struct {
	Action  string           `json:"action"`
	Radar   *trendRadarView  `json:"radar,omitempty"`
	Radars  []trendRadarView `json:"radars,omitempty"`
	Removed *bool            `json:"removed,omitempty"`
}

func (h *intelV15HandlerSet) handleTrendRadarManage(ctx context.Context, call Call) (Reply, error) {
	st, err := h.srv.intelStore()
	if err != nil {
		return nil, err
	}
	args, err := tools.ParseIntelTrendRadarManageArgs(call.Args)
	if err != nil {
		return nil, err
	}
	principal := h.srv.principalForDraftCall(ctx)

	switch args.Action {
	case "add":
		accountID := args.Account
		if h.srv.opts.Accounts != nil {
			if args.Platform == intel.PlatformInstagram {
				ref, err := h.srv.opts.Accounts.ResolveInstagram(ctx, principal, args.Account)
				if err != nil {
					return nil, err
				}
				acct, err := h.srv.opts.Accounts.Get(ctx, principal, ref.ID)
				if err != nil {
					return nil, err
				}
				if domain.AuthProfile(acct.AuthProfile) == domain.AuthIGLogin {
					return nil, errs.New(
						errs.CodeUnsupportedProfile,
						"Instagram hashtag trend radars are not supported on ig_login accounts",
						errs.WithDetails{"account": acct.Handle, "auth_profile": acct.AuthProfile},
						errs.WithHint("Connect an Instagram account via fb_login_page or unified auth profile."),
					)
				}
				accountID = acct.ID
			} else {
				ref, err := h.srv.opts.Accounts.ResolvePlatform(ctx, principal, accounts.PlatformThreads, args.Account)
				if err != nil {
					return nil, err
				}
				accountID = ref.ID
			}
		} else if accountID == "" {
			return nil, errs.InvalidArgument("account", "account is required when accounts registry is unavailable")
		}

		radar, err := st.AddRadar(ctx, intel.TrendRadar{
			PrincipalID:       principal,
			AccountID:         accountID,
			Platform:          args.Platform,
			Kind:              args.Kind,
			Query:             args.Query,
			SearchMode:        args.SearchMode,
			PollIntervalHours: args.PollIntervalHours,
		})
		if err != nil {
			return nil, err
		}
		if h.srv.opts.Jobs != nil {
			poller := h.newRadarPoller(st)
			_ = poller.EnqueuePoll(ctx, radar, h.srv.now())
		}
		v := toTrendRadarView(radar)
		return Result{
			Text:       fmt.Sprintf("Added %s trend radar %s (%s: %s, mode=%s, interval=%dh)", radar.Platform, radar.ID, radar.Kind, radar.Query, radar.SearchMode, radar.PollIntervalHours),
			Structured: intelTrendRadarManageOutput{Action: "add", Radar: &v},
		}, nil

	case "pause":
		radar, err := st.UpdateRadarStatus(ctx, principal, args.RadarID, intel.StatusPaused)
		if err != nil {
			return nil, err
		}
		v := toTrendRadarView(radar)
		return Result{
			Text:       fmt.Sprintf("Paused trend radar %s (%s)", radar.ID, radar.Query),
			Structured: intelTrendRadarManageOutput{Action: "pause", Radar: &v},
		}, nil

	case "resume":
		radar, err := st.UpdateRadarStatus(ctx, principal, args.RadarID, intel.StatusActive)
		if err != nil {
			return nil, err
		}
		v := toTrendRadarView(radar)
		return Result{
			Text:       fmt.Sprintf("Resumed trend radar %s (%s)", radar.ID, radar.Query),
			Structured: intelTrendRadarManageOutput{Action: "resume", Radar: &v},
		}, nil

	case "remove":
		removed, err := st.RemoveRadar(ctx, principal, args.RadarID)
		if err != nil {
			return nil, err
		}
		return Result{
			Text:       fmt.Sprintf("Removed trend radar %s (deleted=%t)", args.RadarID, removed),
			Structured: intelTrendRadarManageOutput{Action: "remove", Removed: &removed},
		}, nil

	case "list":
		items, err := st.ListRadars(ctx, intel.ListRadarsQuery{
			PrincipalID: principal,
			Platform:    args.Platform,
			Kind:        args.Kind,
			Status:      args.Status,
		})
		if err != nil {
			return nil, err
		}
		views := make([]trendRadarView, 0, len(items))
		var b strings.Builder
		_, _ = fmt.Fprintf(&b, "Trend radars (%d):", len(items))
		for _, r := range items {
			v := toTrendRadarView(r)
			views = append(views, v)
			_, _ = fmt.Fprintf(&b, "\n- id=%s platform=%s kind=%s query=%s mode=%s status=%s", v.ID, v.Platform, v.Kind, v.Query, v.SearchMode, v.Status)
		}
		return Result{
			Text:       b.String(),
			Structured: intelTrendRadarManageOutput{Action: "list", Radars: views},
		}, nil

	default:
		return nil, errs.InvalidArgument("action", "unsupported trend radar action")
	}
}

// ---- intel_trend_radar ---------------------------------------------------------------

type radarReportEntry struct {
	Radar        trendRadarView            `json:"radar"`
	Summary      *intel.RadarReportSummary `json:"summary,omitempty"`
	Refreshed    bool                      `json:"refreshed,omitempty"`
	Deferred     bool                      `json:"deferred,omitempty"`
	DeferUntil   string                    `json:"defer_until,omitempty"`
	DeferReason  string                    `json:"defer_reason,omitempty"`
	ErrorCode    string                    `json:"error_code,omitempty"`
	ErrorMessage string                    `json:"error_message,omitempty"`
}

type intelTrendRadarOutput struct {
	Radars []radarReportEntry `json:"radars"`
}

func (h *intelV15HandlerSet) newRadarPoller(st *intel.Store) *intel.TrendRadarPoller {
	guard := intel.NewQuotaGuard(h.srv.opts.DB, h.srv.opts.Breaker, h.deps.Usage, h.srv.opts.Clock, intel.QuotaGuardConfig{})
	hbs := store.NewHashtagBudgetStore(h.srv.opts.DB)
	return intel.NewTrendRadarPoller(st, &serverIntelSyncResolver{srv: h.srv}, hbs, guard, h.srv.opts.Jobs, h.srv.opts.Clock)
}

func (h *intelV15HandlerSet) handleTrendRadar(ctx context.Context, call Call) (Reply, error) {
	st, err := h.srv.intelStore()
	if err != nil {
		return nil, err
	}
	args, err := tools.ParseIntelTrendRadarArgs(call.Args)
	if err != nil {
		return nil, err
	}
	format, err := ParseFormatArg(args.Format)
	if err != nil {
		return nil, err
	}
	principal := h.srv.principalForDraftCall(ctx)

	var radars []intel.TrendRadar
	if args.RadarID != "" {
		r, err := st.GetRadar(ctx, principal, args.RadarID)
		if err != nil {
			return nil, err
		}
		radars = []intel.TrendRadar{r}
	} else {
		radars, err = st.ListRadars(ctx, intel.ListRadarsQuery{
			PrincipalID: principal,
			Status:      intel.StatusActive,
		})
		if err != nil {
			return nil, err
		}
	}

	var poller *intel.TrendRadarPoller
	if args.Refresh {
		poller = h.newRadarPoller(st)
	}

	entries := make([]radarReportEntry, 0, len(radars))
	for _, r := range radars {
		entry := radarReportEntry{
			Radar:   toTrendRadarView(r),
			Summary: r.LastSummary,
		}
		if args.Refresh && poller != nil {
			outcome, pollErr := poller.PollOne(ctx, principal, r.ID)
			if outcome.Deferred {
				entry.Deferred = true
				entry.DeferReason = outcome.DeferReason
				if !outcome.DeferUntil.IsZero() {
					entry.DeferUntil = outcome.DeferUntil.UTC().Format(time.RFC3339)
				}
			} else if pollErr != nil {
				entry.ErrorCode = outcome.ErrorCode
				entry.ErrorMessage = outcome.ErrorMessage
			} else {
				entry.Refreshed = true
				if updated, getErr := st.GetRadar(ctx, principal, r.ID); getErr == nil {
					entry.Radar = toTrendRadarView(updated)
					if len(updated.LastItems) > 0 {
						sum := intel.AnalyzeRadarItems(updated, updated.LastItems, "", args.Limit)
						entry.Summary = &sum
					} else {
						entry.Summary = updated.LastSummary
					}
				} else if outcome.Summary != nil {
					entry.Summary = outcome.Summary
				}
			}
		} else if len(r.LastItems) > 0 && args.Limit > 0 {
			sum := intel.AnalyzeRadarItems(r, r.LastItems, "", args.Limit)
			entry.Summary = &sum
		}
		entries = append(entries, entry)
	}

	var b strings.Builder
	if format == string(FormatCompact) {
		if len(entries) == 0 {
			b.WriteString("(no trend radars)")
		}
		for i, e := range entries {
			if i > 0 {
				b.WriteByte('\n')
			}
			itemCnt := 0
			if e.Summary != nil {
				itemCnt = e.Summary.ItemCount
			}
			_, _ = fmt.Fprintf(&b, "%s\t%s\t%s\titems=%d\tdeferred=%t",
				e.Radar.ID, e.Radar.Platform, e.Radar.Query, itemCnt, e.Deferred)
			if e.Summary != nil && len(e.Summary.OpeningHooks) > 0 {
				_, _ = fmt.Fprintf(&b, "\ttop_hook=%s", compactUntrusted(e.Summary.OpeningHooks[0].Untrusted.Text))
			}
		}
	} else {
		_, _ = fmt.Fprintf(&b, "Trend Radar Reports (%d):", len(entries))
		for _, e := range entries {
			_, _ = fmt.Fprintf(&b, "\n- %s (%s/%s %q)", e.Radar.ID, e.Radar.Platform, e.Radar.Kind, e.Radar.Query)
			if e.Deferred {
				_, _ = fmt.Fprintf(&b, " [deferred until %s: %s]", e.DeferUntil, e.DeferReason)
			}
			if e.Summary != nil {
				_, _ = fmt.Fprintf(&b, " items=%d hooks=%d outliers=%d", e.Summary.ItemCount, len(e.Summary.OpeningHooks), len(e.Summary.EngagementOutliers))
				for _, hk := range e.Summary.OpeningHooks {
					_, _ = fmt.Fprintf(&b, "\n  hook(%s): %s", hk.PostID, wrapUntrustedText(hk.Untrusted.Text))
				}
				if e.Summary.IGTopMediaCapNote != "" {
					_, _ = fmt.Fprintf(&b, "\n  note: %s", e.Summary.IGTopMediaCapNote)
				}
				if e.Summary.AccessTierNote != "" {
					_, _ = fmt.Fprintf(&b, "\n  note: %s", e.Summary.AccessTierNote)
				}
			}
		}
	}

	return Result{
		Text:       b.String(),
		Structured: intelTrendRadarOutput{Radars: entries},
	}, nil
}

// ---- meta_ad_library_search ----------------------------------------------------------

func (h *intelV15HandlerSet) adLibraryClient() adlibrary.Client {
	if h.deps.AdLibrary != nil {
		return h.deps.AdLibrary
	}
	return adlibrary.NewFromDoer(&http.Client{Timeout: 20 * time.Second}, h.srv.opts.Clock)
}

func (h *intelV15HandlerSet) resolveFallbackAdLibraryToken(ctx context.Context, principalID, accountArg string) (string, error) {
	if h.srv.opts.Accounts == nil {
		return "", nil
	}
	ref, err := h.srv.opts.Accounts.ResolveInstagram(ctx, principalID, accountArg)
	if err != nil {
		return "", err
	}
	acct, err := h.srv.opts.Accounts.Get(ctx, principalID, ref.ID)
	if err != nil {
		return "", err
	}
	if domain.AuthProfile(acct.AuthProfile) == domain.AuthIGLogin {
		return "", errs.New(
			errs.CodeUnsupportedProfile,
			"Meta Ad Library requires a vault token or an Instagram fb_login_page/unified account",
			errs.WithDetails{"account": acct.Handle, "auth_profile": acct.AuthProfile},
		)
	}
	var token string
	if err := h.srv.opts.Accounts.Use(ctx, principalID, ref, func(_ context.Context, tok accounts.Token) error {
		token = tok.Value
		return nil
	}); err != nil {
		return "", err
	}
	return token, nil
}

func (h *intelV15HandlerSet) handleAdLibrarySearch(ctx context.Context, call Call) (Reply, error) {
	args, err := tools.ParseMetaAdLibrarySearchArgs(call.Args)
	if err != nil {
		return nil, err
	}
	format, err := ParseFormatArg(args.Format)
	if err != nil {
		return nil, err
	}
	principal := h.srv.principalForDraftCall(ctx)

	svc := intel.NewAdLibraryService(h.adLibraryClient(), h.deps.Vault, h.resolveFallbackAdLibraryToken)
	res, err := svc.Search(ctx, principal, args.Account, adlibrary.SearchRequest{
		AdReachedCountries: args.AdReachedCountries,
		SearchTerms:        args.SearchTerms,
		SearchPageIDs:      args.SearchPageIDs,
		AdType:             args.AdType,
		AdActiveStatus:     args.AdActiveStatus,
		PublisherPlatforms: args.PublisherPlatforms,
		MediaType:          args.MediaType,
		AdDeliveryDateMin:  args.AdDeliveryDateMin,
		AdDeliveryDateMax:  args.AdDeliveryDateMax,
		Limit:              args.Limit,
		Cursor:             args.Cursor,
	})
	if err != nil {
		return nil, err
	}

	var b strings.Builder
	if format == string(FormatCompact) {
		if len(res.Ads) == 0 {
			b.WriteString("(no ads)")
		}
		for i, ad := range res.Ads {
			if i > 0 {
				b.WriteByte('\n')
			}
			_, _ = fmt.Fprintf(&b, "%s\tdays=%d(%s)\tpage=%s", ad.ID, ad.DaysActive, ad.LongevityTier, ad.Untrusted.PageName)
		}
	} else {
		_, _ = fmt.Fprintf(&b, "Meta Ad Library (%d ads):\nDisclaimer: %s", len(res.Ads), res.CoverageDisclaimer)
		for _, ad := range res.Ads {
			_, _ = fmt.Fprintf(&b, "\n- id=%s days_active=%d (%s) page=%s", ad.ID, ad.DaysActive, ad.LongevityTier, ad.Untrusted.PageName)
			if len(ad.Untrusted.AdCreativeBodies) > 0 {
				_, _ = fmt.Fprintf(&b, " body=%s", ad.Untrusted.AdCreativeBodies[0])
			}
		}
		if res.NextCursor != "" {
			_, _ = fmt.Fprintf(&b, "\nnext_cursor=%s", res.NextCursor)
		}
	}

	return Result{
		Text:       b.String(),
		Structured: res,
	}, nil
}

// ---- intel_quota_status --------------------------------------------------------------

func (s *Server) resolveDefaultIntelAccountIDs(ctx context.Context, principal, acctArg, igArg, thArg string) (igID, thID string) {
	if s.opts.Accounts == nil {
		return strings.TrimSpace(igArg), strings.TrimSpace(thArg)
	}
	igLookup := strings.TrimSpace(igArg)
	if igLookup == "" {
		igLookup = strings.TrimSpace(acctArg)
	}
	if ref, err := s.opts.Accounts.ResolveInstagram(ctx, principal, igLookup); err == nil {
		igID = ref.ID
	}
	thLookup := strings.TrimSpace(thArg)
	if thLookup == "" {
		thLookup = strings.TrimSpace(acctArg)
	}
	if ref, err := s.opts.Accounts.ResolvePlatform(ctx, principal, accounts.PlatformThreads, thLookup); err == nil {
		thID = ref.ID
	}
	return igID, thID
}

func (h *intelV15HandlerSet) handleQuotaStatus(ctx context.Context, call Call) (Reply, error) {
	args, err := tools.ParseIntelQuotaStatusArgs(call.Args)
	if err != nil {
		return nil, err
	}
	principal := h.srv.principalForDraftCall(ctx)
	igID, thID := h.srv.resolveDefaultIntelAccountIDs(ctx, principal, args.Account, args.IGAccount, args.ThreadsAccount)

	rep, err := intel.ComputeQuotaStatus(ctx, intel.QuotaStatusInput{
		DB:               h.srv.opts.DB,
		PrincipalID:      principal,
		IGAccountID:      igID,
		ThreadsAccountID: thID,
		Usage:            h.deps.Usage,
		Vault:            h.deps.Vault,
		OEmbedReady:      h.srv.opts.OEmbed != nil,
		BYOKEnabled:      h.srv.opts.Config.IntelBYOK.Active(),
		Now:              h.srv.now(),
	})
	if err != nil {
		return nil, err
	}

	text := fmt.Sprintf(
		"Intel Quota Status: ig_hashtag=%d/%d (remaining=%d, reserve_floor=%d, auto_avail=%d) ig_buc=%d%% threads_kw=%d/%d threads_profile=%d/%d watchlists=%d radars=%d ad_library_ready=%t oembed_ready=%t",
		rep.IGHashtagBudget.Used, rep.IGHashtagBudget.Limit, rep.IGHashtagBudget.Remaining, rep.IGHashtagBudget.ReserveFloor, rep.IGHashtagBudget.AutoPollBudgetAvailable,
		rep.IGBUCUsage.MaxPct,
		rep.ThreadsKeywordSearch.Used, rep.ThreadsKeywordSearch.Limit,
		rep.ThreadsProfileLookup.Used, rep.ThreadsProfileLookup.Limit,
		rep.ActiveWatchlists, rep.ActiveRadars,
		rep.AdLibraryReady, rep.OEmbedReady,
	)

	return Result{
		Text:       text,
		Structured: rep,
	}, nil
}

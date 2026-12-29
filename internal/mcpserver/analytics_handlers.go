package mcpserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/analytics"
	"github.com/salacoste/threads-instagram-mcp/internal/analytics/pdf"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
)

const (
	defaultGrowthPeriodDays = 7
	maxGrowthPeriodDays     = 90
	defaultBestTimeLookback = 90
	maxBestTimeLookback     = 365
)

// ---- analytics store / collector wiring ----------------------------------------------

func (s *Server) analyticsStore() (*analytics.Store, error) {
	if s.opts.DB == nil {
		return nil, errs.New(errs.CodeUnavailable, "analytics database is not configured")
	}
	return analytics.NewStore(s.opts.DB, s.opts.Clock, nil), nil
}

func (s *Server) analyticsCollector(st *analytics.Store) *analytics.Collector {
	return analytics.NewCollector(st, &serverAnalyticsResolver{srv: s}, s.opts.Clock, nil)
}

type serverAnalyticsResolver struct {
	srv *Server
}

func (r *serverAnalyticsResolver) ThreadsReader(ctx context.Context, principalID string, acct analytics.AccountTarget) (analytics.ThreadsReader, error) {
	if r.srv.opts.Accounts == nil || r.srv.opts.Threads == nil {
		return nil, errs.New(errs.CodeUnavailable, "threads client or accounts registry is not configured")
	}
	ref := domain.AccountRef{
		ID:         acct.AccountID,
		Platform:   accounts.PlatformThreads,
		MetaUserID: acct.MetaUserID,
		Handle:     acct.Handle,
	}
	return &boundThreadsReader{
		accounts:    r.srv.opts.Accounts,
		api:         r.srv.opts.Threads,
		principalID: principalID,
		ref:         ref,
	}, nil
}

func (r *serverAnalyticsResolver) InstagramReader(ctx context.Context, principalID string, acct analytics.AccountTarget) (analytics.InstagramReader, error) {
	if r.srv.opts.Accounts == nil {
		return nil, errs.New(errs.CodeUnavailable, "accounts registry is not configured")
	}
	client, _, err := r.srv.opts.Accounts.IGClient(ctx, domain.AccountID(acct.AccountID))
	if err != nil {
		return nil, err
	}
	return &boundInstagramReader{
		srv:         r.srv,
		principalID: principalID,
		accountID:   acct.AccountID,
		client:      client,
	}, nil
}

type boundThreadsReader struct {
	accounts    *accounts.Registry
	api         threads.ThreadsAPI
	principalID string
	ref         domain.AccountRef
}

func (b *boundThreadsReader) Me(ctx context.Context) (threads.Profile, error) {
	var out threads.Profile
	err := b.accounts.Use(ctx, b.principalID, b.ref, func(ctx context.Context, tok accounts.Token) error {
		p, err := b.api.Me(ctx, tok.Value)
		if err != nil {
			return err
		}
		out = p
		return nil
	})
	return out, err
}

func (b *boundThreadsReader) UserInsights(ctx context.Context, userID string, opts threads.UserInsightsOptions) ([]threads.InsightMetric, error) {
	var out []threads.InsightMetric
	err := b.accounts.Use(ctx, b.principalID, b.ref, func(ctx context.Context, tok accounts.Token) error {
		if !hasScope(tok.Scopes, accounts.ScopeThreadsManageInsights) {
			return errs.New(
				errs.CodeMissingScope,
				fmt.Sprintf("account @%s is missing required scope %s", b.ref.Handle, accounts.ScopeThreadsManageInsights),
				errs.WithDetails{"scope": accounts.ScopeThreadsManageInsights},
				errs.WithHint(fmt.Sprintf("Reconnect @%s with accounts_connect and grant %s.", b.ref.Handle, accounts.ScopeThreadsManageInsights)),
			)
		}
		ms, err := b.api.UserInsights(ctx, tok.Value, userID, opts)
		if err != nil {
			return err
		}
		out = ms
		return nil
	})
	return out, err
}

func (b *boundThreadsReader) ListPosts(ctx context.Context, userID string, opts threads.ListPostsOptions) (threads.PostPage, error) {
	var out threads.PostPage
	err := b.accounts.Use(ctx, b.principalID, b.ref, func(ctx context.Context, tok accounts.Token) error {
		p, err := b.api.ListPosts(ctx, tok.Value, userID, opts)
		if err != nil {
			return err
		}
		out = p
		return nil
	})
	return out, err
}

func (b *boundThreadsReader) MediaInsights(ctx context.Context, postID string, metrics []string) ([]threads.InsightMetric, error) {
	var out []threads.InsightMetric
	err := b.accounts.Use(ctx, b.principalID, b.ref, func(ctx context.Context, tok accounts.Token) error {
		ms, err := b.api.MediaInsights(ctx, tok.Value, postID, metrics)
		if err != nil {
			return err
		}
		out = ms
		return nil
	})
	return out, err
}

type boundInstagramReader struct {
	srv         *Server
	principalID string
	accountID   string
	client      instagram.Client
}

func (b *boundInstagramReader) Me(ctx context.Context) (instagram.Me, error) {
	me, err := b.client.Me(ctx)
	if err != nil {
		return instagram.Me{}, b.handleErr(ctx, err)
	}
	return me, nil
}

func (b *boundInstagramReader) ListMedia(ctx context.Context, limit int, after string) (instagram.Page[instagram.Media], error) {
	page, err := b.client.ListMedia(ctx, limit, after)
	if err != nil {
		return instagram.Page[instagram.Media]{}, b.handleErr(ctx, err)
	}
	return page, nil
}

func (b *boundInstagramReader) GetInsights(ctx context.Context, igUserID string, req instagram.InsightsRequest) (instagram.Insights, error) {
	ins, err := b.client.GetInsights(ctx, igUserID, req)
	if err != nil {
		return instagram.Insights{}, b.handleErr(ctx, err)
	}
	return ins, nil
}

func (b *boundInstagramReader) handleErr(ctx context.Context, err error) error {
	if e, ok := errs.As(err); ok && e.Code == errs.CodeReauthRequired && b.srv.opts.Accounts != nil {
		_ = b.srv.opts.Accounts.SetStatus(ctx, b.principalID, b.accountID, accounts.StatusReauthRequired)
	}
	return err
}

func (s *Server) resolveAnalyticsTarget(ctx context.Context, principal, accountArg, platformArg string) (analytics.AccountTarget, error) {
	if s.opts.Accounts == nil {
		return analytics.AccountTarget{}, errs.New(errs.CodeUnavailable, "accounts registry is not configured")
	}
	platform := strings.ToLower(strings.TrimSpace(platformArg))
	if platform != "" && platform != accounts.PlatformThreads && platform != accounts.PlatformInstagram {
		return analytics.AccountTarget{}, errs.InvalidArgument("platform", fmt.Sprintf("unsupported platform %q; allowed: threads, instagram", platformArg))
	}

	var (
		ref domain.AccountRef
		err error
	)
	switch platform {
	case accounts.PlatformThreads:
		ref, err = s.opts.Accounts.ResolvePlatform(ctx, principal, accounts.PlatformThreads, accountArg)
	case accounts.PlatformInstagram:
		ref, err = s.opts.Accounts.ResolveInstagram(ctx, principal, accountArg)
	default:
		ref, err = s.opts.Accounts.Resolve(ctx, principal, accountArg)
	}
	if err != nil {
		return analytics.AccountTarget{}, err
	}

	acct, err := s.opts.Accounts.Get(ctx, principal, ref.ID)
	if err != nil {
		return analytics.AccountTarget{}, err
	}
	return analytics.AccountTarget{
		AccountID:   acct.ID,
		Handle:      acct.Handle,
		Platform:    acct.Platform,
		MetaUserID:  acct.MetaUserID,
		AuthProfile: acct.AuthProfile,
	}, nil
}

// ---- analytics_snapshot --------------------------------------------------------------

type analyticsSnapshotArgs struct {
	Account            string `json:"account"`
	Platform           string `json:"platform"`
	IncludeRecentMedia *int   `json:"include_recent_media"`
}

type analyticsSnapshotOutput struct {
	SnapshotID     string         `json:"snapshot_id"`
	AccountID      string         `json:"account_id"`
	Account        string         `json:"account"`
	Platform       string         `json:"platform"`
	CapturedAt     string         `json:"captured_at"`
	FollowersCount int            `json:"followers_count"`
	MediaCount     int            `json:"media_count"`
	MediaSampled   int            `json:"media_sampled"`
	PeriodMetrics  map[string]int `json:"period_metrics"`
	APICallsMade   int            `json:"api_calls_made"`
}

func (s *Server) handleAnalyticsSnapshot(ctx context.Context, call Call) (Reply, error) {
	var args analyticsSnapshotArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}

	includeMedia := analytics.DefaultRecentMedia
	if args.IncludeRecentMedia != nil {
		if *args.IncludeRecentMedia < 0 || *args.IncludeRecentMedia > analytics.MaxRecentMedia {
			return nil, errs.InvalidArgument("include_recent_media", fmt.Sprintf("include_recent_media must be between 0 and %d", analytics.MaxRecentMedia))
		}
		includeMedia = *args.IncludeRecentMedia
	}

	st, err := s.analyticsStore()
	if err != nil {
		return nil, err
	}
	principal := callMetaFrom(ctx).principal
	target, err := s.resolveAnalyticsTarget(ctx, principal, args.Account, args.Platform)
	if err != nil {
		return nil, err
	}

	collector := s.analyticsCollector(st)
	snap, apiCalls, err := collector.CaptureAccount(ctx, principal, target, includeMedia)
	if err != nil {
		return nil, err
	}

	if snap.PeriodMetrics == nil {
		snap.PeriodMetrics = map[string]int{}
	}
	out := analyticsSnapshotOutput{
		SnapshotID:     snap.ID,
		AccountID:      snap.AccountID,
		Account:        target.Handle,
		Platform:       snap.Platform,
		CapturedAt:     snap.CapturedAt.UTC().Format(time.RFC3339),
		FollowersCount: snap.FollowersCount,
		MediaCount:     snap.MediaCount,
		MediaSampled:   len(snap.MediaMetrics),
		PeriodMetrics:  snap.PeriodMetrics,
		APICallsMade:   apiCalls,
	}

	text := fmt.Sprintf(
		"Captured %s analytics snapshot %s for @%s (followers=%d, media=%d, sampled=%d, api_calls_made=%d).",
		snap.Platform, snap.ID, target.Handle, snap.FollowersCount, snap.MediaCount, len(snap.MediaMetrics), apiCalls,
	)
	return Result{Text: text, Structured: out}, nil
}

// ---- analytics_growth_report ---------------------------------------------------------

type analyticsGrowthReportArgs struct {
	Account         string `json:"account"`
	Platform        string `json:"platform"`
	PeriodDays      *int   `json:"period_days"`
	Since           string `json:"since"`
	Until           string `json:"until"`
	TopN            *int   `json:"top_n"`
	IncludeMarkdown bool   `json:"include_markdown"`
	RefreshSnapshot bool   `json:"refresh_snapshot"`
}

type analyticsGrowthReportOutput struct {
	analytics.GrowthReport
	APICallsMade int `json:"api_calls_made"`
}

func (s *Server) handleAnalyticsGrowthReport(ctx context.Context, call Call) (Reply, error) {
	var args analyticsGrowthReportArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}

	periodDays := defaultGrowthPeriodDays
	if args.PeriodDays != nil {
		if *args.PeriodDays < 1 || *args.PeriodDays > maxGrowthPeriodDays {
			return nil, errs.InvalidArgument("period_days", fmt.Sprintf("period_days must be between 1 and %d", maxGrowthPeriodDays))
		}
		periodDays = *args.PeriodDays
	}

	topN := analytics.DefaultTopN
	if args.TopN != nil {
		if *args.TopN < 1 || *args.TopN > analytics.MaxTopN {
			return nil, errs.InvalidArgument("top_n", fmt.Sprintf("top_n must be between 1 and %d", analytics.MaxTopN))
		}
		topN = *args.TopN
	}

	now := s.now().UTC()
	until := now
	if strings.TrimSpace(args.Until) != "" {
		t, err := parseRFC3339Arg("until", args.Until)
		if err != nil {
			return nil, err
		}
		until = t.UTC()
	}
	since := until.Add(-time.Duration(periodDays) * 24 * time.Hour)
	if strings.TrimSpace(args.Since) != "" {
		t, err := parseRFC3339Arg("since", args.Since)
		if err != nil {
			return nil, err
		}
		since = t.UTC()
	}
	if !until.After(since) {
		return nil, errs.InvalidArgument("since", "since must be strictly before until")
	}

	st, err := s.analyticsStore()
	if err != nil {
		return nil, err
	}
	principal := callMetaFrom(ctx).principal
	target, err := s.resolveAnalyticsTarget(ctx, principal, args.Account, args.Platform)
	if err != nil {
		return nil, err
	}

	apiCalls := 0
	if args.RefreshSnapshot {
		collector := s.analyticsCollector(st)
		_, calls, capErr := collector.CaptureAccount(ctx, principal, target, analytics.DefaultRecentMedia)
		apiCalls += calls
		if capErr != nil {
			return nil, capErr
		}
	}

	span := until.Sub(since)
	prevUntil := since.Add(-time.Nanosecond)
	prevSince := since.Add(-span)

	curSnaps, err := st.ListRange(ctx, principal, target.AccountID, target.Platform, since, until)
	if err != nil {
		return nil, err
	}
	prevSnaps, err := st.ListRange(ctx, principal, target.AccountID, target.Platform, prevSince, prevUntil)
	if err != nil {
		return nil, err
	}
	if len(prevSnaps) == 0 {
		if baseline, bErr := st.LatestBefore(ctx, principal, target.AccountID, target.Platform, prevUntil); bErr == nil && baseline != nil {
			prevSnaps = []analytics.Snapshot{*baseline}
		}
	}

	report := analytics.ComputeGrowthReport(analytics.GrowthInput{
		Account:             target,
		CurrentPeriodStart:  since,
		CurrentPeriodEnd:    until,
		PreviousPeriodStart: prevSince,
		PreviousPeriodEnd:   prevUntil,
		CurrentSnapshots:    curSnaps,
		PreviousSnapshots:   prevSnaps,
		TopN:                topN,
		IncludeMarkdown:     args.IncludeMarkdown,
	})

	out := analyticsGrowthReportOutput{
		GrowthReport: report,
		APICallsMade: apiCalls,
	}

	text := report.Markdown
	if text == "" {
		text = fmt.Sprintf(
			"Growth report for @%s (%s): coverage=%s, followers=%d (%+d), views/reach=%d (%+d), engagement=%.2f%%, cadence=%.2f/wk, api_calls_made=%d.",
			report.Account, report.Platform, report.SnapshotCoverage,
			report.FollowersEnd, report.FollowersDelta,
			report.ViewsOrReachCurrent, report.ViewsOrReachDelta,
			report.OverallEngagementRate*100, report.PostingCadencePerWeek, apiCalls,
		)
	}
	return Result{Text: text, Structured: out}, nil
}

// ---- analytics_best_time -------------------------------------------------------------

type analyticsBestTimeArgs struct {
	Account                string `json:"account"`
	Platform               string `json:"platform"`
	Timezone               string `json:"timezone"`
	LookbackDays           *int   `json:"lookback_days"`
	IncludeOnlineFollowers *bool  `json:"include_online_followers"`
	TopN                   *int   `json:"top_n"`
}

type analyticsBestTimeOutput struct {
	Account  string `json:"account"`
	Platform string `json:"platform"`
	analytics.BestTimeReport
	APICallsMade int `json:"api_calls_made"`
}

func (s *Server) handleAnalyticsBestTime(ctx context.Context, call Call) (Reply, error) {
	var args analyticsBestTimeArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}

	// Validate timezone early before any DB or Meta calls.
	tz := strings.TrimSpace(args.Timezone)
	if tz == "" {
		tz = "UTC"
	}
	if _, err := time.LoadLocation(tz); err != nil {
		return nil, errs.InvalidArgument("timezone", fmt.Sprintf("invalid IANA timezone %q: %v", tz, err))
	}

	lookbackDays := defaultBestTimeLookback
	if args.LookbackDays != nil {
		if *args.LookbackDays < 7 || *args.LookbackDays > maxBestTimeLookback {
			return nil, errs.InvalidArgument("lookback_days", fmt.Sprintf("lookback_days must be between 7 and %d", maxBestTimeLookback))
		}
		lookbackDays = *args.LookbackDays
	}

	topN := analytics.DefaultTopN
	if args.TopN != nil {
		if *args.TopN < 1 || *args.TopN > analytics.MaxTopN {
			return nil, errs.InvalidArgument("top_n", fmt.Sprintf("top_n must be between 1 and %d", analytics.MaxTopN))
		}
		topN = *args.TopN
	}

	st, err := s.analyticsStore()
	if err != nil {
		return nil, err
	}
	principal := callMetaFrom(ctx).principal
	target, err := s.resolveAnalyticsTarget(ctx, principal, args.Account, args.Platform)
	if err != nil {
		return nil, err
	}

	now := s.now().UTC()
	since := now.Add(-time.Duration(lookbackDays) * 24 * time.Hour)
	snaps, err := st.ListRange(ctx, principal, target.AccountID, target.Platform, since, now)
	if err != nil {
		return nil, err
	}

	apiCalls := 0
	posts := mergeSnapshotMedia(snaps)
	if len(posts) == 0 {
		// No stored snapshots yet: capture one read-only snapshot (capped at <= 50 media, <= 4 concurrency).
		collector := s.analyticsCollector(st)
		snap, calls, capErr := collector.CaptureAccount(ctx, principal, target, analytics.MaxRecentMedia)
		apiCalls += calls
		if capErr == nil {
			posts = snap.MediaMetrics
		}
	}

	includeOnline := true
	if args.IncludeOnlineFollowers != nil {
		includeOnline = *args.IncludeOnlineFollowers
	}
	var onlineFollowers map[int]int
	if includeOnline && target.Platform == accounts.PlatformInstagram {
		of, calls := s.fetchIGOnlineFollowers(ctx, target)
		apiCalls += calls
		onlineFollowers = of
	}

	report, err := analytics.ComputeBestTimes(analytics.BestTimeInput{
		Posts:           posts,
		Timezone:        tz,
		OnlineFollowers: onlineFollowers,
		TopN:            topN,
	})
	if err != nil {
		return nil, err
	}

	out := analyticsBestTimeOutput{
		Account:        target.Handle,
		Platform:       target.Platform,
		BestTimeReport: report,
		APICallsMade:   apiCalls,
	}

	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "Best posting times for @%s (%s, tz=%s, analyzed=%d, online_followers=%t, api_calls_made=%d):",
		target.Handle, target.Platform, report.Timezone, report.TotalPostsAnalyzed, report.UsedOnlineFollowers, apiCalls)
	for i, sl := range report.Slots {
		_, _ = fmt.Fprintf(&b, "\n%d. %s %02d:00 (score=%.3f, avg_eng=%.2f%%, n=%d, confidence=%s)",
			i+1, sl.Weekday, sl.Hour, sl.Score, sl.AvgEngagementRate*100, sl.SampleSize, sl.Confidence)
	}
	if report.Note != "" {
		_, _ = fmt.Fprintf(&b, "\nnote: %s", report.Note)
	}
	return Result{Text: b.String(), Structured: out}, nil
}

// ---- analytics_media_kit -------------------------------------------------------------

var (
	mediaKitPDFCacheMu sync.Mutex
	mediaKitPDFCaches  = map[*Server]*pdf.PDFCache{}
)

// MediaKitPDFCache returns the per-server principal-scoped bounded LRU PDF cache
// backing threads-instagram-mcp://media-kit/{id}.pdf.
func (s *Server) MediaKitPDFCache() *pdf.PDFCache {
	mediaKitPDFCacheMu.Lock()
	defer mediaKitPDFCacheMu.Unlock()
	if c, ok := mediaKitPDFCaches[s]; ok && c != nil {
		return c
	}
	c := pdf.NewPDFCache(pdf.DefaultCacheMaxItems, pdf.DefaultCacheMaxBytes, pdf.DefaultCacheTTL, s.now)
	mediaKitPDFCaches[s] = c
	return c
}

func (s *Server) mediaKitExportDir() string {
	if dir := strings.TrimSpace(s.opts.Config.Analytics.MediaKitDir); dir != "" {
		return dir
	}
	if s.opts.ConfigDir != "" {
		return filepath.Join(s.opts.ConfigDir, "exports")
	}
	if s.opts.VoicesDir != "" {
		return filepath.Join(filepath.Dir(s.opts.VoicesDir), "exports")
	}
	return filepath.Join(os.TempDir(), "threads-instagram-mcp-exports")
}

func (s *Server) brandConfigDir() string {
	if dir := strings.TrimSpace(s.opts.ConfigDir); dir != "" {
		return dir
	}
	if s.opts.VoicesDir != "" {
		return filepath.Dir(s.opts.VoicesDir)
	}
	return ""
}

func (s *Server) mediaKitPDFRenderer() pdf.Renderer {
	if s.opts.PDFRenderer != nil {
		return s.opts.PDFRenderer
	}
	if strings.EqualFold(strings.TrimSpace(s.opts.Config.Analytics.PDFRenderer), "typst") {
		return pdf.NewTypstRenderer(pdf.TypstConfig{
			TypstPath: s.opts.Config.Analytics.TypstPath,
			Mode:      s.opts.Config.Mode,
		})
	}
	return pdf.NewFPDFRenderer()
}

type analyticsMediaKitBrandArgs struct {
	AccentHex        string         `json:"accent_hex,omitempty"`
	Tagline          string         `json:"tagline,omitempty"`
	ContactEmail     string         `json:"contact_email,omitempty"`
	WebsiteURL       string         `json:"website_url,omitempty"`
	LogoPath         string         `json:"logo_path,omitempty"`
	RateCard         []pdf.RateItem `json:"rate_card,omitempty"`
	PageSize         string         `json:"page_size,omitempty"`
	FontPath         string         `json:"font_path,omitempty"`
	FontOverridePath string         `json:"font_override_path,omitempty"`
}

type analyticsMediaKitArgs struct {
	CreatorName         string                      `json:"creator_name"`
	Accounts            []string                    `json:"accounts"`
	IncludeMarkdown     *bool                       `json:"include_markdown"`
	IncludeDemographics *bool                       `json:"include_demographics"`
	Format              string                      `json:"format"` // "markdown" (default) | "pdf" | "both"
	OutputPath          string                      `json:"output_path"`
	Brand               *analyticsMediaKitBrandArgs `json:"brand"`
	IncludeThumbnails   bool                        `json:"include_thumbnails"`
	IncludePDFBase64    bool                        `json:"include_pdf_base64"`
}

type analyticsMediaKitOutput struct {
	analytics.MediaKit
	APICallsMade   int    `json:"api_calls_made"`
	PDFResourceURI string `json:"pdf_resource_uri,omitempty"`
	PDFBytes       int    `json:"pdf_bytes,omitempty"`
	PDFPages       int    `json:"pdf_pages,omitempty"`
	PDFSHA256      string `json:"pdf_sha256,omitempty"`
	PDFPath        string `json:"pdf_path,omitempty"`
	PDFBase64      string `json:"pdf_base64,omitempty"`
}

func (s *Server) handleAnalyticsMediaKit(ctx context.Context, call Call) (Reply, error) {
	var args analyticsMediaKitArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}

	format := strings.ToLower(strings.TrimSpace(args.Format))
	if format == "" {
		format = "markdown"
	}
	switch format {
	case "markdown", "pdf", "both":
	default:
		return nil, errs.InvalidArgument("format", fmt.Sprintf("unsupported format %q; allowed: markdown, pdf, both", args.Format))
	}

	// NFR-29-2: hard-block local output_path and brand.logo_path/font_path/font_override_path in --mode=remote
	// BEFORE any filesystem access or Meta API calls.
	remoteMode := s.opts.Config.Mode == "remote"
	outputPath := strings.TrimSpace(args.OutputPath)
	if remoteMode {
		if outputPath != "" {
			return nil, errs.InvalidArgument("output_path", "local output paths are not allowed in remote mode")
		}
		if args.Brand != nil && strings.TrimSpace(args.Brand.LogoPath) != "" {
			return nil, errs.InvalidArgument("brand.logo_path", "local logo paths are not allowed in remote mode")
		}
		if args.Brand != nil && strings.TrimSpace(args.Brand.FontOverridePath) != "" {
			return nil, errs.InvalidArgument("brand.font_override_path", "local font override paths are not allowed in remote mode")
		}
		if args.Brand != nil && strings.TrimSpace(args.Brand.FontPath) != "" {
			return nil, errs.InvalidArgument("brand.font_path", "local font paths are not allowed in remote mode")
		}
	}

	var defaultBrand pdf.BrandOptions
	if cfgDir := s.brandConfigDir(); cfgDir != "" {
		var cfgErr error
		defaultBrand, cfgErr = pdf.LoadBrandConfig(cfgDir, remoteMode)
		if cfgErr != nil {
			return nil, cfgErr
		}
	}

	var callBrand pdf.BrandOptions
	if args.Brand != nil {
		fontOverride := strings.TrimSpace(args.Brand.FontOverridePath)
		fontAlias := strings.TrimSpace(args.Brand.FontPath)
		if fontOverride != "" && fontAlias != "" && fontOverride != fontAlias {
			return nil, errs.InvalidArgument("brand.font_override_path", "specify either font_override_path or font_path, not conflicting values")
		}
		if fontOverride == "" {
			fontOverride = fontAlias
		}
		callBrand = pdf.BrandOptions{
			AccentHex:        args.Brand.AccentHex,
			Tagline:          args.Brand.Tagline,
			ContactEmail:     args.Brand.ContactEmail,
			WebsiteURL:       args.Brand.WebsiteURL,
			LogoPath:         args.Brand.LogoPath,
			RateCard:         args.Brand.RateCard,
			PageSize:         args.Brand.PageSize,
			FontOverridePath: fontOverride,
		}
	}

	brand := pdf.MergeBrandOptions(defaultBrand, callBrand)
	if len(brand.RateCard) > pdf.MaxRateCardItems {
		return nil, errs.InvalidArgument("brand.rate_card", fmt.Sprintf("rate_card supports at most %d items", pdf.MaxRateCardItems))
	}
	if strings.TrimSpace(brand.AccentHex) != "" {
		if _, _, _, ok := pdf.ParseAccentHex(brand.AccentHex); !ok {
			return nil, errs.InvalidArgument("brand.accent_hex", "accent_hex must be a #RRGGBB hex color")
		}
	}
	if strings.TrimSpace(brand.WebsiteURL) != "" {
		if _, ok := pdf.ValidateHTTPSURL(brand.WebsiteURL); !ok {
			return nil, errs.InvalidArgument("brand.website_url", "website_url must be a valid https:// URL")
		}
	}
	if logoPath := strings.TrimSpace(brand.LogoPath); logoPath != "" {
		logoBytes, lErr := readLocalLogoJPEG(logoPath)
		if lErr != nil {
			return nil, lErr
		}
		brand.LogoJPEG = logoBytes
	}

	includeMarkdown := format == "markdown" || format == "both"
	if args.IncludeMarkdown != nil && format == "markdown" {
		includeMarkdown = *args.IncludeMarkdown
	}
	includeDemographics := true
	if args.IncludeDemographics != nil {
		includeDemographics = *args.IncludeDemographics
	}

	if s.opts.Accounts == nil {
		return nil, errs.New(errs.CodeUnavailable, "accounts registry is not configured")
	}
	st, err := s.analyticsStore()
	if err != nil {
		return nil, err
	}

	principal := callMetaFrom(ctx).principal
	targets, err := s.resolveMediaKitTargets(ctx, principal, args.Accounts)
	if err != nil {
		return nil, err
	}

	now := s.now().UTC()
	since30 := now.AddDate(0, 0, -30)
	since90 := now.AddDate(0, 0, -90)

	apiCalls := 0
	kitAccounts := make([]analytics.MediaKitAccountInput, 0, len(targets))

	for _, target := range targets {
		snaps90, sErr := st.ListRange(ctx, principal, target.AccountID, target.Platform, since90, now)
		if sErr != nil {
			return nil, sErr
		}

		var latest *analytics.Snapshot
		if len(snaps90) > 0 {
			cp := snaps90[len(snaps90)-1]
			latest = &cp
		} else {
			collector := s.analyticsCollector(st)
			snap, calls, capErr := collector.CaptureAccount(ctx, principal, target, analytics.DefaultRecentMedia)
			apiCalls += calls
			if capErr == nil {
				latest = &snap
				snaps90 = []analytics.Snapshot{snap}
			}
		}

		followers := 0
		mediaCount := 0
		if latest != nil {
			followers = latest.FollowersCount
			mediaCount = latest.MediaCount
		}

		posts90 := mergeSnapshotMedia(snaps90)
		posts30 := filterMediaSince(posts90, since30)

		var demo *analytics.Demographics
		if includeDemographics {
			d, calls := s.fetchAccountDemographics(ctx, principal, target, followers)
			apiCalls += calls
			demo = d
		}

		kitAccounts = append(kitAccounts, analytics.MediaKitAccountInput{
			Account:        target,
			FollowersCount: followers,
			MediaCount:     mediaCount,
			Demographics:   demo,
			Posts30d:       posts30,
			Posts90d:       posts90,
		})
	}

	kit := analytics.BuildMediaKit(analytics.MediaKitInput{
		CreatorName:     args.CreatorName,
		Accounts:        kitAccounts,
		GeneratedAt:     now,
		IncludeMarkdown: includeMarkdown,
	})

	out := analyticsMediaKitOutput{
		MediaKit:     kit,
		APICallsMade: apiCalls,
	}

	if format == "pdf" || format == "both" {
		var thumbs map[string][]byte
		if args.IncludeThumbnails && len(kit.TopPosts) > 0 {
			thumbURLs := make(map[string]string, len(kit.TopPosts))
			for _, p := range kit.TopPosts {
				if p.Permalink != "" {
					thumbURLs[p.ID] = p.Permalink
				}
			}
			thumbs = pdf.FetchThumbnails(ctx, kit.TopPosts, thumbURLs, nil)
		}

		var pdfBuf bytes.Buffer
		renderer := s.mediaKitPDFRenderer()
		meta, rErr := renderer.Render(ctx, pdf.RenderInput{
			Kit:        kit,
			Brand:      brand,
			Thumbnails: thumbs,
		}, &pdfBuf)
		if rErr != nil {
			return nil, rErr
		}
		pdfBytes := pdfBuf.Bytes()

		_, uri := s.MediaKitPDFCache().Put(principal, pdfBytes, meta)
		out.PDFResourceURI = uri
		out.PDFBytes = meta.Bytes
		out.PDFPages = meta.Pages
		out.PDFSHA256 = meta.SHA256

		if outputPath != "" {
			writtenPath, wErr := pdf.WriteConfinedPDF(s.mediaKitExportDir(), outputPath, pdfBytes)
			if wErr != nil {
				return nil, wErr
			}
			out.PDFPath = writtenPath
		}

		if args.IncludePDFBase64 {
			if len(pdfBytes) > pdf.MaxPDFBase64Bytes {
				return nil, errs.New(
					errs.CodeMediaInvalid,
					fmt.Sprintf("rendered PDF (%d bytes) exceeds 2 MiB inline base64 cap; fetch via %s instead", len(pdfBytes), uri),
					errs.WithDetails{"limit": pdf.MaxPDFBase64Bytes, "actual": len(pdfBytes), "pdf_resource_uri": uri},
				)
			}
			out.PDFBase64 = base64.StdEncoding.EncodeToString(pdfBytes)
		}
	}

	text := kit.Markdown
	if text == "" {
		if out.PDFResourceURI != "" {
			text = fmt.Sprintf(
				"Generated PDF Media Kit (%d page(s), %d bytes, resource=%s) across %d account(s) (%d total followers, api_calls_made=%d).",
				out.PDFPages, out.PDFBytes, out.PDFResourceURI, len(kit.Accounts), kit.TotalFollowers, apiCalls,
			)
		} else {
			text = fmt.Sprintf(
				"Built Media Kit across %d account(s) (%d total followers, %d top posts, api_calls_made=%d).",
				len(kit.Accounts), kit.TotalFollowers, len(kit.TopPosts), apiCalls,
			)
		}
	}
	return Result{Text: text, Structured: out}, nil
}

func readLocalLogoJPEG(logoPath string) ([]byte, error) {
	abs, err := filepath.Abs(logoPath)
	if err != nil {
		return nil, errs.InvalidArgument("brand.logo_path", fmt.Sprintf("invalid logo path: %v", err))
	}
	fi, err := os.Stat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, errs.New(errs.CodeNotFound, "brand logo file not found")
		}
		return nil, errs.New(errs.CodeInvalidArgument, fmt.Sprintf("unable to stat brand logo file: %v", err))
	}
	if fi.IsDir() || !fi.Mode().IsRegular() {
		return nil, errs.InvalidArgument("brand.logo_path", "brand logo path must be a regular file")
	}
	if fi.Size() > pdf.MaxLogoBytes {
		return nil, errs.InvalidArgument("brand.logo_path", fmt.Sprintf("brand logo exceeds %d byte limit", pdf.MaxLogoBytes))
	}
	// #nosec G304 -- local logo_path is hard-blocked in remote mode before reaching this helper.
	raw, err := os.ReadFile(abs)
	if err != nil {
		return nil, errs.New(errs.CodeInvalidArgument, fmt.Sprintf("unable to read brand logo file: %v", err))
	}
	return pdf.NormalizeJPEG(raw, pdf.MaxLogoDimension)
}

func (s *Server) resolveMediaKitTargets(ctx context.Context, principal string, accountArgs []string) ([]analytics.AccountTarget, error) {
	if len(accountArgs) == 0 {
		accts, err := s.opts.Accounts.List(ctx, principal)
		if err != nil {
			return nil, err
		}
		out := make([]analytics.AccountTarget, 0, len(accts))
		for _, a := range accts {
			if a.Status == accounts.StatusDisconnected {
				continue
			}
			if a.Platform != accounts.PlatformThreads && a.Platform != accounts.PlatformInstagram {
				continue
			}
			out = append(out, analytics.AccountTarget{
				AccountID:   a.ID,
				Handle:      a.Handle,
				Platform:    a.Platform,
				MetaUserID:  a.MetaUserID,
				AuthProfile: a.AuthProfile,
			})
		}
		if len(out) == 0 {
			return nil, errs.New(
				errs.CodeAccountRequired,
				"no connected accounts found",
				errs.WithHint("Connect at least one Threads or Instagram account with accounts_connect first."),
			)
		}
		return out, nil
	}

	seen := make(map[string]bool, len(accountArgs))
	out := make([]analytics.AccountTarget, 0, len(accountArgs))
	for _, raw := range accountArgs {
		t, err := s.resolveAnalyticsTarget(ctx, principal, raw, "")
		if err != nil {
			return nil, err
		}
		if seen[t.AccountID] {
			continue
		}
		seen[t.AccountID] = true
		out = append(out, t)
	}
	return out, nil
}

func (s *Server) fetchIGOnlineFollowers(ctx context.Context, target analytics.AccountTarget) (map[int]int, int) {
	if s.opts.Accounts == nil {
		return nil, 0
	}
	client, _, err := s.opts.Accounts.IGClient(ctx, domain.AccountID(target.AccountID))
	if err != nil {
		return nil, 0
	}
	ins, err := client.GetInsights(ctx, target.MetaUserID, instagram.InsightsRequest{
		Metrics: []string{"online_followers"},
		Period:  "lifetime",
	})
	if err != nil {
		return nil, 1
	}
	out := make(map[int]int)
	for _, m := range ins.Values {
		if m.Metric != "online_followers" {
			continue
		}
		for _, bv := range m.BreakdownValues {
			h, convErr := strconv.Atoi(strings.TrimSpace(bv.Key))
			if convErr == nil && h >= 0 && h <= 23 && bv.Value > 0 {
				out[h] += bv.Value
			}
		}
	}
	if len(out) == 0 {
		return nil, 1
	}
	return out, 1
}

func (s *Server) fetchAccountDemographics(
	ctx context.Context,
	principal string,
	target analytics.AccountTarget,
	followersCount int,
) (*analytics.Demographics, int) {
	if followersCount < analytics.DemographicsMinFollowers {
		return &analytics.Demographics{
			PrivacyFloorNote: "Audience demographics require at least 100 followers (Meta privacy floor).",
		}, 0
	}

	breakdowns := []string{"age", "gender", "country", "city"}
	demo := &analytics.Demographics{}
	calls := 0

	switch target.Platform {
	case accounts.PlatformInstagram:
		if s.opts.Accounts == nil {
			return nil, 0
		}
		client, _, err := s.opts.Accounts.IGClient(ctx, domain.AccountID(target.AccountID))
		if err != nil {
			return nil, 0
		}
		for _, bd := range breakdowns {
			calls++
			ins, gErr := client.GetInsights(ctx, target.MetaUserID, instagram.InsightsRequest{
				Metrics:    []string{"follower_demographics"},
				MetricType: "total_value",
				Period:     "lifetime",
				Breakdown:  bd,
				Timeframe:  "last_30_days",
			})
			if gErr != nil {
				continue
			}
			var buckets []analytics.DemographicBucket
			for _, m := range ins.Values {
				for _, bv := range m.BreakdownValues {
					key := bv.Key
					if key == "" && len(bv.Keys) > 0 {
						key = bv.Keys[bd]
					}
					if key != "" && bv.Value > 0 {
						buckets = append(buckets, analytics.DemographicBucket{Key: key, Value: bv.Value})
					}
				}
			}
			assignDemoBreakdown(demo, bd, buckets)
		}
	case accounts.PlatformThreads:
		if s.opts.Accounts == nil || s.opts.Threads == nil {
			return nil, 0
		}
		ref := domain.AccountRef{
			ID:         target.AccountID,
			Platform:   accounts.PlatformThreads,
			MetaUserID: target.MetaUserID,
			Handle:     target.Handle,
		}
		_ = s.opts.Accounts.Use(ctx, principal, ref, func(ctx context.Context, tok accounts.Token) error {
			if !hasScope(tok.Scopes, accounts.ScopeThreadsManageInsights) {
				return nil
			}
			for _, bd := range breakdowns {
				calls++
				ms, gErr := s.opts.Threads.UserInsights(ctx, tok.Value, target.MetaUserID, threads.UserInsightsOptions{
					Metrics:   []string{"follower_demographics"},
					Breakdown: bd,
				})
				if gErr != nil {
					continue
				}
				assignDemoBreakdown(demo, bd, extractThreadsDemoBuckets(ms))
			}
			return nil
		})
	}
	return demo, calls
}

func assignDemoBreakdown(demo *analytics.Demographics, breakdown string, buckets []analytics.DemographicBucket) {
	switch breakdown {
	case "age":
		demo.Age = buckets
	case "gender":
		demo.Gender = buckets
	case "country":
		demo.Country = buckets
	case "city":
		demo.City = buckets
	}
}

func extractThreadsDemoBuckets(ms []threads.InsightMetric) []analytics.DemographicBucket {
	var out []analytics.DemographicBucket
	for _, m := range ms {
		if m.TotalValue == nil {
			continue
		}
		rawMap, ok := m.TotalValue.Value.(map[string]any)
		if !ok {
			continue
		}
		for k, v := range rawMap {
			switch n := v.(type) {
			case float64:
				if n > 0 {
					out = append(out, analytics.DemographicBucket{Key: k, Value: int(n)})
				}
			case int:
				if n > 0 {
					out = append(out, analytics.DemographicBucket{Key: k, Value: n})
				}
			}
		}
	}
	return out
}

func mergeSnapshotMedia(snaps []analytics.Snapshot) []analytics.MediaMetric {
	if len(snaps) == 0 {
		return nil
	}
	byID := make(map[string]analytics.MediaMetric)
	order := make([]string, 0)
	for _, snap := range snaps {
		for _, m := range snap.MediaMetrics {
			if m.ID == "" {
				continue
			}
			if m.Platform == "" {
				m.Platform = snap.Platform
			}
			if _, exists := byID[m.ID]; !exists {
				order = append(order, m.ID)
			}
			// Later snapshots overwrite earlier ones with fresher metrics.
			byID[m.ID] = m
		}
	}
	out := make([]analytics.MediaMetric, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	return out
}

func filterMediaSince(posts []analytics.MediaMetric, since time.Time) []analytics.MediaMetric {
	if len(posts) == 0 {
		return nil
	}
	out := make([]analytics.MediaMetric, 0, len(posts))
	for _, p := range posts {
		if p.Timestamp.IsZero() || !p.Timestamp.Before(since) {
			out = append(out, p)
		}
	}
	return out
}

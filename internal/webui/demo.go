package webui

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/analytics"
	"github.com/salacoste/threads-instagram-mcp/internal/analytics/pdf"
	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/drafts"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const (
	demoAccountThreads = "acc_demo_threads"
	demoAccountIG      = "acc_demo_ig"
)

// ValidateDemoMode enforces that zero-credential Web Studio --demo mode is
// never permitted in --mode=remote.
func ValidateDemoMode(mode string, demo bool) error {
	if !demo {
		return nil
	}
	if strings.EqualFold(strings.TrimSpace(mode), "remote") {
		return errs.New(
			errs.CodePolicyViolation,
			"Web Studio --demo mode is forbidden in --mode=remote; run with --mode=daemon --enable-web-ui --demo",
		)
	}
	return nil
}

type demoIDGen struct {
	seq atomic.Int64
}

func (g *demoIDGen) New(prefix string) string {
	n := g.seq.Add(1)
	if prefix == "" {
		prefix = "demo"
	}
	return fmt.Sprintf("%s_%06d", prefix, n)
}

type demoQuotaReleaser struct {
	ledger *quota.Ledger
}

func (r demoQuotaReleaser) Release(ctx context.Context, opID string) error {
	if r.ledger == nil {
		return nil
	}
	return r.ledger.ApplyPhase(ctx, opID, domain.CANCELLED)
}

// NewDemoDeps builds a self-contained, zero-credential Web Studio dependency
// bundle backed purely by in-memory storage and deterministic fixture data.
// It makes zero Meta API calls, requires zero vault tokens, and writes nothing
// to disk while preserving every Studio security invariant (Cookie + CSRF,
// Bearer 403 on approvals/GDPR, pure-Go PDF Media Kit rendering, and live SSE).
func NewDemoDeps(clk clock.Clock) (Deps, error) {
	if clk == nil {
		clk = clock.Real{}
	}
	ctx := context.Background()

	var randSuffix [8]byte
	if _, err := rand.Read(randSuffix[:]); err != nil {
		return Deps{}, fmt.Errorf("webui demo: random id: %w", err)
	}
	dsn := fmt.Sprintf("file:timcp_demo_%s?mode=memory&cache=shared", hex.EncodeToString(randSuffix[:]))
	db, err := store.Open(ctx, dsn, store.WithClock(clk))
	if err != nil {
		return Deps{}, fmt.Errorf("webui demo: open in-memory db: %w", err)
	}
	if err := store.Migrate(ctx, db); err != nil {
		_ = db.Close()
		return Deps{}, fmt.Errorf("webui demo: migrate in-memory db: %w", err)
	}

	idg := &demoIDGen{}
	reg := obs.NewSecretRegistry()
	auditLog := audit.NewLog(db, audit.WithClock(clk), audit.WithRegistry(reg))
	ledger := quota.NewLedger(db, clk, idg, nil)
	opsSvc := ops.New(db, clk, idg, demoQuotaReleaser{ledger: ledger})
	draftStore := drafts.NewStore(db, drafts.WithClock(clk), drafts.WithIDGen(idg))
	analyticsSt := analytics.NewStore(db, clk, idg)
	sched := jobs.New(db, clk, idg, jobs.DefaultConfig())
	// Register no-op handlers so approvals/schedules/snapshots never touch Meta.
	sched.Register(jobs.KindExecuteApproved, func(context.Context, jobs.Record) jobs.Result { return jobs.Done() })
	sched.Register(jobs.KindPublishScheduled, func(context.Context, jobs.Record) jobs.Result { return jobs.Done() })
	sched.Register(jobs.Kind(analytics.JobKindAnalyticsSnapshot), func(context.Context, jobs.Record) jobs.Result { return jobs.Done() })

	grantKey := make([]byte, 32)
	if _, err := rand.Read(grantKey); err != nil {
		_ = db.Close()
		return Deps{}, fmt.Errorf("webui demo: grant key: %w", err)
	}
	codec := confirm.NewStateCodec(grantKey)
	decider := &confirm.StudioDecider{
		DB:         db,
		Ops:        opsSvc,
		Jobs:       sched,
		Audit:      auditLog,
		Clock:      clk,
		GrantCodec: &codec,
	}

	csrfKey := make([]byte, 32)
	if _, err := rand.Read(csrfKey); err != nil {
		_ = db.Close()
		return Deps{}, fmt.Errorf("webui demo: csrf key: %w", err)
	}
	bearerRaw, err := randomStudioToken()
	if err != nil {
		_ = db.Close()
		return Deps{}, fmt.Errorf("webui demo: bearer token: %w", err)
	}
	reg.Register(bearerRaw)
	bearerBytes := []byte(bearerRaw)

	sse := NewSSEBroker(clk)
	authStore := NewDaemonAuthStore(clk, reg, nil)
	memHost := media.NewMemHost("https://media.example.test", clk)
	prober := media.NewProber(nil, clk)
	stager := media.NewStager(db, memHost, prober, nil, clk, &demoIDGen{})

	if err := seedDemoFixtures(ctx, db, opsSvc, draftStore, analyticsSt, stager, clk); err != nil {
		_ = db.Close()
		return Deps{}, fmt.Errorf("webui demo: seed fixtures: %w", err)
	}

	fpdfRenderer := pdf.NewFPDFRenderer()
	pdfRenderer := PDFMediaKitRendererFunc(func(rctx context.Context, kit analytics.MediaKit) ([]byte, error) {
		if strings.TrimSpace(kit.CreatorName) == "" {
			kit.CreatorName = "EXAMPLE_STUDIO"
		}
		var buf bytes.Buffer
		_, rErr := fpdfRenderer.Render(rctx, pdf.RenderInput{
			Kit: kit,
			Brand: pdf.BrandOptions{
				AccentHex:    "#1F2126",
				Tagline:      "Creator Operations & Audience Media Kit (Demo Mode)",
				ContactEmail: "example_partnerships@example.test",
				WebsiteURL:   "https://example.test/creator",
				PageSize:     "A4",
				RateCard: []pdf.RateItem{
					{Deliverable: "Instagram Reel + First Comment", Price: "$1,800", Notes: "30-day usage rights"},
					{Deliverable: "Threads Launch Thread (3-5 posts)", Price: "$950", Notes: "Includes link CTA"},
				},
			},
		}, &buf)
		if rErr != nil {
			return nil, rErr
		}
		return buf.Bytes(), nil
	})

	return Deps{
		Enabled:        true,
		Mode:           "daemon",
		DaemonBearer:   func() []byte { return bearerBytes },
		DB:             db,
		Ops:            opsSvc,
		Drafts:         draftStore,
		Analytics:      analyticsSt,
		Stager:         stager,
		MediaHost:      memHost,
		Jobs:           sched,
		StudioDecider:  decider,
		Audit:          auditLog,
		CSRFKey:        csrfKey,
		Clock:          clk,
		Secrets:        reg,
		SSE:            sse,
		PDFRenderer:    pdfRenderer,
		AuthStore:      authStore,
		CRMFlows:       newDemoFlowService(clk),
		CRMLeads:       newDemoLeadService(clk),
		EnableIGDM:     true,
		EnableIGAutoDM: true,
		Features: map[string]bool{
			"demo_mode": true,
		},
	}, nil
}

func demoJPEGData(r, g, b uint8) (string, error) {
	const side = 400
	img := image.NewRGBA(image.Rect(0, 0, side, side))
	c := color.RGBA{R: r, G: g, B: b, A: 255}
	for y := 0; y < side; y++ {
		for x := 0; x < side; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

func seedDemoFixtures(
	ctx context.Context,
	db *store.DB,
	opsSvc *ops.Service,
	draftStore *drafts.Store,
	analyticsSt *analytics.Store,
	stager *media.Stager,
	clk clock.Clock,
) error {
	now := clk.Now().UTC()

	// 1. Seed 2 demo accounts (Threads + Instagram fb_login_page).
	if _, err := db.SQL().ExecContext(ctx, `
		INSERT INTO accounts (id, principal_id, platform, meta_user_id, handle, auth_profile, is_default, status)
		VALUES
			(?, ?, 'threads', 'meta_demo_threads_01', 'example_studio', 'threads', 1, 'active'),
			(?, ?, 'instagram', 'meta_demo_ig_01', 'example_studio_ig', 'fb_login_page', 1, 'active')
	`, demoAccountThreads, localPrincipalID, demoAccountIG, localPrincipalID); err != nil {
		return fmt.Errorf("seed accounts: %w", err)
	}

	// 2. Seed 3 pending PREPARED operations for Approvals (also appear on Calendar):
	//    (a) Threads chain, (b) IG Reel w/ first comment, (c) IG comment reply.
	shareToFeed := true
	pendingInputs := []ops.PrepareInput{
		{
			Principal: localPrincipalID,
			AccountID: demoAccountThreads,
			Intent: domain.ChainIntent{
				Account: demoAccountThreads,
				Links: []domain.PostIntent{
					{Text: "1/3 Shipping Web Studio v1.7.0 today: zero-credential --demo mode + dark theme."},
					{Text: "2/3 Every approval card still enforces SHA-256 payload digests and human-only confirmation."},
					{Text: "3/3 Try it locally with zero Meta tokens and download a real pure-Go PDF Media Kit."},
				},
			},
			Preview: "Threads chain (example_studio): 1/3 Shipping Web Studio v1.7.0 today...",
			Actor:   ops.HumanActor(localPrincipalID),
		},
		{
			Principal: localPrincipalID,
			AccountID: demoAccountIG,
			Intent: domain.IGPostIntent{
				IGKind:       domain.IGKindReel,
				Account:      demoAccountIG,
				Caption:      "Behind the scenes: automating our weekly creator workflow safely with human-in-the-loop approvals.",
				FirstComment: "Comment GUIDE below and we will DM you the full checklist!",
				ShareToFeed:  &shareToFeed,
				Items: []domain.MediaRef{
					{Kind: domain.MediaKindVideo, URL: "https://media.example.test/demo/reel-studio-tour.mp4"},
				},
			},
			Preview: "Instagram Reel (example_studio_ig): Behind the scenes: automating our weekly creator workflow...",
			Actor:   ops.HumanActor(localPrincipalID),
		},
		{
			Principal: localPrincipalID,
			AccountID: demoAccountIG,
			Intent: domain.IGCommentReply{
				AccountID: domain.AccountID(demoAccountIG),
				CommentID: "demo_comment_9001",
				Text:      "Thanks for asking! We just sent the workflow guide straight to your DMs.",
			},
			Preview: "Instagram comment reply (example_studio_ig) to demo_comment_9001: Thanks for asking!",
			Actor:   ops.HumanActor(localPrincipalID),
		},
	}
	for _, in := range pendingInputs {
		if _, err := opsSvc.Prepare(ctx, in); err != nil {
			return fmt.Errorf("seed pending op (%s): %w", in.Intent.Kind(), err)
		}
	}

	slide1B64, err := demoJPEGData(0xff, 0xdd, 0x2d)
	if err != nil {
		return fmt.Errorf("encode demo slide 1: %w", err)
	}
	slide2B64, err := demoJPEGData(0x1f, 0x21, 0x26)
	if err != nil {
		return fmt.Errorf("encode demo slide 2: %w", err)
	}
	slide1, err := stager.StageBase64(ctx, localPrincipalID, slide1B64, "image/jpeg")
	if err != nil {
		return fmt.Errorf("stage demo slide 1: %w", err)
	}
	slide2, err := stager.StageBase64(ctx, localPrincipalID, slide2B64, "image/jpeg")
	if err != nil {
		return fmt.Errorf("stage demo slide 2: %w", err)
	}

	// 3. Seed 4 realistic drafts (3 scheduled across optimal slots -> 6 total Calendar items with the 3 ops; 1 unscheduled).
	demoDrafts := []drafts.Draft{
		{
			PrincipalID:      localPrincipalID,
			Platform:         drafts.PlatformThreads,
			Account:          demoAccountThreads,
			Status:           drafts.StatusReady,
			Title:            "Weekly Creator Metrics Breakdown",
			Payload:          json.RawMessage(`{"text":"Three engagement signals we tracked over the last 30 days: saves per view, reply depth, and optimal Tuesday 14:00 UTC slots."}`),
			Tags:             []string{"analytics", "threads"},
			Notes:            "Pair with PDF Media Kit export link.",
			TargetScheduleAt: now.Add(26 * time.Hour).Truncate(time.Hour).Format(time.RFC3339),
		},
		{
			PrincipalID:      localPrincipalID,
			Platform:         drafts.PlatformInstagram,
			Account:          demoAccountIG,
			Status:           drafts.StatusReady,
			Title:            "Reel: 60-Second Lighting Setup",
			Payload:          json.RawMessage(`{"kind":"reel","caption":"Minimal two-light desk setup for crisp vertical video without a studio budget.","first_comment":"Drop QUIZ to get our gear picker DM flow!","media":[{"kind":"video","url":"https://media.example.test/demo/lighting-setup.mp4"}]}`),
			Tags:             []string{"reels", "production"},
			Notes:            "Attach Interactive Quiz DM flow before publishing.",
			TargetScheduleAt: now.Add(52 * time.Hour).Truncate(time.Hour).Format(time.RFC3339),
		},
		{
			PrincipalID:      localPrincipalID,
			Platform:         drafts.PlatformThreads,
			Account:          demoAccountThreads,
			Status:           drafts.StatusIdea,
			Title:            "Community Q&A Prompt",
			Payload:          json.RawMessage(`{"text":"What is the single most repetitive part of your publishing workflow right now? Drop it below and we will share a template."}`),
			Tags:             []string{"community", "engagement"},
			Notes:            "Best scheduled ahead of weekend AMA.",
			TargetScheduleAt: now.Add(76 * time.Hour).Truncate(time.Hour).Format(time.RFC3339),
		},
		{
			PrincipalID: localPrincipalID,
			Platform:    drafts.PlatformInstagram,
			Account:     demoAccountIG,
			Status:      drafts.StatusIdea,
			Title:       "Carousel: 5 DM Flow Compliance Rules",
			Payload:     json.RawMessage(fmt.Sprintf(`{"kind":"carousel","caption":"Five rules for compliant Instagram DM automations: 24h windows, honest follow-gates, explicit email consent, hourly caps, and human handoff.","media":[{"kind":"image","staged_id":%q},{"kind":"image","staged_id":%q}]}`, slide1.ID, slide2.ID)),
			Tags:        []string{"crm", "carousel"},
			Notes:       "Unscheduled backlog idea ready to drag onto Calendar.",
		},
	}
	for _, d := range demoDrafts {
		if _, err := draftStore.Save(ctx, d); err != nil {
			return fmt.Errorf("seed draft %q: %w", d.Title, err)
		}
	}

	// 4. Seed 30-day Analytics series (+ previous-period baseline) for both demo accounts.
	if err := seedDemoAnalytics(ctx, analyticsSt, now); err != nil {
		return fmt.Errorf("seed analytics: %w", err)
	}

	return nil
}

func seedDemoAnalytics(ctx context.Context, st *analytics.Store, now time.Time) error {
	// Previous period baseline (35 days ago) for growth delta calculations.
	prevTime := now.Add(-35 * 24 * time.Hour).Truncate(time.Hour)
	if err := st.Insert(ctx, analytics.Snapshot{
		PrincipalID:    localPrincipalID,
		AccountID:      demoAccountThreads,
		Platform:       analytics.PlatformThreads,
		CapturedAt:     prevTime,
		FollowersCount: 11200,
		MediaCount:     140,
		PeriodMetrics: map[string]int{
			"views":              68400,
			"total_interactions": 4120,
		},
	}); err != nil {
		return err
	}
	if err := st.Insert(ctx, analytics.Snapshot{
		PrincipalID:    localPrincipalID,
		AccountID:      demoAccountIG,
		Platform:       analytics.PlatformInstagram,
		CapturedAt:     prevTime,
		FollowersCount: 24800,
		MediaCount:     185,
		PeriodMetrics: map[string]int{
			"reach":              142000,
			"views":              195000,
			"total_interactions": 9850,
		},
	}); err != nil {
		return err
	}

	// 30-day daily series across Threads & Instagram with realistic MediaMetrics
	// spread over weekdays and hours so the 7x24 best-time heatmap is populated.
	// Also attach accumulated 30-day MediaMetrics onto the latest snapshot (dayOffset == 0)
	// so ComputeGrowthReport computes realistic non-zero posting cadence and top posts.
	optimalHours := []int{9, 12, 14, 17, 19, 20}
	var allThreadsMedia []analytics.MediaMetric
	var allIGMedia []analytics.MediaMetric
	for dayOffset := 29; dayOffset >= 0; dayOffset-- {
		dayIdx := 29 - dayOffset
		captured := now.Add(-time.Duration(dayOffset) * 24 * time.Hour).Truncate(time.Hour)
		hour := optimalHours[dayIdx%len(optimalHours)]
		postTime := time.Date(captured.Year(), captured.Month(), captured.Day(), hour, 0, 0, 0, time.UTC)

		threadsFollowers := 11400 + dayIdx*55 + (dayIdx%4)*12
		threadsViews := 2800 + dayIdx*110 + (dayIdx%5)*340
		threadsInter := 190 + dayIdx*9 + (dayIdx%3)*25

		var threadsMedia []analytics.MediaMetric
		if dayIdx%2 == 0 {
			m := analytics.MediaMetric{
				ID:        fmt.Sprintf("demo_th_post_%02d", dayIdx+1),
				Platform:  analytics.PlatformThreads,
				MediaType: "TEXT_POST",
				Caption:   fmt.Sprintf("Threads insight #%d: consistent publishing cadence & reply depth.", dayIdx+1),
				Permalink: fmt.Sprintf("https://example.test/threads/demo-%02d", dayIdx+1),
				Timestamp: postTime,
				Views:     threadsViews,
				Likes:     140 + dayIdx*6,
				Replies:   28 + (dayIdx%7)*4,
				Reposts:   19 + (dayIdx%5)*3,
				Quotes:    7 + (dayIdx % 4),
			}
			threadsMedia = []analytics.MediaMetric{m}
			allThreadsMedia = append(allThreadsMedia, m)
		}
		if dayOffset == 0 {
			threadsMedia = allThreadsMedia
		}

		if err := st.Insert(ctx, analytics.Snapshot{
			PrincipalID:    localPrincipalID,
			AccountID:      demoAccountThreads,
			Platform:       analytics.PlatformThreads,
			CapturedAt:     captured,
			FollowersCount: threadsFollowers,
			MediaCount:     145 + dayIdx/2,
			PeriodMetrics: map[string]int{
				"views":              threadsViews,
				"total_interactions": threadsInter,
			},
			MediaMetrics: threadsMedia,
		}); err != nil {
			return err
		}

		igFollowers := 25100 + dayIdx*120 + (dayIdx%3)*35
		igReach := 5400 + dayIdx*240 + (dayIdx%4)*620
		igViews := igReach + 2100 + dayIdx*90
		igInter := 410 + dayIdx*18 + (dayIdx%5)*45

		var igMedia []analytics.MediaMetric
		if dayIdx%3 == 0 {
			m := analytics.MediaMetric{
				ID:        fmt.Sprintf("demo_ig_reel_%02d", dayIdx+1),
				Platform:  analytics.PlatformInstagram,
				MediaType: "REELS",
				Caption:   fmt.Sprintf("Demo Reel #%d: creator workflow teardown & audience retention.", dayIdx+1),
				Permalink: fmt.Sprintf("https://example.test/ig/reel-%02d", dayIdx+1),
				Timestamp: postTime,
				Reach:     igReach,
				Views:     igViews,
				Likes:     320 + dayIdx*12,
				Comments:  42 + (dayIdx%6)*5,
				Shares:    38 + (dayIdx%4)*6,
				Saved:     95 + dayIdx*3,
			}
			igMedia = []analytics.MediaMetric{m}
			allIGMedia = append(allIGMedia, m)
		}
		if dayOffset == 0 {
			igMedia = allIGMedia
		}

		if err := st.Insert(ctx, analytics.Snapshot{
			PrincipalID:    localPrincipalID,
			AccountID:      demoAccountIG,
			Platform:       analytics.PlatformInstagram,
			CapturedAt:     captured,
			FollowersCount: igFollowers,
			MediaCount:     190 + dayIdx/3,
			PeriodMetrics: map[string]int{
				"reach":              igReach,
				"views":              igViews,
				"total_interactions": igInter,
			},
			MediaMetrics: igMedia,
		}); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// In-memory Demo CRMFlowService (3 compliant flow templates)
// ---------------------------------------------------------------------------

type demoFlowService struct {
	mu       sync.Mutex
	clk      clock.Clock
	seq      int
	flows    map[string]CRMFlow
	order    []string
	sessions map[string][]CRMFlowSession
}

func newDemoFlowService(clk clock.Clock) *demoFlowService {
	now := clk.Now().UTC()
	ts := now.Format(time.RFC3339)

	svc := &demoFlowService{
		clk:      clk,
		flows:    make(map[string]CRMFlow),
		sessions: make(map[string][]CRMFlowSession),
	}

	seeded := []CRMFlow{
		{
			ID:             "flw_demo_lead_magnet",
			PrincipalID:    localPrincipalID,
			AccountID:      demoAccountIG,
			Name:           "Lead Magnet",
			TriggerKind:    "comment_keyword",
			TriggerConfig:  json.RawMessage(`{"media_id":"*","match_mode":"word","keywords":["GUIDE","LINK"]}`),
			Enabled:        true,
			HourlyCap:      200,
			CurrentVersion: 1,
			EntryNodeID:    "n_entry",
			DAG: json.RawMessage(`{"nodes":[
				{"id":"n_entry","type":"send","text":"Thanks for commenting! Reply here to unlock the free guide.","next_node_id":"n_follow_check"},
				{"id":"n_follow_check","type":"quick_reply_wait","text":"Follow our page so you don't miss future drops, then tap below to continue.","max_retries":2,"buttons":[{"title":"I Followed!","payload":"tim_qr:followed","next_node_id":"n_email"},{"title":"Just the Guide","payload":"tim_qr:skip_follow","next_node_id":"n_email"}],"fallback_node_id":"n_email"},
				{"id":"n_email","type":"capture_email","prompt":"What email address should we send the guide to?","consent_notice":"By sharing your email, you consent to receive the requested guide and occasional updates. Reply STOP to opt out anytime.","save_var":"lead_email","max_retries":2,"next_node_id":"n_tag_lead","fallback_node_id":"n_deliver_asset"},
				{"id":"n_tag_lead","type":"tag","action":"add","tags":["lead_magnet","email_captured"],"next_node_id":"n_deliver_asset"},
				{"id":"n_deliver_asset","type":"send","text":"You're all set! Download your guide here: https://example.test/guide","next_node_id":"n_webhook_n8n"},
				{"id":"n_webhook_n8n","type":"webhook_emit","url":"https://n8n.example.test/webhook/lead-magnet","preset":"n8n","custom_fields":{"template":"lead_magnet"}}
			]}`),
			StatsStarted:   142,
			StatsCompleted: 118,
			CreatedAt:      ts,
			UpdatedAt:      ts,
		},
		{
			ID:             "flw_demo_interactive_quiz",
			PrincipalID:    localPrincipalID,
			AccountID:      demoAccountIG,
			Name:           "Interactive Quiz",
			TriggerKind:    "comment_keyword",
			TriggerConfig:  json.RawMessage(`{"media_id":"*","match_mode":"word","keywords":["QUIZ"]}`),
			Enabled:        true,
			HourlyCap:      200,
			CurrentVersion: 1,
			EntryNodeID:    "n_entry",
			DAG: json.RawMessage(`{"nodes":[
				{"id":"n_entry","type":"send","text":"Ready for the 1-question creator quiz? Reply here to start!","next_node_id":"n_quiz_q1"},
				{"id":"n_quiz_q1","type":"quick_reply_wait","text":"What is your #1 goal for Instagram this quarter?","max_retries":2,"buttons":[{"title":"Growth & Reach","payload":"tim_qr:quiz_growth","next_node_id":"n_tag_growth"},{"title":"Monetization","payload":"tim_qr:quiz_revenue","next_node_id":"n_tag_revenue"},{"title":"Automation","payload":"tim_qr:quiz_auto","next_node_id":"n_tag_auto"}],"fallback_node_id":"n_send_result"},
				{"id":"n_tag_growth","type":"tag","action":"add","tags":["quiz_completed","goal_growth"],"next_node_id":"n_send_result"},
				{"id":"n_tag_revenue","type":"tag","action":"add","tags":["quiz_completed","goal_monetization"],"next_node_id":"n_send_result"},
				{"id":"n_tag_auto","type":"tag","action":"add","tags":["quiz_completed","goal_automation"],"next_node_id":"n_send_result"},
				{"id":"n_send_result","type":"send","text":"Thanks for taking the quiz! We've matched your goal and sent your tailored playbook.","next_node_id":"n_webhook_hubspot"},
				{"id":"n_webhook_hubspot","type":"webhook_emit","url":"https://hooks.example.test/hubspot/interactive-quiz","preset":"hubspot","custom_fields":{"template":"interactive_quiz"}}
			]}`),
			StatsStarted:   89,
			StatsCompleted: 74,
			CreatedAt:      ts,
			UpdatedAt:      ts,
		},
		{
			ID:             "flw_demo_vip_support",
			PrincipalID:    localPrincipalID,
			AccountID:      demoAccountIG,
			Name:           "VIP Support / High-Ticket Intake",
			TriggerKind:    "comment_keyword",
			TriggerConfig:  json.RawMessage(`{"media_id":"*","match_mode":"word","keywords":["VIP","APPLY"]}`),
			Enabled:        false,
			HourlyCap:      100,
			CurrentVersion: 1,
			EntryNodeID:    "n_entry",
			DAG: json.RawMessage(`{"nodes":[
				{"id":"n_entry","type":"send","text":"Thanks for reaching out about our VIP program! Reply here to answer one quick question.","next_node_id":"n_qualify"},
				{"id":"n_qualify","type":"quick_reply_wait","text":"When are you looking to get started?","max_retries":2,"buttons":[{"title":"Ready Now","payload":"tim_qr:vip_ready","next_node_id":"n_tag_vip"},{"title":"Next 30 Days","payload":"tim_qr:vip_30d","next_node_id":"n_tag_nurture"}],"fallback_node_id":"n_handoff"},
				{"id":"n_tag_vip","type":"tag","action":"add","tags":["vip_intake","high_intent"],"next_node_id":"n_handoff"},
				{"id":"n_tag_nurture","type":"tag","action":"add","tags":["vip_intake","timeline_30d"],"next_node_id":"n_handoff"},
				{"id":"n_handoff","type":"handoff_human","reason":"vip_high_ticket_intake","message":"Thanks! Your conversation has been routed to our team in Studio Inbox."}
			]}`),
			StatsStarted:   24,
			StatsCompleted: 21,
			CreatedAt:      ts,
			UpdatedAt:      ts,
		},
	}

	for _, fl := range seeded {
		svc.flows[fl.ID] = fl
		svc.order = append(svc.order, fl.ID)
	}

	svc.sessions["flw_demo_lead_magnet"] = []CRMFlowSession{
		{
			ID:              "sess_demo_001",
			FlowID:          "flw_demo_lead_magnet",
			FlowVersion:     1,
			ContactID:       "cnt_demo_001",
			ContactHandle:   untrustedEnvelope{Text: "EXAMPLE_LEAD_01", Untrusted: true, Source: "meta"},
			MaskedEmail:     "e***@example.test",
			CurrentNodeID:   "n_deliver_asset",
			Status:          "completed",
			WindowExpiresAt: now.Add(18 * time.Hour).Format(time.RFC3339),
			LastInboundAt:   now.Add(-6 * time.Hour).Format(time.RFC3339),
			UpdatedAt:       now.Add(-6 * time.Hour).Format(time.RFC3339),
		},
		{
			ID:              "sess_demo_002",
			FlowID:          "flw_demo_lead_magnet",
			FlowVersion:     1,
			ContactID:       "cnt_demo_002",
			ContactHandle:   untrustedEnvelope{Text: "EXAMPLE_LEAD_02", Untrusted: true, Source: "meta"},
			CurrentNodeID:   "n_email",
			Status:          "waiting_reply",
			WindowExpiresAt: now.Add(22 * time.Hour).Format(time.RFC3339),
			LastInboundAt:   now.Add(-2 * time.Hour).Format(time.RFC3339),
			UpdatedAt:       now.Add(-2 * time.Hour).Format(time.RFC3339),
		},
	}

	return svc
}

func (s *demoFlowService) ListFlows(_ context.Context, principalID string) ([]CRMFlow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]CRMFlow, 0, len(s.order))
	for _, id := range s.order {
		fl, ok := s.flows[id]
		if ok && fl.PrincipalID == principalID {
			out = append(out, fl)
		}
	}
	return out, nil
}

func (s *demoFlowService) GetFlow(_ context.Context, principalID, flowID string) (CRMFlow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fl, ok := s.flows[flowID]
	if !ok || fl.PrincipalID != principalID {
		return CRMFlow{}, errs.New(errs.CodeNotFound, "flow not found")
	}
	return fl, nil
}

func (s *demoFlowService) CreateFlow(_ context.Context, principalID string, in CRMFlowUpsert) (CRMFlow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	id := fmt.Sprintf("flw_demo_custom_%03d", s.seq)
	ts := s.clk.Now().UTC().Format(time.RFC3339)
	fl := CRMFlow{
		ID:             id,
		PrincipalID:    principalID,
		AccountID:      in.AccountID,
		Name:           in.Name,
		TriggerKind:    in.TriggerKind,
		TriggerConfig:  in.TriggerConfig,
		Enabled:        false,
		HourlyCap:      in.HourlyCap,
		CurrentVersion: 1,
		EntryNodeID:    in.EntryNodeID,
		PendingOpID:    in.PendingOpID,
		DAG:            in.DAG,
		CreatedAt:      ts,
		UpdatedAt:      ts,
	}
	s.flows[id] = fl
	s.order = append(s.order, id)
	return fl, nil
}

func (s *demoFlowService) UpdateFlow(_ context.Context, principalID, flowID string, in CRMFlowUpsert) (CRMFlow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fl, ok := s.flows[flowID]
	if !ok || fl.PrincipalID != principalID {
		return CRMFlow{}, errs.New(errs.CodeNotFound, "flow not found")
	}
	fl.AccountID = in.AccountID
	fl.Name = in.Name
	fl.TriggerKind = in.TriggerKind
	fl.TriggerConfig = in.TriggerConfig
	fl.HourlyCap = in.HourlyCap
	fl.EntryNodeID = in.EntryNodeID
	fl.PendingOpID = in.PendingOpID
	fl.DAG = in.DAG
	fl.CurrentVersion++
	fl.UpdatedAt = s.clk.Now().UTC().Format(time.RFC3339)
	s.flows[flowID] = fl
	return fl, nil
}

func (s *demoFlowService) DeleteFlow(_ context.Context, principalID, flowID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	fl, ok := s.flows[flowID]
	if !ok || fl.PrincipalID != principalID {
		return errs.New(errs.CodeNotFound, "flow not found")
	}
	delete(s.flows, flowID)
	delete(s.sessions, flowID)
	s.order = slices.DeleteFunc(s.order, func(id string) bool { return id == flowID })
	return nil
}

type demoDAG struct {
	Nodes []demoDAGNode `json:"nodes"`
}

type demoDAGNode struct {
	ID             string `json:"id"`
	Type           string `json:"type"`
	Text           string `json:"text,omitempty"`
	Prompt         string `json:"prompt,omitempty"`
	ConsentNotice  string `json:"consent_notice,omitempty"`
	Tag            string `json:"tag,omitempty"`
	Tags           []string `json:"tags,omitempty"`
	URL            string `json:"url,omitempty"`
	NextNodeID     string `json:"next_node_id,omitempty"`
	FallbackNodeID string `json:"fallback_node_id,omitempty"`
	Buttons        []struct {
		Title      string `json:"title"`
		Payload    string `json:"payload"`
		NextNodeID string `json:"next_node_id"`
	} `json:"buttons,omitempty"`
	Branches []struct {
		Title      string `json:"title"`
		Payload    string `json:"payload"`
		NextNodeID string `json:"next_node_id"`
	} `json:"branches,omitempty"`
}

func (s *demoFlowService) ValidateFlow(_ context.Context, principalID, flowID string, dagBytes json.RawMessage) (CRMFlowValidationResult, error) {
	s.mu.Lock()
	fl, ok := s.flows[flowID]
	s.mu.Unlock()
	if !ok || fl.PrincipalID != principalID {
		return CRMFlowValidationResult{}, errs.New(errs.CodeNotFound, "flow not found")
	}
	if len(dagBytes) == 0 {
		dagBytes = fl.DAG
	}

	var parsed demoDAG
	if err := json.Unmarshal(dagBytes, &parsed); err != nil {
		return CRMFlowValidationResult{
			Valid: false,
			Issues: []CRMFlowValidationIssue{{
				Code:     "invalid_dag_json",
				Severity: "error",
				Message:  "DAG must be valid JSON",
			}},
		}, nil
	}

	issues := make([]CRMFlowValidationIssue, 0)
	if len(parsed.Nodes) == 0 {
		issues = append(issues, CRMFlowValidationIssue{
			Code:     "empty_dag",
			Severity: "error",
			Message:  "flow DAG must contain at least one node",
		})
	}
	if strings.Contains(strings.ToUpper(string(dagBytes)), "HUMAN_AGENT") {
		issues = append(issues, CRMFlowValidationIssue{
			Code:     "human_agent_forbidden",
			Severity: "error",
			Message:  "automated DM flows cannot use the HUMAN_AGENT tag",
		})
	}
	for _, n := range parsed.Nodes {
		if n.Type == "capture_email" && strings.TrimSpace(n.ConsentNotice) == "" {
			issues = append(issues, CRMFlowValidationIssue{
				NodeID:   n.ID,
				Code:     "missing_consent_notice",
				Severity: "error",
				Message:  "capture_email node requires an explicit consent_notice",
			})
		}
	}

	return CRMFlowValidationResult{
		Valid:  len(issues) == 0,
		Issues: issues,
	}, nil
}

func (s *demoFlowService) SimulateFlow(_ context.Context, principalID, flowID string, dagBytes json.RawMessage, events []CRMFlowSimEvent) (CRMFlowSimResult, error) {
	s.mu.Lock()
	fl, ok := s.flows[flowID]
	s.mu.Unlock()
	if !ok || fl.PrincipalID != principalID {
		return CRMFlowSimResult{}, errs.New(errs.CodeNotFound, "flow not found")
	}
	if len(dagBytes) == 0 {
		dagBytes = fl.DAG
	}

	var parsed demoDAG
	if err := json.Unmarshal(dagBytes, &parsed); err != nil {
		return CRMFlowSimResult{}, errs.InvalidArgument("dag", "invalid DAG JSON")
	}

	byID := make(map[string]demoDAGNode, len(parsed.Nodes))
	for _, n := range parsed.Nodes {
		byID[n.ID] = n
	}

	curID := fl.EntryNodeID
	if curID == "" && len(parsed.Nodes) > 0 {
		curID = parsed.Nodes[0].ID
	}

	steps := make([]CRMFlowSimStep, 0, len(parsed.Nodes))
	var webhooks []json.RawMessage
	visited := make(map[string]bool)
	eventIdx := 0
	for eventIdx < len(events) && strings.EqualFold(strings.TrimSpace(events[eventIdx].Kind), "comment") {
		eventIdx++
	}

	for stepNum := 1; curID != "" && stepNum <= 16; stepNum++ {
		if visited[curID] {
			break
		}
		visited[curID] = true
		node, exists := byID[curID]
		if !exists {
			break
		}

		step := CRMFlowSimStep{
			Step:        stepNum,
			NodeID:      node.ID,
			NodeType:    node.Type,
			Status:      "executed",
			PolicyCheck: "ok (24h_window_demo)",
		}

		nextID := node.NextNodeID
		switch node.Type {
		case "send":
			step.OutboundPreview = &untrustedEnvelope{Text: node.Text, Untrusted: false, Source: "local"}
		case "quick_reply_wait":
			prompt := node.Text
			if prompt == "" {
				prompt = node.Prompt
			}
			step.OutboundPreview = &untrustedEnvelope{Text: prompt, Untrusted: false, Source: "local"}
			var evPayload string
			for eventIdx < len(events) {
				kind := strings.ToLower(strings.TrimSpace(events[eventIdx].Kind))
				if kind == "comment" {
					eventIdx++
					continue
				}
				evPayload = strings.TrimSpace(events[eventIdx].Payload)
				if evPayload == "" {
					evPayload = strings.TrimSpace(events[eventIdx].Text)
				}
				eventIdx++
				break
			}
			matched := false
			for _, b := range node.Buttons {
				if evPayload != "" && (b.Payload == evPayload || strings.EqualFold(b.Title, evPayload)) {
					nextID = b.NextNodeID
					matched = true
					break
				}
			}
			if !matched {
				for _, b := range node.Branches {
					if evPayload != "" && (b.Payload == evPayload || strings.EqualFold(b.Title, evPayload)) {
						nextID = b.NextNodeID
						matched = true
						break
					}
				}
			}
			if !matched && len(node.Buttons) > 0 {
				nextID = node.Buttons[0].NextNodeID
			} else if !matched && len(node.Branches) > 0 {
				nextID = node.Branches[0].NextNodeID
			} else if !matched {
				nextID = node.FallbackNodeID
			}
		case "capture_email":
			step.OutboundPreview = &untrustedEnvelope{Text: node.Prompt, Untrusted: false, Source: "local"}
			for eventIdx < len(events) {
				kind := strings.ToLower(strings.TrimSpace(events[eventIdx].Kind))
				eventIdx++
				if kind != "comment" {
					break
				}
			}
		case "tag":
			tags := append([]string(nil), node.Tags...)
			if node.Tag != "" {
				tags = append(tags, node.Tag)
			}
			step.TagsAdded = tags
		case "webhook_emit":
			payload, _ := json.Marshal(map[string]any{
				"demo":    true,
				"flow_id": fl.ID,
				"node_id": node.ID,
				"target":  node.URL,
				"contact": "EXAMPLE_LEAD_SIM",
			})
			step.WebhookPayload = payload
			webhooks = append(webhooks, payload)
		case "handoff_human":
			step.Status = "handed_off"
			nextID = ""
		}

		steps = append(steps, step)
		curID = nextID
	}

	return CRMFlowSimResult{
		FinalStatus:     "completed",
		Steps:           steps,
		WebhookJSON:     webhooks,
		MetaCalls:       0,
		OutboxHTTPCalls: 0,
	}, nil
}

func (s *demoFlowService) SetFlowEnabled(_ context.Context, principalID, flowID string, enabled bool) (CRMFlow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fl, ok := s.flows[flowID]
	if !ok || fl.PrincipalID != principalID {
		return CRMFlow{}, errs.New(errs.CodeNotFound, "flow not found")
	}
	fl.Enabled = enabled
	fl.UpdatedAt = s.clk.Now().UTC().Format(time.RFC3339)
	s.flows[flowID] = fl
	return fl, nil
}

func (s *demoFlowService) ListFlowSessions(_ context.Context, principalID, flowID string, limit int) ([]CRMFlowSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fl, ok := s.flows[flowID]
	if !ok || fl.PrincipalID != principalID {
		return nil, errs.New(errs.CodeNotFound, "flow not found")
	}
	src := s.sessions[flowID]
	if limit > 0 && len(src) > limit {
		src = src[:limit]
	}
	out := make([]CRMFlowSession, len(src))
	copy(out, src)
	return out, nil
}

// ---------------------------------------------------------------------------
// In-memory Demo CRMLeadService (5 EXAMPLE_* leads + 1 sample DLQ item)
// ---------------------------------------------------------------------------

type demoLeadRecord struct {
	lead  CRMLead
	email string // unmasked demo placeholder email for formula-safe CSV export
}

type demoLeadService struct {
	mu        sync.Mutex
	clk       clock.Clock
	leads     map[string]demoLeadRecord
	leadOrder []string
	dlq       map[string]CRMOutboxDLQItem
	dlqOrder  []string
}

func newDemoLeadService(clk clock.Clock) *demoLeadService {
	now := clk.Now().UTC()
	svc := &demoLeadService{
		clk:   clk,
		leads: make(map[string]demoLeadRecord),
		dlq:   make(map[string]CRMOutboxDLQItem),
	}

	type seedRow struct {
		id      string
		handle  string
		name    string
		email   string
		flowID  string
		source  string
		tags    []string
		ageDays int
	}
	rows := []seedRow{
		{
			id:      "cnt_demo_001",
			handle:  "EXAMPLE_LEAD_01",
			name:    "Example Creator One",
			email:   "example_lead_01@example.test",
			flowID:  "flw_demo_lead_magnet",
			source:  "dm_capture_email",
			tags:    []string{"lead_magnet", "email_captured"},
			ageDays: 1,
		},
		{
			id:      "cnt_demo_002",
			handle:  "EXAMPLE_LEAD_02",
			name:    "Example Creator Two",
			email:   "example_lead_02@example.test",
			flowID:  "flw_demo_interactive_quiz",
			source:  "dm_capture_email",
			tags:    []string{"quiz_completed", "goal_growth"},
			ageDays: 3,
		},
		{
			id:      "cnt_demo_003",
			handle:  "EXAMPLE_LEAD_03",
			name:    "Example Studio Three",
			email:   "example_lead_03@example.test",
			flowID:  "flw_demo_lead_magnet",
			source:  "dm_capture_email",
			tags:    []string{"lead_magnet", "vip_prospect"},
			ageDays: 5,
		},
		{
			id:      "cnt_demo_004",
			handle:  "EXAMPLE_LEAD_04",
			name:    "Example Brand Four",
			email:   "",
			flowID:  "flw_demo_vip_support",
			source:  "",
			tags:    []string{"vip_intake", "high_intent"},
			ageDays: 7,
		},
		{
			id:      "cnt_demo_005",
			handle:  "EXAMPLE_LEAD_05",
			name:    "Example Agency Five",
			email:   "example_lead_05@example.test",
			flowID:  "flw_demo_interactive_quiz",
			source:  "dm_capture_email",
			tags:    []string{"quiz_completed", "goal_automation"},
			ageDays: 10,
		},
	}

	for _, r := range rows {
		ts := now.Add(-time.Duration(r.ageDays) * 24 * time.Hour).Format(time.RFC3339)
		hasEmail := r.email != ""
		masked := ""
		consentAt := ""
		if hasEmail {
			masked = ensureMaskedEmail(r.email)
			consentAt = ts
		}
		lead := CRMLead{
			ContactID:     r.id,
			PrincipalID:   localPrincipalID,
			AccountID:     demoAccountIG,
			IGScopedID:    "igsid_" + r.id,
			Handle:        untrustedEnvelope{Text: r.handle, Untrusted: true, Source: "meta"},
			DisplayName:   untrustedEnvelope{Text: r.name, Untrusted: true, Source: "meta"},
			MaskedEmail:   masked,
			HasEmail:      hasEmail,
			ConsentAt:     consentAt,
			ConsentSource: r.source,
			ConsentFlowID: r.flowID,
			Tags:          r.tags,
			CreatedAt:     ts,
			UpdatedAt:     ts,
		}
		svc.leads[r.id] = demoLeadRecord{lead: lead, email: r.email}
		svc.leadOrder = append(svc.leadOrder, r.id)
	}

	dlqTime := now.Add(-45 * time.Minute).Format(time.RFC3339)
	dlqItem := CRMOutboxDLQItem{
		ID:             "dlq_demo_001",
		FlowID:         "flw_demo_lead_magnet",
		ContactID:      "cnt_demo_003",
		TargetURL:      "https://n8n.example.test/webhook/lead-magnet",
		EventType:      "crm.lead.captured",
		IdempotencyKey: "demo_idem_dlq_001",
		Status:         "dead_letter",
		Attempts:       5,
		MaxAttempts:    5,
		LastError:      "upstream returned HTTP 503 Service Unavailable (demo fixture)",
		CreatedAt:      dlqTime,
		UpdatedAt:      dlqTime,
	}
	svc.dlq[dlqItem.ID] = dlqItem
	svc.dlqOrder = append(svc.dlqOrder, dlqItem.ID)

	return svc
}

func (s *demoLeadService) ListLeads(_ context.Context, principalID string, filter CRMLeadFilter) (CRMLeadPage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	items := make([]CRMLead, 0, len(s.leadOrder))
	for _, id := range s.leadOrder {
		rec, ok := s.leads[id]
		if !ok || rec.lead.PrincipalID != principalID {
			continue
		}
		if !matchesDemoLeadFilter(rec.lead, filter) {
			continue
		}
		items = append(items, cloneDemoLead(rec.lead))
	}
	total := len(items)
	if filter.Limit > 0 && len(items) > filter.Limit {
		items = items[:filter.Limit]
	}
	return CRMLeadPage{Items: items, Total: total}, nil
}

func (s *demoLeadService) GetLead(_ context.Context, principalID, contactID string) (CRMLead, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.leads[contactID]
	if !ok || rec.lead.PrincipalID != principalID {
		return CRMLead{}, errs.New(errs.CodeNotFound, "contact not found")
	}
	return cloneDemoLead(rec.lead), nil
}

func (s *demoLeadService) EraseContactGDPR(_ context.Context, principalID, contactID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.leads[contactID]
	if !ok || rec.lead.PrincipalID != principalID {
		return errs.New(errs.CodeNotFound, "contact not found")
	}
	delete(s.leads, contactID)
	s.leadOrder = slices.DeleteFunc(s.leadOrder, func(id string) bool { return id == contactID })
	return nil
}

func (s *demoLeadService) AddContactTag(_ context.Context, principalID, contactID, tag string) (CRMLead, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.leads[contactID]
	if !ok || rec.lead.PrincipalID != principalID {
		return CRMLead{}, errs.New(errs.CodeNotFound, "contact not found")
	}
	if !slices.Contains(rec.lead.Tags, tag) {
		rec.lead.Tags = append(rec.lead.Tags, tag)
		rec.lead.UpdatedAt = s.clk.Now().UTC().Format(time.RFC3339)
		s.leads[contactID] = rec
	}
	return cloneDemoLead(rec.lead), nil
}

func (s *demoLeadService) RemoveContactTag(_ context.Context, principalID, contactID, tag string) (CRMLead, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.leads[contactID]
	if !ok || rec.lead.PrincipalID != principalID {
		return CRMLead{}, errs.New(errs.CodeNotFound, "contact not found")
	}
	kept := make([]string, 0, len(rec.lead.Tags))
	for _, existing := range rec.lead.Tags {
		if existing != tag {
			kept = append(kept, existing)
		}
	}
	rec.lead.Tags = kept
	rec.lead.UpdatedAt = s.clk.Now().UTC().Format(time.RFC3339)
	s.leads[contactID] = rec
	return cloneDemoLead(rec.lead), nil
}

func (s *demoLeadService) ListLeadsForExport(_ context.Context, principalID string, filter CRMLeadFilter) ([]CRMLeadExportRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := make([]CRMLeadExportRow, 0, len(s.leadOrder))
	for _, id := range s.leadOrder {
		rec, ok := s.leads[id]
		if !ok || rec.lead.PrincipalID != principalID {
			continue
		}
		if !matchesDemoLeadFilter(rec.lead, filter) {
			continue
		}
		rows = append(rows, CRMLeadExportRow{
			ContactID:     rec.lead.ContactID,
			AccountID:     rec.lead.AccountID,
			Handle:        rec.lead.Handle.Text,
			Email:         rec.email,
			ConsentAt:     rec.lead.ConsentAt,
			ConsentSource: rec.lead.ConsentSource,
			ConsentFlowID: rec.lead.ConsentFlowID,
			Tags:          append([]string(nil), rec.lead.Tags...),
			CreatedAt:     rec.lead.CreatedAt,
		})
	}
	return rows, nil
}

func (s *demoLeadService) ListOutboxDLQ(_ context.Context, principalID string, limit int) ([]CRMOutboxDLQItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if principalID != localPrincipalID {
		return []CRMOutboxDLQItem{}, nil
	}
	items := make([]CRMOutboxDLQItem, 0, len(s.dlqOrder))
	for _, id := range s.dlqOrder {
		if it, ok := s.dlq[id]; ok {
			items = append(items, it)
		}
	}
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	return items, nil
}

func (s *demoLeadService) ReplayOutboxDLQ(_ context.Context, principalID, itemID string) (CRMOutboxDLQItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if principalID != localPrincipalID {
		return CRMOutboxDLQItem{}, errs.New(errs.CodeNotFound, "dlq item not found")
	}
	it, ok := s.dlq[itemID]
	if !ok {
		return CRMOutboxDLQItem{}, errs.New(errs.CodeNotFound, "dlq item not found")
	}
	it.Status = "pending"
	it.Attempts = 0
	it.LastError = ""
	it.UpdatedAt = s.clk.Now().UTC().Format(time.RFC3339)
	s.dlq[itemID] = it
	return it, nil
}

func matchesDemoLeadFilter(lead CRMLead, filter CRMLeadFilter) bool {
	if filter.Account != "" && lead.AccountID != filter.Account {
		return false
	}
	if filter.Tag != "" && !slices.Contains(lead.Tags, filter.Tag) {
		return false
	}
	if filter.HasEmail != nil && lead.HasEmail != *filter.HasEmail {
		return false
	}
	if filter.ConsentOnly && lead.ConsentAt == "" {
		return false
	}
	return true
}

func cloneDemoLead(lead CRMLead) CRMLead {
	cp := lead
	cp.Tags = append([]string(nil), lead.Tags...)
	return cp
}

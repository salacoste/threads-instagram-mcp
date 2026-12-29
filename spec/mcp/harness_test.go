package mcp_test

// The L4 harness (CONVENTIONS section 4). It runs a real go-sdk client against the real
// mcpserver and transport packages, in process: stdio over io.Pipe, HTTP over httptest.
// Only the client side of the SDK is used here; server types are reserved for
// internal/mcpserver and internal/transport (architecture section 5, rule 2).

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/analytics/pdf"
	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/authserver"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/config"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/crm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/intel"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/mcpserver"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
	"github.com/salacoste/threads-instagram-mcp/internal/media/transcode"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/adlibrary"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/graph"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/oembed"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
	"github.com/salacoste/threads-instagram-mcp/internal/netguard"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/publish"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
	"github.com/salacoste/threads-instagram-mcp/internal/transport"
	"github.com/salacoste/threads-instagram-mcp/internal/webhook"
	"github.com/salacoste/threads-instagram-mcp/metafake"
	"github.com/salacoste/threads-instagram-mcp/spec/mcp/mcptest"
)

// The two protocol eras, hard-coded on purpose: the tests must not take them from the code
// under test.
const (
	eraModern = "2026-07-28"
	eraLegacy = "2025-11-25"
)

// bothEras are the eras every "Both" test runs for.
var bothEras = []string{eraModern, eraLegacy}

type transportKind string

const (
	tpStdio         transportKind = "stdio"
	tpHTTPStateless transportKind = "httpStateless" // modern clients on /mcp
	tpHTTPStateful  transportKind = "httpStateful"  // legacy clients on /mcp
)

const opTimeout = 20 * time.Second

// serverSpec is what newServer builds a server from.
type serverSpec struct {
	toolsets []string
	readonly bool
	version  string
	commit   string
	mode     string
	extras   []extraTool

	// Wave 1 & Wave 2 fields. When wave1 is false, newServer builds a Wave 0 server
	// (only server_diagnostics + extras) so all Wave 0 tests remain unchanged.
	wave1            bool
	wave2            bool
	wave3            bool
	now              time.Time
	seed             string
	toolCodeEnabled  bool
	markerSecrets    bool
	defaultPrincipal string
	principalFromCtx func(context.Context) string
	breakerCfg       *quota.BreakerConfig
	mediaHost        media.MediaHost
	netguardOpts     []netguard.Option

	// Wave 3 fields.
	publicURL       string
	enableJobs      bool
	enableLink      bool
	remotePrincipal string
	enableRS        bool

	// Wave 6 fields.
	enableIGDM     bool
	igDMHumanAgent bool

	// Wave 8B fields.
	toolsProfile    string
	dryRun          bool
	disabledActions []string

	// Wave 9 fields.
	enableIGAutoDM bool
	enableMCPUI    bool

	// Wave 10 fields.
	transcoder  transcode.Transcoder
	mediaKitDir string
	oembedCli   oembed.Client

	// Wave 11 fields.
	enableVault bool

	// Wave 12 fields.
	intelBYOKCfg  config.IntelBYOKConfig
	intelBYOKProv intel.EnrichmentProvider
	configDir     string
	pdfRenderer   pdf.Renderer
	ffmpegHWAccel string
	onPublished   publish.OnPublishedHook
}

type extraTool struct {
	entry   tools.Entry
	handler mcpserver.Handler
}

type serverOpt func(*serverSpec)

func withToolsets(names ...string) serverOpt {
	return func(s *serverSpec) { s.toolsets = append([]string(nil), names...) }
}

func withReadonly() serverOpt { return func(s *serverSpec) { s.readonly = true } }

func withEnableIGDM() serverOpt {
	return func(s *serverSpec) { s.enableIGDM = true }
}

func withIGDMHumanAgent() serverOpt {
	return func(s *serverSpec) { s.igDMHumanAgent = true }
}

func withEnableIGAutoDM() serverOpt {
	return func(s *serverSpec) { s.enableIGAutoDM = true }
}

func withEnableMCPUI() serverOpt {
	return func(s *serverSpec) { s.enableMCPUI = true }
}

func withTranscoder(tc transcode.Transcoder) serverOpt {
	return func(s *serverSpec) { s.transcoder = tc }
}

func withMediaKitDir(dir string) serverOpt {
	return func(s *serverSpec) { s.mediaKitDir = dir }
}

func withVault() serverOpt {
	return func(s *serverSpec) {
		s.wave1 = true
		s.enableVault = true
	}
}

func withIntelBYOK(cfg config.IntelBYOKConfig, prov intel.EnrichmentProvider) serverOpt {
	return func(s *serverSpec) {
		s.wave1 = true
		s.enableVault = true
		s.intelBYOKCfg = cfg
		s.intelBYOKProv = prov
	}
}

func withConfigDir(dir string) serverOpt {
	return func(s *serverSpec) { s.configDir = dir }
}

func withPDFRenderer(r pdf.Renderer) serverOpt {
	return func(s *serverSpec) { s.pdfRenderer = r }
}

func withFFmpegHWAccel(mode string) serverOpt {
	return func(s *serverSpec) { s.ffmpegHWAccel = mode }
}

func withOnPublishedHook(h publish.OnPublishedHook) serverOpt {
	return func(s *serverSpec) { s.onPublished = h }
}

func withToolsProfile(profile string) serverOpt {
	return func(s *serverSpec) { s.toolsProfile = profile }
}

func withDryRun() serverOpt {
	return func(s *serverSpec) { s.dryRun = true }
}

func withDisabledActions(names ...string) serverOpt {
	return func(s *serverSpec) { s.disabledActions = append([]string(nil), names...) }
}

func withVersion(version, commit string) serverOpt {
	return func(s *serverSpec) { s.version, s.commit = version, commit }
}

func withMode(mode string) serverOpt { return func(s *serverSpec) { s.mode = mode } }

func withExtraTool(e tools.Entry, h mcpserver.Handler) serverOpt {
	return func(s *serverSpec) { s.extras = append(s.extras, extraTool{e, h}) }
}

func withWave1() serverOpt {
	return func(s *serverSpec) { s.wave1 = true }
}

func withWave2() serverOpt {
	return func(s *serverSpec) {
		s.wave1 = true
		s.wave2 = true
	}
}

func withBreakerConfig(cfg quota.BreakerConfig) serverOpt {
	return func(s *serverSpec) {
		s.wave1 = true
		s.wave2 = true
		c := cfg
		s.breakerCfg = &c
	}
}

func withMediaHost(h media.MediaHost) serverOpt {
	return func(s *serverSpec) {
		s.wave1 = true
		s.wave2 = true
		s.mediaHost = h
	}
}

func withNetguardOptions(opts ...netguard.Option) serverOpt {
	return func(s *serverSpec) {
		s.wave1 = true
		s.wave2 = true
		s.netguardOpts = append(s.netguardOpts, opts...)
	}
}

func withNow(now time.Time) serverOpt {
	return func(s *serverSpec) {
		s.wave1 = true
		s.now = now
	}
}

func withMetafakeSeed(seed string) serverOpt {
	return func(s *serverSpec) {
		s.wave1 = true
		s.seed = seed
	}
}

func withToolCode(enabled bool) serverOpt {
	return func(s *serverSpec) {
		s.wave1 = true
		s.toolCodeEnabled = enabled
	}
}

func withMarkerSecrets() serverOpt {
	return func(s *serverSpec) {
		s.wave1 = true
		s.markerSecrets = true
	}
}

func withPrincipalFunc(fn func(context.Context) string) serverOpt {
	return func(s *serverSpec) {
		s.wave1 = true
		s.principalFromCtx = fn
	}
}

func withWave3() serverOpt {
	return func(s *serverSpec) {
		s.wave1 = true
		s.wave2 = true
		s.wave3 = true
		s.enableJobs = true
	}
}

func withPublicURL(u string) serverOpt {
	return func(s *serverSpec) {
		s.wave1 = true
		s.wave2 = true
		s.wave3 = true
		s.publicURL = u
	}
}

func withJobs() serverOpt {
	return func(s *serverSpec) {
		s.wave1 = true
		s.wave2 = true
		s.wave3 = true
		s.enableJobs = true
	}
}

func withLinkIssuer() serverOpt {
	return func(s *serverSpec) {
		s.wave1 = true
		s.wave2 = true
		s.wave3 = true
		s.enableLink = true
	}
}

func withRemotePrincipal(principalID string) serverOpt {
	return func(s *serverSpec) {
		s.wave1 = true
		s.wave2 = true
		s.wave3 = true
		s.remotePrincipal = principalID
		s.defaultPrincipal = principalID
	}
}

func withRemoteRS() serverOpt {
	return func(s *serverSpec) {
		s.wave1 = true
		s.wave2 = true
		s.wave3 = true
		s.enableRS = true
	}
}

type lockedBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuf) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]byte, b.buf.Len())
	copy(out, b.buf.Bytes())
	return out
}

func (b *lockedBuf) String() string {
	return string(b.Bytes())
}

type notifierFunc func(context.Context, domain.Notification) error

func (f notifierFunc) Notify(ctx context.Context, n domain.Notification) error { return f(ctx, n) }

type opsAuditFunc func(context.Context, ops.AuditEvent) error

func (f opsAuditFunc) RecordOpEvent(ctx context.Context, ev ops.AuditEvent) error {
	return f(ctx, ev)
}

// pollClock advances both the server's virtual clock and metafake's virtual clock on Sleep
// so container status polling completes deterministically in virtual time without wall sleeps.
type pollClock struct {
	clk *testkit.Clock
	mf  *metafake.Fake
}

func (p pollClock) Now() time.Time                       { return p.clk.Now() }
func (p pollClock) NewTimer(d time.Duration) clock.Timer { return p.clk.NewTimer(d) }
func (p pollClock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d > 0 {
		p.clk.Advance(d)
		p.mf.Clock().Advance(d)
	}
	return nil
}

type quotaReleaser struct {
	ledger *quota.Ledger
	db     *store.DB
}

func (r quotaReleaser) Release(ctx context.Context, opID string) error {
	if r.ledger != nil {
		if err := r.ledger.ApplyPhase(ctx, opID, domain.CANCELLED); err != nil {
			return err
		}
	}
	if r.db != nil && opID != "" {
		_, _ = r.db.SQL().ExecContext(ctx,
			`UPDATE quota_ledger SET state = 'released' WHERE op_id LIKE ? AND state = 'reserved'`,
			opID+"#%",
		)
	}
	return nil
}

type threadsLimitSource struct {
	accounts *accounts.Registry
	api      threads.ThreadsAPI
	db       *store.DB
}

func (l threadsLimitSource) PublishingLimit(ctx context.Context, accountID string) (domain.LimitSnapshot, error) {
	if l.accounts == nil || l.db == nil {
		return domain.LimitSnapshot{}, fmt.Errorf("limit source not configured")
	}
	var principal, platform string
	if err := l.db.SQL().QueryRowContext(ctx, `SELECT principal_id, platform FROM accounts WHERE id = ?`, accountID).Scan(&principal, &platform); err != nil {
		return domain.LimitSnapshot{}, err
	}
	if platform == accounts.PlatformInstagram {
		client, _, err := l.accounts.IGClient(ctx, domain.AccountID(accountID))
		if err != nil {
			return domain.LimitSnapshot{}, err
		}
		lim, err := client.PublishingLimit(ctx)
		if err != nil {
			return domain.LimitSnapshot{}, err
		}
		return domain.LimitSnapshot{
			QuotaUsage:    lim.Used,
			QuotaTotal:    lim.Total,
			QuotaDuration: int(lim.Window.Seconds()),
		}, nil
	}
	if l.api == nil {
		return domain.LimitSnapshot{}, fmt.Errorf("threads api not configured")
	}
	acct, err := l.accounts.Get(ctx, principal, accountID)
	if err != nil {
		return domain.LimitSnapshot{}, err
	}
	var snap domain.LimitSnapshot
	err = l.accounts.Use(ctx, principal, acct.Ref(), func(useCtx context.Context, tok accounts.Token) error {
		s, err := l.api.PublishingLimit(useCtx, tok.Value, acct.MetaUserID)
		if err != nil {
			return err
		}
		snap = s
		return nil
	})
	return snap, err
}

// testServer is one mcpserver.Server plus, once an HTTP client asks for it, one httptest
// server that mounts /mcp. When built with Wave 1/Wave 2 options, it also exposes the wired
// dependencies for test setup and assertions.
type testServer struct {
	t   *testing.T
	srv *mcpserver.Server

	// Wave 1 dependencies (nil for Wave 0 servers).
	db        *testkit.DB
	clk       *testkit.Clock
	idg       *testkit.IDGen
	mf        *metafake.Fake
	tokens    *accounts.TokenStore
	accounts  *accounts.Registry
	connector *accounts.Connector
	opsSvc    *ops.Service
	codes     *confirm.Codes
	ledger    *quota.Ledger
	auditLog  *audit.Log
	secReg    *obs.SecretRegistry
	stderr    *lockedBuf

	// Wave 2 dependencies (nil unless withWave2 or redaction sweep is active).
	mediaHost  media.MediaHost
	memHost    *media.MemHost
	prober     *media.Prober
	stager     *media.Stager
	breaker    *quota.Breaker
	guard      *quota.Guard
	executor   *publish.Executor
	reconciler *publish.Reconciler

	// Wave 3 dependencies (nil unless Wave 3 options are active).
	sched         *jobs.Scheduler
	stateCodec    *confirm.StateCodec
	linkIssuer    *confirm.LinkIssuer
	sessions      *authserver.SessionStore
	approvalPage  http.Handler
	metrics       obs.Metrics
	publicURL     string
	enableRS      bool
	webhookSecret string

	// Wave 11 dependencies.
	vault      *secrets.Vault
	crmStore   *crm.Store
	intelUsage *intel.UsageTracker

	httpOnce sync.Once
	http     *httptest.Server
}

// newServer builds the server under test. Mode defaults to local; version and commit default
// to fixed strings so nothing depends on the build.
func newServer(t *testing.T, opts ...serverOpt) *testServer {
	t.Helper()
	spec := serverSpec{
		mode:             "local",
		version:          "v0.0.0-test",
		commit:           "0000000",
		now:              testkit.T0,
		defaultPrincipal: "local",
	}
	for _, o := range opts {
		o(&spec)
	}

	if !spec.wave1 {
		srv, err := mcpserver.New(mcpserver.Options{
			Version: spec.version,
			Commit:  spec.commit,
				Config: config.Config{
				Mode:        spec.mode,
				Tools:       spec.toolsProfile,
				Toolsets:    spec.toolsets,
				ReadOnly:    spec.readonly,
				DryRun:      spec.dryRun,
				EnableMCPUI: spec.enableMCPUI,
				IGDM:        config.IGDM{Enabled: spec.enableIGDM, HumanAgentEnabled: spec.igDMHumanAgent, AutoDMEnabled: spec.enableIGAutoDM},
				Policy:      config.PolicyConfig{DisabledActions: spec.disabledActions},
			},
			DryRun:          spec.dryRun,
			DisabledActions: spec.disabledActions,
			EnableMCPUI:     spec.enableMCPUI,
			IGAutoDMEnabled: spec.enableIGAutoDM,
		})
		if err != nil {
			t.Fatalf("mcpserver.New: %v", err)
		}
		for _, x := range spec.extras {
			if err := srv.AddTool(x.entry, x.handler); err != nil {
				t.Fatalf("AddTool(%s): %v", x.entry.Name, err)
			}
		}
		return &testServer{t: t, srv: srv}
	}

	// Redaction sweep (spec/mcp/redaction_test.go) runs withMarkerSecrets + explicit toolsets
	// and sweeps every read/local tool in the 30-tool catalog. Wire Wave 2 read/local deps and
	// ensure audit + threads.moderation toolsets are enabled for that sweep.
	isRedactionSweep := spec.markerSecrets && len(spec.toolsets) > 0
	if isRedactionSweep {
		hasToolset := func(name string) bool {
			for _, ts := range spec.toolsets {
				if ts == name {
					return true
				}
			}
			return false
		}
		if !hasToolset("audit") {
			spec.toolsets = append(spec.toolsets, "audit")
		}
		if !hasToolset("threads.moderation") {
			spec.toolsets = append(spec.toolsets, "threads.moderation")
		}
		if !hasToolset("ig.read") {
			spec.toolsets = append(spec.toolsets, "ig.read")
		}
		if !hasToolset("ig.insights") {
			spec.toolsets = append(spec.toolsets, "ig.insights")
		}
		if !hasToolset("drafts") {
			spec.toolsets = append(spec.toolsets, "drafts")
		}
		if !hasToolset(tools.ToolsetMediaPrep) {
			spec.toolsets = append(spec.toolsets, tools.ToolsetMediaPrep)
		}
		if !hasToolset(tools.ToolsetIntel) {
			spec.toolsets = append(spec.toolsets, tools.ToolsetIntel)
		}
		if spec.transcoder == nil {
			spec.transcoder = transcode.NewNoopTranscoder("redaction_sweep")
		}
	}

	clk := testkit.FixedClock(spec.now)
	db := testkit.NewDB(t, store.WithClock(clk))
	idg := testkit.SeqIDGen()

	wireWave2 := spec.wave2 || isRedactionSweep
	var (
		mediaHost media.MediaHost
		memHost   *media.MemHost
		prober    *media.Prober
		stager    *media.Stager
		mfOpts    []metafake.Option
	)
	if wireWave2 {
		if spec.mediaHost != nil {
			mediaHost = spec.mediaHost
		} else {
			memHost = media.NewMemHost("https://mem.media.test", clk)
			mediaHost = memHost
		}
		var probeRT http.RoundTripper
		if mh, ok := mediaHost.(*media.MemHost); ok {
			probeRT = mh.RoundTripper()
			mfOpts = append(mfOpts, metafake.WithMediaClient(&http.Client{Transport: mh.RoundTripper()}))
		}
		prober = media.NewProber(probeRT, clk)
		netClient := netguard.New(netguard.DefaultPolicy(), spec.netguardOpts...)
		stager = media.NewStager(
			db.DB,
			mediaHost,
			prober,
			netClient,
			clk,
			idg,
			media.WithLocalFilesAllowed(spec.mode != "remote"),
		)
		if isRedactionSweep {
			// Pre-stage sm_0001 so media_release (which runs before media_stage alphabetically)
			// exercises a live staged row during the marker-secret redaction sweep.
			if _, err := stager.StageFile(context.Background(), spec.defaultPrincipal, "../../testdata/fixtures/media/320x320.jpg", "image/jpeg"); err != nil {
				t.Fatalf("redaction sweep pre-stage media: %v", err)
			}
		}
	}

	mf := metafake.New(t, mfOpts...)
	if spec.seed != "" {
		mf.Seed(spec.seed)
	}

	appSecret := "secret_1"
	hmacKey := bytes.Repeat([]byte{0x55}, 32)
	pepper := bytes.Repeat([]byte{0x66}, 32)

	secReg := obs.NewSecretRegistry()
	if spec.markerSecrets {
		m := testkit.MarkerSecrets()
		appSecret = m.AppSecret
		hmacKey = []byte(m.HMACKey)
		pepper = []byte(m.Pepper)
		for _, s := range m.All() {
			secReg.Register(s)
		}
	}

	mf.SeedApp(metafake.App{
		ClientID:     "app_1",
		ClientSecret: appSecret,
		RedirectURIs: []string{"http://127.0.0.1:8787/oauth/meta/callback"},
	})

	stderr := &lockedBuf{}
	logger := slog.New(obs.NewRedactingHandler(
		slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: slog.LevelDebug}),
		secReg,
	))

	thClient := threads.New(&graph.Client{
		Doer:  &http.Client{Transport: mf.RoundTripper()},
		Clock: clk,
	})

	kekBytes := bytes.Repeat([]byte{0x42}, secrets.KEKSize)
	env := secrets.NewEnvelope(secrets.StaticKEK("", kekBytes))
	toks := accounts.NewTokenStore(db.DB, env, clk, secReg)
	auditLog := audit.NewLog(db.DB, audit.WithClock(clk), audit.WithRegistry(secReg))
	acctReg := accounts.NewRegistry(
		db.DB,
		toks,
		clk,
		idg,
		accounts.WithRequiredToolsets(spec.toolsets),
		accounts.WithIGDoer(&http.Client{Transport: mf.RoundTripper()}),
		accounts.WithAuditLog(auditLog),
	)
	connector := accounts.NewConnector(db.DB, acctReg, toks, thClient, clk, accounts.OAuthConfig{
		ClientID:        "app_1",
		ClientSecret:    appSecret,
		RedirectURI:     "http://127.0.0.1:8787/oauth/meta/callback",
		DefaultToolsets: spec.toolsets,
	})

	ledger := quota.NewLedger(db.DB, clk, idg, nil)
	gate := confirm.NewGate(hmacKey)
	codes := confirm.NewCodes(db.DB, clk, pepper, secReg)

	var proxyNotif func(context.Context, domain.Notification) error
	notifAdapter := notifierFunc(func(ctx context.Context, n domain.Notification) error {
		if proxyNotif != nil {
			return proxyNotif(ctx, n)
		}
		return nil
	})
	var proxyAudit func(context.Context, ops.AuditEvent) error
	auditAdapter := opsAuditFunc(func(ctx context.Context, ev ops.AuditEvent) error {
		if proxyAudit != nil {
			return proxyAudit(ctx, ev)
		}
		return nil
	})

	opsSvc := ops.New(db.DB, clk, idg, quotaReleaser{ledger: ledger, db: db.DB},
		ops.WithCodes(codes),
		ops.WithNotifier(notifAdapter),
		ops.WithAuditHook(auditAdapter),
	)

	var (
		breaker    *quota.Breaker
		guard      *quota.Guard
		executor   *publish.Executor
		reconciler *publish.Reconciler
	)
	if wireWave2 {
		bCfg := quota.BreakerConfig{}
		if spec.breakerCfg != nil {
			bCfg = *spec.breakerCfg
		}
		breaker = quota.NewBreaker(db.DB, ledger, clk, auditLog, bCfg)
		guard = quota.NewGuard(
			db.DB,
			ledger,
			threadsLimitSource{accounts: acctReg, api: thClient, db: db.DB},
			clk,
			quota.GuardConfig{},
			quota.WithBreaker(breaker),
			quota.WithLogger(logger),
		)
		execClk := pollClock{clk: clk, mf: mf}
		igClientFactory := func(callCtx context.Context, accountID string) (instagram.Client, error) {
			client, _, igErr := acctReg.IGClient(callCtx, domain.AccountID(accountID))
			return client, igErr
		}
		ruploadClient := instagram.NewRuploadClient(
			instagram.WithRuploadBaseURL("https://rupload.facebook.com"),
			instagram.WithRuploadHTTPClient(&http.Client{Transport: mf.RoundTripper()}),
		)
		executor = publish.NewExecutor(publish.ExecutorDeps{
			DB:                    db.DB,
			API:                   thClient,
			Accounts:              acctReg,
			Quota:                 ledger,
			Guard:                 guard,
			Media:                 stager,
			Clock:                 execClk,
			Notifier:              notifAdapter,
			AuditHook:             auditAdapter,
			IGClientFactory:       igClientFactory,
			IGDMHumanAgentEnabled: spec.igDMHumanAgent,
		}).WithRemoteMode(spec.mode == "remote").WithRuploadClient(ruploadClient)
		reconciler = publish.NewReconciler(publish.ReconcilerDeps{
			DB:              db.DB,
			API:             thClient,
			Accounts:        acctReg,
			Quota:           ledger,
			Guard:           guard,
			Media:           stager,
			Clock:           execClk,
			Notifier:        notifAdapter,
			AuditHook:       auditAdapter,
			IGClientFactory: igClientFactory,
		})
	}

	var (
		sched        *jobs.Scheduler
		stateCodec   *confirm.StateCodec
		linkIssuer   *confirm.LinkIssuer
		sessions     *authserver.SessionStore
		approvalPage http.Handler
		metrics      obs.Metrics
	)
	if spec.wave3 {
		sc := confirm.NewStateCodec(hmacKey)
		stateCodec = &sc
		if spec.enableJobs || spec.enableLink {
			sched = jobs.New(db.DB, clk, idg, jobs.DefaultConfig())
		}
		if spec.enableLink || spec.publicURL != "" {
			pub := spec.publicURL
			if pub == "" {
				pub = "https://mcp.example.test"
			}
			linkIssuer = confirm.NewLinkIssuer(db.DB, clk, pub, secReg, confirm.WithLinkAudit(auditLog))
			sessions = authserver.NewSessionStore(db.DB, clk, pub, secReg)
			csrfKey := bytes.Repeat([]byte{0x77}, 32)
			approvalPage = confirm.NewApprovalPage(confirm.PageDeps{
				Links:      linkIssuer,
				Ops:        opsSvc,
				Jobs:       sched,
				Sessions:   confirm.NewCookieSessionLookup(db.DB, clk),
				Audit:      auditLog,
				Clock:      clk,
				CSRFKey:    csrfKey,
				GrantCodec: stateCodec,
			})
		}
		if spec.enableRS && spec.principalFromCtx == nil {
			spec.principalFromCtx = func(ctx context.Context) string {
				id, _ := authserver.PrincipalIDFrom(ctx)
				return id
			}
		}
		if spec.mode == "remote" {
			metrics, _ = obs.NewPrometheus()
		}
	}

	oembedClient := spec.oembedCli
	if oembedClient == nil {
		oembedClient = oembed.NewFromDoer(&http.Client{Transport: mf.RoundTripper()})
	}
	adLibClient := adlibrary.NewFromDoer(&http.Client{Transport: mf.RoundTripper()}, clk)
	vault := secrets.NewVault(db.DB, env, clk)
	crmStore := crm.NewStore(db.DB,
		crm.WithClock(clk),
		crm.WithIDGen(idg),
		crm.WithEnvelope(env),
		crm.WithVault(vault),
		crm.WithAudit(auditLog),
		crm.WithSecretRegistry(secReg),
	)
	var (
		optVault      *secrets.Vault
		optIntelUsage *intel.UsageTracker
	)
	hasIntel := spec.enableVault
	for _, ts := range spec.toolsets {
		if ts == tools.ToolsetIntel {
			hasIntel = true
			break
		}
	}
	if spec.toolsProfile == "all" || spec.toolsProfile == "creator" || spec.toolsProfile == "read" {
		hasIntel = true
	}
	if hasIntel {
		optVault = vault
		optIntelUsage = intel.NewUsageTracker(0)
	}

	srv, err := mcpserver.New(mcpserver.Options{
		Version: spec.version,
		Commit:  spec.commit,
		Config: config.Config{
			Mode:        spec.mode,
			Tools:       spec.toolsProfile,
			Toolsets:    spec.toolsets,
			ReadOnly:    spec.readonly,
			DryRun:      spec.dryRun,
			EnableMCPUI: spec.enableMCPUI,
			IGDM:        config.IGDM{Enabled: spec.enableIGDM, HumanAgentEnabled: spec.igDMHumanAgent, AutoDMEnabled: spec.enableIGAutoDM},
			Analytics:   config.Analytics{MediaKitDir: spec.mediaKitDir},
			Media:       config.MediaConfig{FFmpegHWAccel: spec.ffmpegHWAccel},
			IntelBYOK:   spec.intelBYOKCfg,
			Policy:      config.PolicyConfig{DisabledActions: spec.disabledActions},
		},
		Clock:            clk,
		DB:               db.DB,
		Accounts:         acctReg,
		Connector:        connector,
		Threads:          thClient,
		Ops:              opsSvc,
		Gate:             &gate,
		Codes:            codes,
		Quota:            ledger,
		Audit:            auditLog,
		ToolCodeEnabled:  spec.toolCodeEnabled,
		DefaultPrincipal: spec.defaultPrincipal,
		PrincipalFromCtx: spec.principalFromCtx,
		Stderr:           stderr,
		Logger:           logger,
		Stager:           stager,
		Guard:            guard,
		Breaker:          breaker,
		Executor:         executor,
		Reconciler:       reconciler,
		PublicURL:        spec.publicURL,
		LinkIssuer:       linkIssuer,
		StateCodec:       stateCodec,
		Jobs:             sched,
		Metrics:          metrics,
		DryRun:           spec.dryRun,
		DisabledActions:  spec.disabledActions,
		EnableMCPUI:      spec.enableMCPUI,
		IGAutoDMEnabled:  spec.enableIGAutoDM,
		Transcoder:       spec.transcoder,
		OEmbed:           oembedClient,
		CRM:              crmStore,
		AdLibrary:        adLibClient,
		Vault:            optVault,
		IntelUsage:       optIntelUsage,
		IntelBYOK:        spec.intelBYOKProv,
		ConfigDir:        spec.configDir,
		PDFRenderer:      spec.pdfRenderer,
	})
	if err != nil {
		t.Fatalf("mcpserver.New: %v", err)
	}
	proxyNotif = srv.Notify
	proxyAudit = srv.OpsAuditHook().RecordOpEvent

	if sched != nil {
		sched.Register(jobs.KindPublishScheduled, publish.NewScheduledHandler(publish.ScheduledDeps{
			DB:          db.DB,
			Exec:        executor,
			Guard:       guard,
			Accounts:    acctReg,
			Codec:       stateCodec,
			Enqueuer:    sched,
			Notifier:    notifAdapter,
			AuditHook:   auditAdapter,
			Clock:       clk,
			OnPublished: spec.onPublished,
		}))
		sched.Register(jobs.KindExecuteApproved, publish.NewApprovedHandler(publish.ApprovedDeps{
			DB:        db.DB,
			Ops:       opsSvc,
			Exec:      executor,
			Enqueuer:  sched,
			Notifier:  notifAdapter,
			AuditHook: auditAdapter,
			Codec:     stateCodec,
			Clock:     clk,
		}))
		sched.Register(jobs.KindReconcile, publish.NewReconcileHandler(reconciler))
		sched.Register(jobs.KindWebhookProcess, webhook.NewProcessHandler(webhook.ProcessDeps{
			DB:     db.DB,
			Audit:  auditLog,
			Notify: srv,
			Clock:  clk,
			IDs:    idg,
		}))
	}

	for _, x := range spec.extras {
		if err := srv.AddTool(x.entry, x.handler); err != nil {
			t.Fatalf("AddTool(%s): %v", x.entry.Name, err)
		}
	}

	if isRedactionSweep {
		m := testkit.MarkerSecrets()
		mf.SeedIGAccount(metafake.IGAccount{
			IGUserID:    metafake.IGUnifiedAccountID,
			Username:    metafake.IGUnifiedUsername,
			Name:        "Metafake IG Redaction",
			AccountType: "BUSINESS",
			Profile:     metafake.IGProfileUnified,
			Token:       m.MetaToken + "_IG",
			Scopes:      []string{"instagram_basic", "instagram_content_publish", "instagram_manage_comments", "instagram_manage_insights"},
			Media:       2,
			MediaItems: []metafake.IGMedia{
				{
					ID:               metafake.IGBusinessMediaID,
					MediaType:        "IMAGE",
					MediaProductType: "FEED",
					Caption:          "redaction sweep media",
				},
				{
					ID:               metafake.IGBusinessStoryID,
					MediaType:        "IMAGE",
					MediaProductType: "STORIES",
					Caption:          "redaction sweep story",
				},
			},
		})
		secReg.Register(m.MetaToken + "_IG")
		igAcct, err := acctReg.UpsertAccount(context.Background(), accounts.UpsertAccountParams{
			PrincipalID: spec.defaultPrincipal,
			Platform:    accounts.PlatformInstagram,
			MetaUserID:  metafake.IGUnifiedAccountID,
			Handle:      metafake.IGUnifiedUsername,
			AuthProfile: string(domain.AuthUnified),
			Status:      accounts.StatusActive,
		})
		if err != nil {
			t.Fatalf("redaction sweep seed IG account: %v", err)
		}
		if err := toks.Put(context.Background(), accounts.Token{
			AccountID:   igAcct.ID,
			Kind:        accounts.TokenKindLongLived,
			Value:       m.MetaToken + "_IG",
			RefreshedAt: clk.Now().UTC(),
			Scopes:      []string{"instagram_basic", "instagram_content_publish", "instagram_manage_comments", "instagram_manage_insights"},
			Source:      accounts.TokenSourceImported,
		}); err != nil {
			t.Fatalf("redaction sweep seed IG token: %v", err)
		}
	}

	return &testServer{
		t:             t,
		srv:           srv,
		db:            db,
		clk:           clk,
		idg:           idg,
		mf:            mf,
		tokens:        toks,
		accounts:      acctReg,
		connector:     connector,
		opsSvc:        opsSvc,
		codes:         codes,
		ledger:        ledger,
		auditLog:      auditLog,
		secReg:        secReg,
		stderr:        stderr,
		mediaHost:     mediaHost,
		memHost:       memHost,
		prober:        prober,
		stager:        stager,
		breaker:       breaker,
		guard:         guard,
		executor:      executor,
		reconciler:    reconciler,
		sched:         sched,
		stateCodec:    stateCodec,
		linkIssuer:    linkIssuer,
		sessions:      sessions,
		approvalPage:  approvalPage,
		metrics:       metrics,
		publicURL:     spec.publicURL,
		enableRS:      spec.enableRS,
		webhookSecret: appSecret,
		vault:         vault,
		crmStore:      crmStore,
		intelUsage:    optIntelUsage,
	}
}

func allThreadsScopes() []string {
	return []string{
		accounts.ScopeThreadsBasic,
		accounts.ScopeThreadsContentPublish,
		accounts.ScopeThreadsReadReplies,
		accounts.ScopeThreadsKeywordSearch,
		accounts.ScopeThreadsManageMentions,
		accounts.ScopeThreadsManageReplies,
		accounts.ScopeThreadsManageInsights,
		accounts.ScopeThreadsDelete,
	}
}

// seedAccount inserts an active Threads account and its encrypted token into the Wave 1 server.
func (ts *testServer) seedAccount(principal, metaUserID, handle, tok string, grantExp time.Time, scopes []string) accounts.Account {
	ts.t.Helper()
	ctx := context.Background()
	acct, err := ts.accounts.UpsertAccount(ctx, accounts.UpsertAccountParams{
		PrincipalID:    principal,
		Platform:       accounts.PlatformThreads,
		MetaUserID:     metaUserID,
		Handle:         handle,
		AuthProfile:    accounts.AuthProfileThreadsOAuth,
		Status:         accounts.StatusActive,
		GrantExpiresAt: grantExp,
	})
	if err != nil {
		ts.t.Fatalf("UpsertAccount(%s): %v", handle, err)
	}
	if err := ts.tokens.Put(ctx, accounts.Token{
		AccountID:   acct.ID,
		Kind:        accounts.TokenKindLongLived,
		Value:       tok,
		ExpiresAt:   ts.clk.Now().Add(60 * 24 * time.Hour),
		RefreshedAt: ts.clk.Now(),
		Scopes:      scopes,
		Source:      accounts.TokenSourceOAuth,
	}); err != nil {
		ts.t.Fatalf("TokenStore.Put(%s): %v", handle, err)
	}
	return acct
}

// seedBearerToken inserts a principal and an RS access token in SQLite for Wave 3 remote tests.
func (ts *testServer) seedBearerToken(principalID, rawToken string) {
	ts.t.Helper()
	ctx := context.Background()
	now := ts.clk.Now().UTC()
	_, err := ts.db.SQL().ExecContext(ctx,
		`INSERT OR IGNORE INTO principals (id, kind, subject, created_at) VALUES (?, 'remote', ?, ?)`,
		principalID, principalID, now.Format(time.RFC3339Nano),
	)
	if err != nil {
		ts.t.Fatalf("seed principal %s: %v", principalID, err)
	}
	pub := ts.publicURL
	if pub == "" {
		pub = "https://mcp.example.test"
	}
	sum := sha256.Sum256([]byte(rawToken))
	hash := hex.EncodeToString(sum[:])
	_, err = ts.db.SQL().ExecContext(ctx, `
		INSERT INTO oauth_tokens (
			token_hash, resource, scope, expires_at, principal_id,
			kind, client_id, family_id, family_expires_at, used_at, revoked_at
		) VALUES (?, ?, ?, ?, ?, 'access', 'test-client', 'fam_test', ?, '', '')
	`,
		hash,
		authserver.ResourceURL(pub),
		authserver.ScopeMCP,
		now.Add(time.Hour).Format(time.RFC3339Nano),
		principalID,
		now.Add(30*24*time.Hour).Format(time.RFC3339Nano),
	)
	if err != nil {
		ts.t.Fatalf("seed oauth token for %s: %v", principalID, err)
	}
}

// endpoint returns the URL of /mcp, starting the httptest server on first use.
func (ts *testServer) endpoint() string {
	ts.t.Helper()
	ts.httpOnce.Do(func() {
		mux := http.NewServeMux()
		if ts.enableRS {
			inner := http.NewServeMux()
			mcpH := transport.NewHTTP(inner, ts.srv)
			pub := ts.publicURL
			if pub == "" {
				pub = "https://mcp.example.test"
			}
			verifier := authserver.NewOpaqueVerifier(ts.db.DB, ts.clk, authserver.ResourceURL(pub), ts.secReg)
			mux.Handle("/mcp", authserver.RSMiddleware(verifier, authserver.PRMURL(pub), mcpH))
		} else {
			transport.NewHTTP(mux, ts.srv)
		}
		if ts.approvalPage != nil {
			mux.Handle("/approve/", ts.approvalPage)
		}
		if ts.sched != nil && ts.db != nil {
			postH := webhook.NewPostHandler(webhook.PostDeps{
				Secrets: webhook.SecretSourceFunc(func(context.Context, webhook.Platform) ([]byte, error) {
					return []byte(ts.webhookSecret), nil
				}),
				Sink:    webhook.NewSink(ts.db.DB, ts.clk, ts.sched, ts.metrics),
				Audit:   ts.auditLog,
				Clock:   ts.clk,
				Metrics: ts.metrics,
			})
			mux.Handle("/webhooks/threads", postH)
		}
		ts.http = httptest.NewServer(mux)
		ts.t.Cleanup(ts.http.Close)
	})
	return ts.http.URL + "/mcp"
}

// baseURL returns the httptest server base URL (ensuring it is started).
func (ts *testServer) baseURL() string {
	ts.t.Helper()
	_ = ts.endpoint()
	return ts.http.URL
}

// approveLink opens approvalURL as principalID using testkit.NewBrowser, submits action ("approve" or "reject"),
// and returns the GET response, POST response, and POST body.
func (ts *testServer) approveLink(approvalURL, principalID, action string) (*http.Response, *http.Response, string) {
	ts.t.Helper()
	if ts.sessions == nil {
		ts.t.Fatal("approveLink requires a Wave 3 server with LinkIssuer/SessionStore")
	}
	ctx := context.Background()
	rawSess, _, err := ts.sessions.Create(ctx, authserver.Principal{ID: principalID, Subject: principalID})
	if err != nil {
		ts.t.Fatalf("sessions.Create(%s): %v", principalID, err)
	}

	targetURL := approvalURL
	if ts.publicURL != "" && strings.HasPrefix(targetURL, strings.TrimRight(ts.publicURL, "/")) {
		targetURL = ts.baseURL() + strings.TrimPrefix(targetURL, strings.TrimRight(ts.publicURL, "/"))
	}

	browser := testkit.NewBrowser(ts.t, testkit.WithHTTPTransport(&cookieInjectRT{
		next:       http.DefaultTransport,
		cookieName: authserver.SessionCookieNameHTTP,
		cookieVal:  rawSess,
	}))
	getResp := browser.Get(targetURL)
	if getResp.StatusCode != http.StatusOK {
		return getResp, nil, string(browser.LastBody())
	}
	form := browser.Form(getResp, "#approval")
	form.Fields.Set("action", action)
	postURL := ts.baseURL() + form.Action
	postResp := browser.PostForm(postURL, form.Fields)
	return getResp, postResp, string(browser.LastBody())
}

type cookieInjectRT struct {
	next       http.RoundTripper
	cookieName string
	cookieVal  string
}

func (c *cookieInjectRT) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.AddCookie(&http.Cookie{Name: c.cookieName, Value: c.cookieVal})
	return c.next.RoundTrip(clone)
}

// recorder keeps the headers of every HTTP round trip of one client.
type recorder struct {
	next   http.RoundTripper
	bearer string
	mu     sync.Mutex
	reqs   []http.Header
	resp   []http.Header
}

func (r *recorder) RoundTrip(req *http.Request) (*http.Response, error) {
	if r.bearer != "" {
		req = req.Clone(req.Context())
		req.Header.Set("Authorization", "Bearer "+r.bearer)
	}
	r.mu.Lock()
	r.reqs = append(r.reqs, req.Header.Clone())
	r.mu.Unlock()
	res, err := r.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.resp = append(r.resp, res.Header.Clone())
	r.mu.Unlock()
	return res, nil
}

// connOpt tunes a client connection.
type connOpt func(*connSpec)

type connSpec struct {
	elicit          func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error)
	manual          bool
	formCap         bool
	urlCap          bool
	resourceUpdated func(string)
	bearerToken     string
}

// withBearerToken attaches Authorization: Bearer <tok> to HTTP requests for this client.
func withBearerToken(tok string) connOpt {
	return func(c *connSpec) { c.bearerToken = tok }
}

// withElicitation installs a form elicitation handler on the client.
func withElicitation(h func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error)) connOpt {
	return func(c *connSpec) { c.elicit = h }
}

// withManualRoundTrips turns the SDK's automatic multi-round-trip middleware off, so the test
// sees the raw input-required result of a 2026-07-28 server and drives the retry itself.
func withManualRoundTrips() connOpt { return func(c *connSpec) { c.manual = true } }

// withFormCapability advertises form elicitation capability on the client (for manual MRTR tests).
func withFormCapability() connOpt { return func(c *connSpec) { c.formCap = true } }

// withURLCapability advertises URL elicitation capability on the client.
func withURLCapability() connOpt { return func(c *connSpec) { c.urlCap = true } }

// withResourceUpdatedHandler registers a callback invoked on notifications/resources/updated.
func withResourceUpdatedHandler(fn func(uri string)) connOpt {
	return func(c *connSpec) { c.resourceUpdated = fn }
}

// conn is one connected client.
type conn struct {
	t      *testing.T
	client *mcp.Client
	cs     *mcp.ClientSession
	rec    *recorder // nil for stdio
	// negotiated is the protocol version the session settled on.
	negotiated string
}

// connect opens a client of the given era over the given transport and registers cleanup.
// httpStateless is modern only and httpStateful is legacy only: the one /mcp endpoint routes
// by era, so a mismatch is a test bug. It fails the test on any error; use tryConnect from
// goroutines other than the test's own.
func connect(t *testing.T, ts *testServer, era string, kind transportKind, opts ...connOpt) *conn {
	t.Helper()
	c, err := tryConnect(t, ts, era, kind, opts...)
	if err != nil {
		t.Fatalf("connect (%s, %s): %v", era, kind, err)
	}
	return c
}

// tryConnect is connect without t.Fatal, so that it is safe to call from other goroutines.
func tryConnect(t *testing.T, ts *testServer, era string, kind transportKind, opts ...connOpt) (*conn, error) {
	t.Helper()
	var spec connSpec
	for _, o := range opts {
		o(&spec)
	}
	if kind == tpHTTPStateless && era != eraModern {
		return nil, fmt.Errorf("harness: %s is for the modern era, got %s", kind, era)
	}
	if kind == tpHTTPStateful && era != eraLegacy {
		return nil, fmt.Errorf("harness: %s is for the legacy era, got %s", kind, era)
	}

	copts := &mcp.ClientOptions{ElicitationHandler: spec.elicit}
	if spec.manual {
		copts.MultiRoundTrip = &mcp.MultiRoundTripOptions{Disabled: true}
	}
	if spec.formCap || spec.urlCap {
		el := &mcp.ElicitationCapabilities{}
		if spec.formCap {
			el.Form = &mcp.FormElicitationCapabilities{}
		}
		if spec.urlCap {
			el.URL = &mcp.URLElicitationCapabilities{}
		}
		copts.Capabilities = &mcp.ClientCapabilities{Elicitation: el}
	}
	if spec.resourceUpdated != nil {
		copts.ResourceUpdatedHandler = func(_ context.Context, req *mcp.ResourceUpdatedNotificationRequest) {
			if req != nil && req.Params != nil {
				spec.resourceUpdated(req.Params.URI)
			}
		}
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "spec-client", Version: "v0.0.0"}, copts)

	ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
	defer cancel()

	c := &conn{t: t, client: client}
	var tr mcp.Transport
	switch kind {
	case tpStdio:
		tr = startStdio(t, ts)
	case tpHTTPStateless, tpHTTPStateful:
		c.rec = &recorder{next: http.DefaultTransport, bearer: spec.bearerToken}
		tr = &mcp.StreamableClientTransport{
			Endpoint:             ts.endpoint(),
			HTTPClient:           &http.Client{Transport: c.rec},
			DisableStandaloneSSE: spec.resourceUpdated == nil,
		}
	default:
		return nil, fmt.Errorf("harness: unknown transport %q", kind)
	}

	cs, err := client.Connect(ctx, tr, &mcp.ClientSessionOptions{ProtocolVersion: era})
	if err != nil {
		return nil, err
	}
	t.Cleanup(func() { _ = cs.Close() })
	c.cs = cs
	if ir := cs.InitializeResult(); ir != nil {
		c.negotiated = ir.ProtocolVersion
	}
	return c, nil
}

// startStdio serves ts over two io.Pipe pairs and returns the client end. Cleanup waits for
// ServeStdio to return nil after the client closed its writer.
func startStdio(t *testing.T, ts *testServer) mcp.Transport {
	t.Helper()
	serverIn, clientOut := io.Pipe()
	clientIn, serverOut := io.Pipe()

	done := make(chan error, 1)
	go func() {
		done <- transport.ServeStdio(context.Background(), ts.srv, serverIn, serverOut)
	}()

	// Registered before the caller's cs.Close cleanup, so it runs after it (LIFO).
	t.Cleanup(func() {
		_ = clientOut.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("ServeStdio returned %v after the client closed, want nil", err)
			}
		case <-time.After(opTimeout):
			t.Errorf("ServeStdio did not return within %s after the client closed", opTimeout)
		}
		_ = serverOut.Close()
		_ = clientIn.Close()
	})
	return &mcp.IOTransport{Reader: clientIn, Writer: clientOut}
}

func opCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
	t.Cleanup(cancel)
	return ctx
}

func (c *conn) subscribe(uri string) {
	c.t.Helper()
	if err := mcptest.Subscribe(opCtx(c.t), c.client, c.cs, uri); err != nil {
		c.t.Fatalf("Subscribe(%s): %v", uri, err)
	}
}

// listNames returns the sorted tool names of tools/list.
func (c *conn) listNames() []string {
	c.t.Helper()
	res, err := c.cs.ListTools(opCtx(c.t), nil)
	if err != nil {
		c.t.Fatalf("tools/list: %v", err)
	}
	names := make([]string, 0, len(res.Tools))
	for _, tl := range res.Tools {
		names = append(names, tl.Name)
	}
	sort.Strings(names)
	return names
}

// call invokes a tool and fails the test on a transport or JSON-RPC error.
func (c *conn) call(name string, args any) *mcp.CallToolResult {
	c.t.Helper()
	res, err := c.cs.CallTool(opCtx(c.t), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		c.t.Fatalf("tools/call %s: %v", name, err)
	}
	return res
}

// structured returns structuredContent as a generic JSON value (map[string]any for objects).
func structured(t *testing.T, res *mcp.CallToolResult) map[string]any {
	t.Helper()
	b, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("marshal structuredContent: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("structuredContent is not a JSON object: %s", b)
	}
	return m
}

// sessionHeaders returns the Mcp-Session-Id values of all responses and all requests seen.
func (c *conn) sessionHeaders() (resp, req []string) {
	c.t.Helper()
	if c.rec == nil {
		c.t.Fatal("harness: sessionHeaders on a stdio connection")
	}
	c.rec.mu.Lock()
	defer c.rec.mu.Unlock()
	for _, h := range c.rec.resp {
		resp = append(resp, h.Get("Mcp-Session-Id"))
	}
	for _, h := range c.rec.reqs {
		req = append(req, h.Get("Mcp-Session-Id"))
	}
	return resp, req
}

// eventually polls cond every 5ms until it holds or the deadline passes. It is the only wait
// the tests use: it polls a condition, it never sleeps for a fixed time.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.NewTimer(opTimeout)
	defer deadline.Stop()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		if cond() {
			return
		}
		select {
		case <-deadline.C:
			t.Fatalf("timed out waiting for: %s", what)
		case <-tick.C:
		}
	}
}

// ---- probe tools ----------------------------------------------------------------------

var emptyObjectSchema = map[string]any{
	"type":                 "object",
	"properties":           map[string]any{},
	"additionalProperties": false,
}

// writeProbe is the extra tool spec_write_probe: class write in toolset threads.write.
func writeProbe() (tools.Entry, mcpserver.Handler) {
	e := tools.Entry{
		Name:        "spec_write_probe",
		Toolset:     "threads.write",
		Class:       tools.ClassWrite,
		Description: "Spec probe of class write.",
		InputSchema: emptyObjectSchema,
	}
	h := func(context.Context, mcpserver.Call) (mcpserver.Reply, error) {
		return mcpserver.Result{Text: "ok", Structured: map[string]any{"ok": true}}, nil
	}
	return e, h
}

// confirmProbe is the extra tool spec_confirm_probe. Round one asks the human a form with one
// boolean "approve" and carries state "probe-state-1". Round two answers {"approved": bool}.
type confirmProbe struct {
	mu    sync.Mutex
	calls []mcpserver.Call
}

const (
	probeMessage = "Approve the probe?"
	probeState   = "probe-state-1"
)

func (p *confirmProbe) entry() tools.Entry {
	return tools.Entry{
		Name:        "spec_confirm_probe",
		Toolset:     "threads.write",
		Class:       tools.ClassWrite,
		Description: "Spec probe that asks for a confirmation.",
		InputSchema: emptyObjectSchema,
	}
}

func (p *confirmProbe) handler(_ context.Context, c mcpserver.Call) (mcpserver.Reply, error) {
	p.mu.Lock()
	p.calls = append(p.calls, c)
	p.mu.Unlock()
	if c.Responses == nil {
		return mcpserver.NeedInput{
			Form: mcpserver.Form{
				Message: probeMessage,
				Schema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"approve": map[string]any{"type": "boolean", "title": "Approve"},
					},
					"required": []any{"approve"},
				},
			},
			State: probeState,
		}, nil
	}
	approved := c.Responses.Action == "accept" && c.Responses.Content["approve"] == true
	return mcpserver.Result{
		Text:       "probe done",
		Structured: map[string]any{"approved": approved},
	}, nil
}

func (p *confirmProbe) snapshot() []mcpserver.Call {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]mcpserver.Call(nil), p.calls...)
}

// withConfirmProbe registers a fresh probe on the server and returns it.
func withConfirmProbe() (serverOpt, *confirmProbe) {
	p := &confirmProbe{}
	return withExtraTool(p.entry(), p.handler), p
}

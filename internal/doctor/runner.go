package doctor

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/authserver"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
	"github.com/salacoste/threads-instagram-mcp/internal/media/transcode"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
)

// Runner executes the full suite of doctor health checks with injected dependencies.
type Runner struct {
	deps            Deps
	checkFilter     string
	appReviewProber AppReviewScopeProber
}

// New constructs a Runner with deps and optional RunnerOption overrides.
func New(deps Deps, opts ...RunnerOption) *Runner {
	if deps.Clock == nil {
		deps.Clock = clock.Real{}
	}
	if strings.TrimSpace(deps.PrincipalID) == "" {
		deps.PrincipalID = "local"
	}
	if deps.Secrets == nil {
		deps.Secrets = obs.DefaultRegistry()
	}
	r := &Runner{deps: deps}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	return r
}

// Run executes all health checks (or a single check when filter is a specific check name)
// and returns a redacted Report.
func (r *Runner) Run(ctx context.Context, filter string) Report {
	f := strings.ToLower(strings.TrimSpace(filter))
	if f == "" && r.checkFilter != "" {
		f = strings.ToLower(strings.TrimSpace(r.checkFilter))
	}
	runAll := f == "" || f == "all"
	runAppReview := f == "app-review" || f == "app_review"
	runIntel := f == "intel"

	mode := strings.TrimSpace(r.deps.Config.Mode)
	if mode == "" {
		mode = "local"
	}

	var checks []Check
	configFailed := false
	kekFailed := false
	storeFailed := false

	// 1. config
	if runAll || f == "config" {
		c := r.checkConfig()
		checks = append(checks, c)
		if c.Status == StatusFail {
			configFailed = true
		}
	}

	// 2. kek
	if runAll || f == "kek" {
		if runAll && configFailed {
			checks = append(checks, skippedCheck("kek", "config invalid"))
			kekFailed = true
		} else {
			c := r.checkKEK(ctx)
			checks = append(checks, c)
			if c.Status == StatusFail {
				kekFailed = true
			}
		}
	}

	// 3. store
	if runAll || f == "store" {
		if runAll && configFailed {
			checks = append(checks, skippedCheck("store", "config invalid"))
			storeFailed = true
		} else {
			c := r.checkStore(ctx)
			checks = append(checks, c)
			if c.Status == StatusFail {
				storeFailed = true
			}
		}
	}

	// 4. accounts
	var connectedAccounts []accounts.Account
	accountsLoaded := false
	if runAll || runAppReview || runIntel || f == "accounts" || f == "tokens_grant" || f == "quota_breakers" {
		if !configFailed && !storeFailed && r.deps.DB != nil {
			reg := accounts.NewRegistry(
				r.deps.DB,
				nil,
				r.deps.Clock,
				nil,
				accounts.WithRequiredToolsets(r.deps.Config.Toolsets),
			)
			if list, err := reg.List(ctx, r.deps.PrincipalID); err == nil {
				connectedAccounts = list
				accountsLoaded = true
			}
		}
	}

	if runAll || f == "accounts" {
		switch {
		case runAll && configFailed:
			checks = append(checks, skippedCheck("accounts", "config invalid"))
		case storeFailed || r.deps.DB == nil:
			checks = append(checks, skippedCheck("accounts", "store unavailable"))
		default:
			checks = append(checks, r.checkAccounts(ctx, connectedAccounts, accountsLoaded)...)
		}
	}

	// 5. tokens_grant
	if runAll || f == "tokens_grant" {
		switch {
		case runAll && configFailed:
			checks = append(checks, skippedCheck("tokens_grant", "config invalid"))
		case storeFailed || r.deps.DB == nil:
			checks = append(checks, skippedCheck("tokens_grant", "store unavailable"))
		case runAll && kekFailed:
			checks = append(checks, skippedCheck("tokens_grant", "kek unavailable"))
		default:
			checks = append(checks, r.checkTokensGrant(connectedAccounts)...)
		}
	}

	// 6. media
	if runAll || f == "media" {
		if runAll && configFailed {
			checks = append(checks, skippedCheck("media", "config invalid"))
		} else {
			checks = append(checks, r.checkMedia(ctx, mode)...)
		}
	}

	// 7. quota_breakers
	if runAll || f == "quota_breakers" {
		switch {
		case runAll && configFailed:
			checks = append(checks, skippedCheck("quota_breakers", "config invalid"))
		case storeFailed || r.deps.DB == nil:
			checks = append(checks, skippedCheck("quota_breakers", "store unavailable"))
		default:
			checks = append(checks, r.checkQuotaBreakers(ctx, connectedAccounts)...)
		}
	}

	// 8. audit_chain
	if runAll || f == "audit_chain" {
		switch {
		case runAll && configFailed:
			checks = append(checks, skippedCheck("audit_chain", "config invalid"))
		case storeFailed || r.deps.DB == nil:
			checks = append(checks, skippedCheck("audit_chain", "store unavailable"))
		default:
			checks = append(checks, r.checkAuditChain(ctx))
		}
	}

	// 9. remote_security
	if runAll || f == "remote_security" {
		if runAll && configFailed {
			checks = append(checks, skippedCheck("remote_security", "config invalid"))
		} else {
			checks = append(checks, r.checkRemoteSecurity(ctx, mode))
		}
	}

	// 10. app_review (opt-in via --check=app-review / CheckFilter)
	if runAppReview {
		switch {
		case storeFailed || r.deps.DB == nil:
			checks = append(checks, skippedCheck("app_review", "store unavailable"))
		default:
			checks = append(checks, r.checkAppReview(ctx, connectedAccounts, accountsLoaded)...)
		}
	}

	// 11. intel (opt-in via --check=intel / CheckFilter)
	if runIntel {
		switch {
		case storeFailed || r.deps.DB == nil:
			checks = append(checks, skippedCheck("intel", "store unavailable"))
		default:
			checks = append(checks, r.CheckIntel(ctx, connectedAccounts, accountsLoaded)...)
		}
	}

	rep := Report{
		Version: ReportVersion,
		Mode:    mode,
		OK:      true,
		Checks:  checks,
	}
	for _, c := range checks {
		switch c.Status {
		case StatusFail:
			rep.OK = false
		case StatusWarn:
			rep.HasWarnings = true
		case StatusOK, StatusSkip:
		}
	}

	return redactReport(rep, r.deps.Secrets)
}

func skippedCheck(name, reason string) Check {
	return Check{
		Name:    name,
		Status:  StatusSkip,
		Code:    CodeCheckSkipped,
		Message: "skipped: " + reason,
	}
}

func (r *Runner) checkConfig() Check {
	if r.deps.ConfigErr != nil {
		hint := "fix invalid configuration keys or flags and verify with 'config show'"
		if r.deps.ConfigFile != "" {
			hint = fmt.Sprintf("edit %s: %v", r.deps.ConfigFile, r.deps.ConfigErr)
		}
		return Check{
			Name:    "config",
			Status:  StatusFail,
			Code:    CodeConfigInvalid,
			Message: r.deps.ConfigErr.Error(),
			Hint:    hint,
		}
	}

	mode := strings.TrimSpace(r.deps.Config.Mode)
	if mode == "" {
		mode = "local"
	}
	switch mode {
	case "local", "daemon", "remote":
	default:
		return Check{
			Name:    "config",
			Status:  StatusFail,
			Code:    CodeConfigInvalid,
			Message: fmt.Sprintf("invalid mode %q", mode),
			Hint:    "use one of: local, daemon, remote",
		}
	}

	logLevel := strings.TrimSpace(r.deps.Config.LogLevel)
	if logLevel == "" {
		logLevel = "info"
	}
	switch logLevel {
	case "debug", "info", "warn", "error":
	default:
		return Check{
			Name:    "config",
			Status:  StatusFail,
			Code:    CodeConfigInvalid,
			Message: fmt.Sprintf("invalid log_level %q", logLevel),
			Hint:    "use one of: debug, info, warn, error",
		}
	}

	if mode == "remote" && strings.TrimSpace(r.deps.Config.PublicURL) == "" {
		return Check{
			Name:    "config",
			Status:  StatusFail,
			Code:    CodeConfigInvalid,
			Message: "public_url is required when mode is remote",
			Hint:    "set --public-url=https://... or public_url in config when mode is remote",
		}
	}

	disabled := append([]string(nil), r.deps.Config.Policy.DisabledActions...)
	if disabled == nil {
		disabled = []string{}
	}

	var msgParts []string
	msgParts = append(msgParts, "mode="+mode, "log_level="+logLevel)
	if r.deps.Config.DryRun {
		msgParts = append(msgParts, "dry_run=true")
	}
	if len(disabled) > 0 {
		msgParts = append(msgParts, "disabled_actions="+strings.Join(disabled, ","))
	}

	return Check{
		Name:    "config",
		Status:  StatusOK,
		Code:    CodeConfigOK,
		Message: fmt.Sprintf("configuration valid (%s)", strings.Join(msgParts, ", ")),
		Details: map[string]any{
			"mode":             mode,
			"log_level":        logLevel,
			"dry_run":          r.deps.Config.DryRun,
			"disabled_actions": disabled,
		},
	}
}

func (r *Runner) checkKEK(ctx context.Context) Check {
	if path := strings.TrimSpace(r.deps.KEKFilePath); path != "" {
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() && info.Mode().Perm() != 0o600 {
			return Check{
				Name:    "kek",
				Status:  StatusFail,
				Code:    CodeKEKPermissions,
				Message: fmt.Sprintf("KEK file permissions are %04o, must be 0600", info.Mode().Perm()),
				Hint:    "run chmod 600 on the KEK file",
			}
		}
	}

	if r.deps.KEK == nil {
		return Check{
			Name:    "kek",
			Status:  StatusFail,
			Code:    CodeKEKUnavailable,
			Message: "no KEK provider configured",
			Hint:    "configure a KEK via OS keyring (threads-instagram-mcp/kek), THREADS_INSTAGRAM_MCP_KEK env var, or a chmod 0600 KEK file",
		}
	}

	kekID, key, err := r.deps.KEK.KEK(ctx)
	clear(key)
	if err != nil {
		code := CodeKEKUnavailable
		hint := "configure a KEK via OS keyring (threads-instagram-mcp/kek), THREADS_INSTAGRAM_MCP_KEK env var, or a chmod 0600 KEK file"
		if strings.Contains(strings.ToLower(err.Error()), "0600") {
			code = CodeKEKPermissions
			hint = "run chmod 600 on the KEK file"
		}
		return Check{
			Name:    "kek",
			Status:  StatusFail,
			Code:    code,
			Message: err.Error(),
			Hint:    hint,
		}
	}

	if r.deps.DB != nil {
		mismatched, checkErr := countMismatchedKEKRows(ctx, r.deps.DB.SQL(), kekID)
		if checkErr == nil && mismatched > 0 {
			return Check{
				Name:    "kek",
				Status:  StatusFail,
				Code:    CodeKEKMismatch,
				Message: fmt.Sprintf("active KEK does not match %d encrypted record(s) in database", mismatched),
				Hint:    "restore the KEK used to seal existing records or run 'keys rotate'",
				Details: map[string]any{
					"active_kek_id":   kekID,
					"mismatched_rows": mismatched,
				},
			}
		}
	}

	return Check{
		Name:    "kek",
		Status:  StatusOK,
		Code:    CodeKEKOK,
		Message: "KEK provider available",
		Details: map[string]any{
			"kek_id": kekID,
		},
	}
}

func countMismatchedKEKRows(ctx context.Context, db *sql.DB, activeKEKID string) (int, error) {
	if db == nil {
		return 0, nil
	}
	total := 0
	for _, q := range []string{
		`SELECT COUNT(*) FROM tokens WHERE kek_id != '' AND kek_id != ?`,
		`SELECT COUNT(*) FROM vault_items WHERE kek_id != '' AND kek_id != ?`,
	} {
		var n int
		if err := db.QueryRowContext(ctx, q, activeKEKID).Scan(&n); err != nil {
			// Table may not exist yet if migrations have not run.
			continue
		}
		total += n
	}
	return total, nil
}

func (r *Runner) checkStore(ctx context.Context) Check {
	if r.deps.DBErr != nil {
		return Check{
			Name:    "store",
			Status:  StatusFail,
			Code:    CodeStoreUnavailable,
			Message: fmt.Sprintf("cannot open SQLite store: %v", r.deps.DBErr),
			Hint:    "verify --db-path exists, is writable, and is a valid SQLite database",
		}
	}
	if r.deps.DB == nil || r.deps.DB.SQL() == nil {
		return Check{
			Name:    "store",
			Status:  StatusFail,
			Code:    CodeStoreUnavailable,
			Message: "SQLite store not initialized",
			Hint:    "provide a valid --db-path",
		}
	}
	sqlDB := r.deps.DB.SQL()
	if err := sqlDB.PingContext(ctx); err != nil {
		return Check{
			Name:    "store",
			Status:  StatusFail,
			Code:    CodeStoreUnavailable,
			Message: fmt.Sprintf("SQLite ping failed: %v", err),
			Hint:    "verify --db-path is accessible and not corrupted",
		}
	}

	isPostgres := r.deps.DB.Dialect() == "postgres"
	var schemaVer int64
	verQuery := `SELECT COALESCE(MAX(version_id), 0) FROM goose_db_version WHERE is_applied = 1`
	if isPostgres {
		verQuery = `SELECT COALESCE(MAX(version_id), 0) FROM goose_db_version WHERE is_applied = TRUE`
	}
	err := sqlDB.QueryRowContext(ctx, verQuery).Scan(&schemaVer)
	if err != nil || schemaVer <= 0 {
		return Check{
			Name:    "store",
			Status:  StatusFail,
			Code:    CodeStoreMigrationsPending,
			Message: "database migrations have not been applied",
			Hint:    "run migrations by opening the database with a standard CLI or server command",
		}
	}

	tableQuery := `SELECT name FROM sqlite_master WHERE type='table' AND name=?`
	if isPostgres {
		tableQuery = `SELECT tablename FROM pg_tables WHERE schemaname = current_schema() AND tablename = ?`
	}
	for _, tbl := range []string{"accounts", "tokens", "audit_log", "quota_ledger"} {
		var found string
		qErr := sqlDB.QueryRowContext(ctx, tableQuery, tbl).Scan(&found)
		if qErr != nil || found != tbl {
			return Check{
				Name:    "store",
				Status:  StatusFail,
				Code:    CodeStoreMigrationsPending,
				Message: fmt.Sprintf("required table %q missing from database", tbl),
				Hint:    "run migrations to update the database schema",
				Details: map[string]any{"missing_table": tbl, "schema_version": schemaVer},
			}
		}
	}

	if isPostgres {
		return Check{
			Name:    "store",
			Status:  StatusOK,
			Code:    CodeStoreOK,
			Message: fmt.Sprintf("Postgres store healthy (schema_version=%d)", schemaVer),
			Details: map[string]any{
				"dialect":        "postgres",
				"schema_version": schemaVer,
			},
		}
	}

	var journalMode string
	if jmErr := sqlDB.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&journalMode); jmErr == nil {
		jmLower := strings.ToLower(strings.TrimSpace(journalMode))
		if jmLower != "wal" && jmLower != "memory" {
			return Check{
				Name:    "store",
				Status:  StatusWarn,
				Code:    CodeStoreNotWAL,
				Message: fmt.Sprintf("SQLite journal_mode is %q, expected wal", journalMode),
				Hint:    "enable WAL journal mode (PRAGMA journal_mode=WAL)",
				Details: map[string]any{"journal_mode": journalMode, "schema_version": schemaVer},
			}
		}
	}

	return Check{
		Name:    "store",
		Status:  StatusOK,
		Code:    CodeStoreOK,
		Message: fmt.Sprintf("SQLite store healthy (journal_mode=%s, schema_version=%d)", journalMode, schemaVer),
		Details: map[string]any{
			"journal_mode":   journalMode,
			"schema_version": schemaVer,
		},
	}
}

func (r *Runner) checkAccounts(_ context.Context, accts []accounts.Account, loaded bool) []Check {
	if !loaded {
		return []Check{{
			Name:    "accounts",
			Status:  StatusFail,
			Code:    CodeStoreUnavailable,
			Message: "failed to list connected accounts",
			Hint:    "verify database migrations and integrity",
		}}
	}
	if len(accts) == 0 {
		return []Check{{
			Name:    "accounts",
			Status:  StatusWarn,
			Code:    CodeAccountsNone,
			Message: "no connected accounts",
			Hint:    "run 'threads-instagram-mcp accounts import' or connect an account via OAuth",
		}}
	}

	var issues []Check
	for _, a := range accts {
		switch a.Status {
		case accounts.StatusReauthRequired:
			issues = append(issues, Check{
				Name:    "accounts",
				Status:  StatusFail,
				Code:    CodeAccountReauthRequired,
				Message: fmt.Sprintf("account @%s requires reauthentication", a.Handle),
				Hint:    fmt.Sprintf("reconnect @%s via OAuth or import a fresh token", a.Handle),
				Details: map[string]any{"account": a.Handle, "status": a.Status},
			})
		case accounts.StatusIneligible:
			issues = append(issues, Check{
				Name:    "accounts",
				Status:  StatusFail,
				Code:    CodeAccountIneligible,
				Message: fmt.Sprintf("account @%s is ineligible for Threads API access", a.Handle),
				Hint:    fmt.Sprintf("ensure @%s is a public profile owned by a user 18+", a.Handle),
				Details: map[string]any{"account": a.Handle, "status": a.Status},
			})
		case accounts.StatusActive, accounts.StatusDisconnected:
		default:
		}
		if len(a.MissingScopes) > 0 {
			missing := append([]string(nil), a.MissingScopes...)
			sort.Strings(missing)
			issues = append(issues, Check{
				Name:    "accounts",
				Status:  StatusFail,
				Code:    CodeScopeMissing,
				Message: fmt.Sprintf("account @%s missing required scopes: %s", a.Handle, strings.Join(missing, ", ")),
				Hint:    fmt.Sprintf("add the listed scopes in your Meta App and reconnect @%s", a.Handle),
				Details: map[string]any{"account": a.Handle, "missing_scopes": missing},
			})
		}
	}

	if len(issues) == 0 {
		return []Check{{
			Name:    "accounts",
			Status:  StatusOK,
			Code:    CodeAccountsOK,
			Message: fmt.Sprintf("%d connected account(s) healthy", len(accts)),
			Details: map[string]any{"count": len(accts)},
		}}
	}
	return issues
}

func (r *Runner) checkTokensGrant(accts []accounts.Account) []Check {
	if len(accts) == 0 {
		return []Check{skippedCheck("tokens_grant", "no connected accounts")}
	}

	now := r.deps.Clock.Now().UTC()
	var findings []Check

	for _, a := range accts {
		if !a.TokenExpiresAt.IsZero() {
			tc := ClassifyTokenExpiry(now, a.Handle, a.TokenExpiresAt)
			if tc.Status != StatusOK {
				findings = append(findings, tc)
			}
		}
		if !a.GrantExpiresAt.IsZero() {
			gc := ClassifyGrant(now, a.Handle, a.GrantExpiresAt)
			if gc.Status != StatusOK {
				findings = append(findings, gc)
			}
		}
		if w, ok := accounts.Rule2027Warning(a, now); ok {
			findings = append(findings, Check{
				Name:    "tokens_grant",
				Status:  StatusWarn,
				Code:    CodeRule2027Public18,
				Message: w.Message,
				Hint:    w.Hint,
				Details: w.Details,
			})
		}
	}

	if len(findings) == 0 {
		return []Check{{
			Name:    "tokens_grant",
			Status:  StatusOK,
			Code:    CodeTokensGrantOK,
			Message: "all tokens and data-access grants healthy",
		}}
	}
	return findings
}

func (r *Runner) checkMedia(ctx context.Context, mode string) []Check {
	out := []Check{r.checkMediaHost(ctx)}
	if r.deps.Transcoder != nil {
		out = append(out, r.checkMediaFFmpeg(ctx, mode))
	}
	return out
}

func (r *Runner) checkMediaFFmpeg(ctx context.Context, mode string) Check {
	info := transcode.DiagnosticsSummary(ctx, r.deps.Transcoder, mode)
	details := map[string]any{
		"ffmpeg_available":  info.FFmpegAvailable,
		"ffprobe_available": info.FFprobeAvailable,
		"pdf_export":        info.PDFExport,
	}
	if info.FFmpegVersion != "" {
		details["ffmpeg_version"] = info.FFmpegVersion
	}
	if len(info.Encoders) > 0 {
		details["encoders"] = info.Encoders
	}
	if info.PreferredEncoder != "" {
		details["preferred_encoder"] = info.PreferredEncoder
	}
	if info.DisabledReason != "" {
		details["disabled_reason"] = info.DisabledReason
	}
	if info.FFmpegAvailable {
		msg := fmt.Sprintf("optional ffmpeg/ffprobe available (encoder=%s)", info.PreferredEncoder)
		if info.FFmpegVersion != "" {
			msg = fmt.Sprintf("optional ffmpeg %s available (encoder=%s)", info.FFmpegVersion, info.PreferredEncoder)
		}
		return Check{
			Name:    "media",
			Status:  StatusOK,
			Code:    CodeMediaFFmpegOK,
			Message: msg,
			Details: details,
		}
	}
	msg := "optional ffmpeg/ffprobe not available (pure-Go validation and built-in PDF export remain active)"
	if info.DisabledReason != "" {
		msg = fmt.Sprintf("optional ffmpeg/ffprobe unavailable (%s); pure-Go validation and built-in PDF export remain active", info.DisabledReason)
	}
	return Check{
		Name:    "media",
		Status:  StatusWarn,
		Code:    CodeMediaFFmpegMissing,
		Message: msg,
		Hint:    "install ffmpeg and ffprobe (or configure --ffmpeg-path) to enable optional media_prepare_video and media_extract_cover",
		Details: details,
	}
}

func (r *Runner) checkMediaHost(ctx context.Context) Check {
	var rep media.DoctorReport
	switch {
	case r.deps.MediaReport != nil:
		rep = *r.deps.MediaReport
	case r.deps.MediaHost != nil:
		rep = media.DoctorCheck(ctx, r.deps.MediaHost, r.deps.MediaProber)
		if r.deps.MediaURL != "" && rep.URLMode == "" {
			rep.URLMode = r.deps.MediaURL
			rep.Recommendation = media.Recommendation(rep.Host, rep.URLMode, &rep.Probe)
		}
	default:
		return Check{
			Name:    "media",
			Status:  StatusOK,
			Code:    CodeMediaOK,
			Message: "media host disabled (none)",
			Details: map[string]any{"host": "none"},
		}
	}

	if rep.OK {
		details := map[string]any{"host": rep.Host}
		if rep.Probe.Status > 0 {
			details["status"] = rep.Probe.Status
		}
		if rep.Probe.ContentType != "" {
			details["content_type"] = rep.Probe.ContentType
		}
		return Check{
			Name:    "media",
			Status:  StatusOK,
			Code:    CodeMediaOK,
			Message: fmt.Sprintf("media host %s reachable", rep.Host),
			Details: details,
		}
	}

	if !rep.StageOK {
		hint := rep.Recommendation
		if hint == "" {
			hint = "check media host configuration, credentials, and --public-url"
		}
		return Check{
			Name:    "media",
			Status:  StatusFail,
			Code:    CodeMediaStageFailed,
			Message: fmt.Sprintf("media staging failed on %s: %s", rep.Host, rep.StageError),
			Hint:    hint,
			Details: map[string]any{"host": rep.Host},
		}
	}

	hint := rep.Recommendation
	if hint == "" {
		hint = "ensure the media URL returns HTTP 200 without redirects"
	}
	return Check{
		Name:    "media",
		Status:  StatusFail,
		Code:    CodeMediaProbeFailed,
		Message: fmt.Sprintf("media probe failed on %s (reason=%s status=%d)", rep.Host, rep.Probe.Reason, rep.Probe.Status),
		Hint:    hint,
		Details: map[string]any{
			"host":   rep.Host,
			"reason": rep.Probe.Reason,
			"status": rep.Probe.Status,
		},
	}
}

func (r *Runner) checkQuotaBreakers(ctx context.Context, accts []accounts.Account) []Check {
	if len(accts) == 0 {
		return []Check{skippedCheck("quota_breakers", "no connected accounts")}
	}

	ledger := quota.NewLedger(r.deps.DB, r.deps.Clock, nil, nil)
	breaker := quota.NewBreaker(r.deps.DB, ledger, r.deps.Clock, nil, r.deps.BreakerConfig)
	guard := quota.NewGuard(r.deps.DB, ledger, nil, r.deps.Clock, quota.GuardConfig{}, quota.WithBreaker(breaker))

	buckets := []domain.Bucket{
		domain.BucketDeletes,
		domain.BucketKeywordSearch,
		domain.BucketLocationSearch,
		domain.BucketPosts,
		domain.BucketReplies,
	}
	writeBuckets := []domain.Bucket{
		domain.BucketPosts,
		domain.BucketReplies,
		domain.BucketDeletes,
	}

	var findings []Check
	for _, a := range accts {
		st, err := guard.Status(ctx, a.ID)
		if err != nil {
			findings = append(findings, Check{
				Name:    "quota_breakers",
				Status:  StatusFail,
				Code:    CodeStoreUnavailable,
				Message: fmt.Sprintf("failed to inspect quota for @%s: %v", a.Handle, err),
				Hint:    "verify SQLite database integrity",
				Details: map[string]any{"account": a.Handle},
			})
			continue
		}

		for _, b := range buckets {
			bs, ok := st.Buckets[b]
			if !ok {
				continue
			}
			used := bs.Limit - bs.EffectiveRem
			if used < 0 {
				used = 0
			}
			qc := ClassifyQuota(a.Handle, string(b), used, bs.Limit, bs.ResetsAt)
			if qc.Status != StatusOK {
				findings = append(findings, qc)
			}
		}

		hourlyReported := false
		for _, wb := range writeBuckets {
			bst, bErr := breaker.Status(ctx, a.ID, wb)
			if bErr != nil || !bst.Open {
				continue
			}
			if bst.Reason == "max_writes_per_hour" {
				if hourlyReported {
					continue
				}
				hourlyReported = true
			}
			count := bst.HourlyCount
			limit := bst.HourlyLimit
			if bst.Reason == "daily_soft" {
				count = bst.DailyCount
				limit = bst.DailySoftLimit
			}
			resetStr := ""
			if !bst.ResetsAt.IsZero() {
				resetStr = bst.ResetsAt.UTC().Format(time.RFC3339)
			}
			hint := fmt.Sprintf("run 'threads-instagram-mcp breaker reset --account=%s'", a.Handle)
			if resetStr != "" {
				hint = fmt.Sprintf("wait until %s or run 'threads-instagram-mcp breaker reset --account=%s'", resetStr, a.Handle)
			}
			details := map[string]any{
				"account": a.Handle,
				"bucket":  string(wb),
				"reason":  bst.Reason,
				"count":   count,
				"limit":   limit,
			}
			if resetStr != "" {
				details["resets_at"] = resetStr
			}
			findings = append(findings, Check{
				Name:    "quota_breakers",
				Status:  StatusFail,
				Code:    CodeBreakerOpen,
				Message: fmt.Sprintf("write circuit breaker open for @%s (%s: %d/%d)", a.Handle, bst.Reason, count, limit),
				Hint:    hint,
				Details: details,
			})
		}
	}

	if len(findings) == 0 {
		return []Check{{
			Name:    "quota_breakers",
			Status:  StatusOK,
			Code:    CodeQuotaOK,
			Message: "quotas and write circuit breakers healthy",
		}}
	}
	return findings
}

func (r *Runner) checkAuditChain(ctx context.Context) Check {
	entries, firstBad, err := audit.Verify(ctx, r.deps.DB)
	if err != nil {
		return Check{
			Name:    "audit_chain",
			Status:  StatusFail,
			Code:    CodeAuditChainError,
			Message: fmt.Sprintf("audit chain verification failed: %v", err),
			Hint:    "check SQLite database integrity and permissions",
		}
	}
	if firstBad != 0 {
		return Check{
			Name:    "audit_chain",
			Status:  StatusFail,
			Code:    CodeAuditChainBroken,
			Message: fmt.Sprintf("audit hash chain broken at seq %d", firstBad),
			Hint:    fmt.Sprintf("investigate tampering in audit_log starting at first_bad_seq=%d", firstBad),
			Details: map[string]any{
				"entries_verified": entries,
				"first_bad_seq":    firstBad,
			},
		}
	}
	return Check{
		Name:    "audit_chain",
		Status:  StatusOK,
		Code:    CodeAuditChainOK,
		Message: fmt.Sprintf("audit hash chain intact (%d entries)", entries),
		Details: map[string]any{
			"entries": entries,
		},
	}
}

func (r *Runner) checkRemoteSecurity(ctx context.Context, mode string) Check {
	if mode != "remote" {
		return Check{
			Name:    "remote_security",
			Status:  StatusSkip,
			Code:    CodeRemoteSecuritySkipped,
			Message: "skipped: remote security check applies only in remote mode",
		}
	}

	var doer HTTPDoer
	if r.deps.CheckPublicURLReachable {
		doer = r.deps.HTTPClient
	}
	urlCheck := CheckPublicURL(ctx, mode, r.deps.Config.PublicURL, r.deps.AllowInsecurePublicURL, doer)
	if urlCheck.Status != StatusOK {
		return urlCheck
	}

	allowInsecure := r.deps.AllowInsecurePublicURL
	if !allowInsecure && strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.deps.Config.PublicURL)), "http://") {
		// CheckPublicURL already verified loopback when allowInsecure was false.
		allowInsecure = true
	}

	err := authserver.ValidateRemoteStartup(ctx, authserver.RemoteStartupConfig{
		Mode:                   mode,
		PublicURL:              r.deps.Config.PublicURL,
		AllowInsecurePublicURL: allowInsecure,
	}, r.deps.KEK)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return Check{
				Name:    "remote_security",
				Status:  StatusFail,
				Code:    CodeRemoteKEKMissing,
				Message: err.Error(),
				Hint:    "configure a KEK provider before running in remote mode",
			}
		}
		if strings.Contains(strings.ToLower(err.Error()), "kek") {
			return Check{
				Name:    "remote_security",
				Status:  StatusFail,
				Code:    CodeRemoteKEKMissing,
				Message: err.Error(),
				Hint:    "configure a KEK provider before running in remote mode",
			}
		}
		return Check{
			Name:    "remote_security",
			Status:  StatusFail,
			Code:    CodePublicURLNotHTTPS,
			Message: err.Error(),
			Hint:    "use an https:// --public-url in remote mode",
		}
	}

	return Check{
		Name:    "remote_security",
		Status:  StatusOK,
		Code:    CodeRemoteSecurityOK,
		Message: "remote security requirements satisfied (HTTPS public_url and KEK available)",
		Details: map[string]any{
			"public_url": strings.TrimSpace(r.deps.Config.PublicURL),
		},
	}
}

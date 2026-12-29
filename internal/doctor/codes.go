package doctor

import "sort"

// Stable doctor check codes (NFR-OBS-3). Every code is frozen in spec/testdata/doctor_codes.golden.json.
const (
	// Check: config
	CodeConfigOK      = "config_ok"
	CodeConfigInvalid = "config_invalid"

	// Check: kek
	CodeKEKOK          = "kek_ok"
	CodeKEKUnavailable = "kek_unavailable"
	CodeKEKMismatch    = "kek_mismatch"
	CodeKEKPermissions = "kek_permissions"

	// Check: store
	CodeStoreOK                = "store_ok"
	CodeStoreUnavailable       = "store_unavailable"
	CodeStoreNotWAL            = "store_not_wal"
	CodeStoreMigrationsPending = "store_migrations_pending"

	// Check: accounts
	CodeAccountsOK            = "accounts_ok"
	CodeAccountsNone          = "accounts_none"
	CodeAccountReauthRequired = "account_reauth_required"
	CodeAccountIneligible     = "account_ineligible"
	CodeScopeMissing          = "scope_missing"

	// Check: tokens_grant
	CodeTokensGrantOK    = "tokens_grant_ok"
	CodeTokenInvalid     = "token_invalid"
	CodeTokenExpiring    = "token_expiring" // #nosec G101 -- diagnostic code identifier, not a credential
	CodeTokenExpired     = "token_expired"
	CodeGrantExpiring    = "grant_expiring"
	CodeGrantExpired     = "grant_expired"
	CodeRule2027Public18 = "rule_2027_public_18plus"

	// Check: media
	CodeMediaOK            = "media_ok"
	CodeMediaStageFailed   = "media_stage_failed"
	CodeMediaProbeFailed   = "media_probe_failed"
	CodeMediaFFmpegOK      = "media_ffmpeg_ok"
	CodeMediaFFmpegMissing = "media_ffmpeg_missing"

	// Check: quota_breakers
	CodeQuotaOK        = "quota_ok"
	CodeQuotaNearLimit = "quota_near_limit"
	CodeQuotaExhausted = "quota_exhausted"
	CodeBreakerOpen    = "breaker_open"

	// Check: audit_chain
	CodeAuditChainOK     = "audit_chain_ok"
	CodeAuditChainBroken = "audit_chain_broken"
	CodeAuditChainError  = "audit_chain_error"

	// Check: remote_security
	CodeRemoteSecurityOK      = "remote_security_ok"
	CodeRemoteSecuritySkipped = "remote_security_skipped"
	CodePublicURLMissing      = "public_url_missing"
	CodePublicURLNotHTTPS     = "public_url_not_https"
	CodePublicURLUnreachable  = "public_url_unreachable"
	CodeRemoteKEKMissing      = "remote_kek_missing"

	// General skip
	CodeCheckSkipped = "check_skipped"

	// Check: app_review (STORY-30-04 / NFR-30-4 additive codes)
	CodeAppReviewOK               = "app_review_ok"
	CodeAppReviewScopeMissing     = "app_review_scope_missing"
	CodeAppReviewDMPending        = "app_review_dm_pending"
	CodeAppReviewDiscoveryPending = "app_review_discovery_pending"
)

var catalog = []CodeInfo{
	{
		Code:        CodeConfigOK,
		Check:       "config",
		Severity:    StatusOK,
		FixTemplate: "no action required",
	},
	{
		Code:        CodeConfigInvalid,
		Check:       "config",
		Severity:    StatusFail,
		FixTemplate: "fix invalid configuration keys or flags and verify with 'config show'",
	},
	{
		Code:        CodeKEKOK,
		Check:       "kek",
		Severity:    StatusOK,
		FixTemplate: "no action required",
	},
	{
		Code:        CodeKEKUnavailable,
		Check:       "kek",
		Severity:    StatusFail,
		FixTemplate: "configure a KEK via OS keyring (threads-instagram-mcp/kek), THREADS_INSTAGRAM_MCP_KEK env var, or a chmod 0600 KEK file",
	},
	{
		Code:        CodeKEKMismatch,
		Check:       "kek",
		Severity:    StatusFail,
		FixTemplate: "restore the KEK used to encrypt existing records or run 'keys rotate'",
	},
	{
		Code:        CodeKEKPermissions,
		Check:       "kek",
		Severity:    StatusFail,
		FixTemplate: "run chmod 600 on the KEK file",
	},
	{
		Code:        CodeStoreOK,
		Check:       "store",
		Severity:    StatusOK,
		FixTemplate: "no action required",
	},
	{
		Code:        CodeStoreUnavailable,
		Check:       "store",
		Severity:    StatusFail,
		FixTemplate: "verify --db-path exists, is writable, and is a valid SQLite database",
	},
	{
		Code:        CodeStoreNotWAL,
		Check:       "store",
		Severity:    StatusWarn,
		FixTemplate: "enable WAL journal mode (PRAGMA journal_mode=WAL) on the SQLite database",
	},
	{
		Code:        CodeStoreMigrationsPending,
		Check:       "store",
		Severity:    StatusFail,
		FixTemplate: "run migrations by opening the database with a standard CLI or server command",
	},
	{
		Code:        CodeAccountsOK,
		Check:       "accounts",
		Severity:    StatusOK,
		FixTemplate: "no action required",
	},
	{
		Code:        CodeAccountsNone,
		Check:       "accounts",
		Severity:    StatusWarn,
		FixTemplate: "run 'threads-instagram-mcp accounts import' or connect an account via OAuth",
	},
	{
		Code:        CodeAccountReauthRequired,
		Check:       "accounts",
		Severity:    StatusFail,
		FixTemplate: "reconnect @<handle> via OAuth or import a fresh token",
	},
	{
		Code:        CodeAccountIneligible,
		Check:       "accounts",
		Severity:    StatusFail,
		FixTemplate: "ensure @<handle> is a public profile owned by a user 18+",
	},
	{
		Code:        CodeScopeMissing,
		Check:       "accounts",
		Severity:    StatusFail,
		FixTemplate: "add the missing scopes in your Meta App and reconnect @<handle>",
	},
	{
		Code:        CodeTokensGrantOK,
		Check:       "tokens_grant",
		Severity:    StatusOK,
		FixTemplate: "no action required",
	},
	{
		Code:        CodeTokenInvalid,
		Check:       "tokens_grant",
		Severity:    StatusFail,
		FixTemplate: "reconnect @<handle> via OAuth or import a valid long-lived token",
	},
	{
		Code:        CodeTokenExpiring,
		Check:       "tokens_grant",
		Severity:    StatusWarn,
		FixTemplate: "refresh or reconnect @<handle> before token expiry",
	},
	{
		Code:        CodeTokenExpired,
		Check:       "tokens_grant",
		Severity:    StatusFail,
		FixTemplate: "reconnect @<handle> via OAuth or import a fresh token",
	},
	{
		Code:        CodeGrantExpiring,
		Check:       "tokens_grant",
		Severity:    StatusWarn,
		FixTemplate: "reconnect @<handle> through Meta OAuth before grant expiry to renew the 90-day grant",
	},
	{
		Code:        CodeGrantExpired,
		Check:       "tokens_grant",
		Severity:    StatusFail,
		FixTemplate: "reconnect @<handle> through Meta OAuth to renew the expired 90-day grant",
	},
	{
		Code:        CodeRule2027Public18,
		Check:       "tokens_grant",
		Severity:    StatusWarn,
		FixTemplate: "ensure @<handle> is a public 18+ profile before 2027-03-22T00:00:00Z",
	},
	{
		Code:        CodeMediaOK,
		Check:       "media",
		Severity:    StatusOK,
		FixTemplate: "no action required",
	},
	{
		Code:        CodeMediaStageFailed,
		Check:       "media",
		Severity:    StatusFail,
		FixTemplate: "check media host configuration, credentials, and --public-url",
	},
	{
		Code:        CodeMediaProbeFailed,
		Check:       "media",
		Severity:    StatusFail,
		FixTemplate: "verify the media URL returns HTTP 200 without redirects; for presigned S3 failures set --media-url=public",
	},
	{
		Code:        CodeMediaFFmpegOK,
		Check:       "media",
		Severity:    StatusOK,
		FixTemplate: "no action required",
	},
	{
		Code:        CodeMediaFFmpegMissing,
		Check:       "media",
		Severity:    StatusWarn,
		FixTemplate: "install ffmpeg and ffprobe (or configure --ffmpeg-path) to enable optional media_prepare_video and media_extract_cover",
	},
	{
		Code:        CodeQuotaOK,
		Check:       "quota_breakers",
		Severity:    StatusOK,
		FixTemplate: "no action required",
	},
	{
		Code:        CodeQuotaNearLimit,
		Check:       "quota_breakers",
		Severity:    StatusWarn,
		FixTemplate: "slow down writes or wait until <resets_at>",
	},
	{
		Code:        CodeQuotaExhausted,
		Check:       "quota_breakers",
		Severity:    StatusFail,
		FixTemplate: "wait until <resets_at> before issuing more writes",
	},
	{
		Code:        CodeBreakerOpen,
		Check:       "quota_breakers",
		Severity:    StatusFail,
		FixTemplate: "wait until <resets_at> or run 'threads-instagram-mcp breaker reset --account=<handle>'",
	},
	{
		Code:        CodeAuditChainOK,
		Check:       "audit_chain",
		Severity:    StatusOK,
		FixTemplate: "no action required",
	},
	{
		Code:        CodeAuditChainBroken,
		Check:       "audit_chain",
		Severity:    StatusFail,
		FixTemplate: "investigate tampering in audit_log starting at first_bad_seq",
	},
	{
		Code:        CodeAuditChainError,
		Check:       "audit_chain",
		Severity:    StatusFail,
		FixTemplate: "check SQLite database integrity and permissions",
	},
	{
		Code:        CodeRemoteSecurityOK,
		Check:       "remote_security",
		Severity:    StatusOK,
		FixTemplate: "no action required",
	},
	{
		Code:        CodeRemoteSecuritySkipped,
		Check:       "remote_security",
		Severity:    StatusSkip,
		FixTemplate: "no action required outside remote mode",
	},
	{
		Code:        CodePublicURLMissing,
		Check:       "remote_security",
		Severity:    StatusFail,
		FixTemplate: "set --public-url=https://... in remote mode",
	},
	{
		Code:        CodePublicURLNotHTTPS,
		Check:       "remote_security",
		Severity:    StatusFail,
		FixTemplate: "use an https:// --public-url in remote mode",
	},
	{
		Code:        CodePublicURLUnreachable,
		Check:       "remote_security",
		Severity:    StatusFail,
		FixTemplate: "verify <public-url>/healthz is reachable and returns HTTP 200",
	},
	{
		Code:        CodeRemoteKEKMissing,
		Check:       "remote_security",
		Severity:    StatusFail,
		FixTemplate: "configure a KEK provider before running in remote mode",
	},
	{
		Code:        CodeCheckSkipped,
		Check:       "all",
		Severity:    StatusSkip,
		FixTemplate: "resolve the failing prerequisite check and re-run doctor",
	},
	{
		Code:        CodeAppReviewOK,
		Check:       "app_review",
		Severity:    StatusOK,
		FixTemplate: "no action required",
	},
	{
		Code:        CodeAppReviewScopeMissing,
		Check:       "app_review",
		Severity:    StatusWarn,
		FixTemplate: "request the missing standard publish scopes in Meta App Review and reconnect @<handle>",
	},
	{
		Code:        CodeAppReviewDMPending,
		Check:       "app_review",
		Severity:    StatusWarn,
		FixTemplate: "complete Meta App Review for instagram_manage_messages (and HUMAN_AGENT if enabled) and reconnect @<handle>",
	},
	{
		Code:        CodeAppReviewDiscoveryPending,
		Check:       "app_review",
		Severity:    StatusWarn,
		FixTemplate: "complete Meta App Review for threads_profile_discovery or connect Instagram via fb_login_page/unified for business_discovery and hashtag search",
	},
}

// Catalog returns a copy of all documented doctor check codes in deterministic code order.
func Catalog() []CodeInfo {
	intelEntries := IntelCatalogEntries()
	out := make([]CodeInfo, 0, len(catalog)+len(intelEntries))
	out = append(out, catalog...)
	out = append(out, intelEntries...)
	sort.Slice(out, func(i, j int) bool {
		return out[i].Code < out[j].Code
	})
	return out
}

// AllCodes returns the sorted list of every stable doctor check code.
func AllCodes() []string {
	items := Catalog()
	codes := make([]string, len(items))
	for i, item := range items {
		codes[i] = item.Code
	}
	return codes
}

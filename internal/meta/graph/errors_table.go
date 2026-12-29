package graph

import "github.com/salacoste/threads-instagram-mcp/internal/errs"

// ErrorRule maps a Meta Graph API error signature to a stable domain error.
// Zero values in Code, Subcode, Type, or MessageContains act as wildcards.
// Rules are evaluated in slice order, so more specific rules (with Subcode or
// MessageContains) must precede generic Code-only rules.
type ErrorRule struct {
	Code            int
	Subcode         int
	Type            string
	MessageContains string

	ErrCode       errs.Code
	Category      errs.Category
	Retryable     bool
	Hint          string
	DefaultRetryS int
}

const (
	hintAccountIneligible = "This account is ineligible for Threads API access; ensure it is a public profile owned by a user 18+ and reconnect with accounts_connect."
	hintMissingScope      = "This account is missing the required permission scope; reconnect the account with accounts_connect and grant the requested scope."
	hintReauthRequired    = "The account token expired or was revoked; call accounts_connect to reconnect the account."
	hintCheckpointReauth  = "Meta requires this account to complete a security checkpoint in the Instagram or Facebook app; resolve the checkpoint and reconnect with accounts_connect."
	hintMalformedSession  = "Meta rejected the session key as malformed; call accounts_connect to obtain a fresh access token."
	hintRateLimited       = "Meta rate limit reached; wait details.retry_after_s seconds before retrying."
	hintNotFound          = "Check the id; use the matching list tool to find a valid one."
	hintInvalidArgument   = "Meta rejected a request parameter; verify the arguments and try again."
	hintUnavailable       = "Meta service is temporarily unavailable; wait a few seconds and try again."
	hintAspectRatio       = "Media aspect ratio is outside Instagram's supported bounds (feed 4:5 to 1.91:1, Reels/Stories 9:16); crop or resize the media and try again."
	hintCollaborator      = "One or more collaborator usernames are invalid, private, or cannot be invited; verify the handles without '@' and try again."
	hintVideoLimits       = "Video exceeds Instagram's technical limits (max 300 MB, 1920px width, 25 Mbps bitrate, H.264/HEVC MP4/MOV); re-encode the video and try again."
	hintTrialReelsLimit   = "Instagram Trial Reels limit reached or account is ineligible for Trial Reels; publish as a regular Reel or try again later."
	hintTrialReelsInvalid = "Trial Reels parameters are not supported for this media type or account configuration; remove trial_params or publish a single Reel."
	hintAudioValidation   = "Video audio track or volume failed Instagram validation; verify AAC audio (48 kHz, <=128 kbps, valid volume) and try again."
	hintFirstComment      = "Meta rejected the comment (subcode 1772107); comments may be disabled, restricted, or rate-limited on this media."
	hintThreadsContainer  = "Threads container creation or processing failed (subcode 4279009); verify media URL reachability, format, and text limits."
	hintThreadsLink       = "Threads rejected the link attachment (subcode 4279047); verify the URL is valid public HTTPS and not blocked by Meta."
	hintThreadsRestricted = "Threads restricted this action or account (subcode 4279013); check account standing and reply or content policies."
	hintTransientPublish  = "Meta returned a transient publish/container error; do not blindly retry publish—check container status or wait for reconciliation."
)

// errorTable is the data-driven classifier table (STORY-04-01 AC6, STORY-03-07 AC3, STORY-24-02).
var errorTable = []ErrorRule{
	// STORY-24-02: checkpoint & malformed session phrases -> reauth_required regardless of code.
	{
		MessageContains: "needs to complete a checkpoint",
		ErrCode:         errs.CodeReauthRequired,
		Category:        errs.CategoryAuth,
		Retryable:       false,
		Hint:            hintCheckpointReauth,
	},
	{
		MessageContains: "Session key is malformed",
		ErrCode:         errs.CodeReauthRequired,
		Category:        errs.CategoryAuth,
		Retryable:       false,
		Hint:            hintMalformedSession,
	},

	// STORY-03-07 AC3: private profile, under-18, and ineligible accounts (2027-03-22 rule).
	{
		Code:      10,
		Subcode:   4279001,
		ErrCode:   errs.CodeAccountIneligible,
		Category:  errs.CategoryPermission,
		Retryable: false,
		Hint:      hintAccountIneligible,
	},
	{
		Code:      10,
		Subcode:   4279002,
		ErrCode:   errs.CodeAccountIneligible,
		Category:  errs.CategoryPermission,
		Retryable: false,
		Hint:      hintAccountIneligible,
	},
	{
		Code:      10,
		Subcode:   4279003,
		ErrCode:   errs.CodeAccountIneligible,
		Category:  errs.CategoryPermission,
		Retryable: false,
		Hint:      hintAccountIneligible,
	},
	{
		Code:            10,
		MessageContains: "public 18+",
		ErrCode:         errs.CodeAccountIneligible,
		Category:        errs.CategoryPermission,
		Retryable:       false,
		Hint:            hintAccountIneligible,
	},
	{
		Code:            10,
		MessageContains: "under 18",
		ErrCode:         errs.CodeAccountIneligible,
		Category:        errs.CategoryPermission,
		Retryable:       false,
		Hint:            hintAccountIneligible,
	},
	{
		Code:            10,
		MessageContains: "ineligible",
		ErrCode:         errs.CodeAccountIneligible,
		Category:        errs.CategoryPermission,
		Retryable:       false,
		Hint:            hintAccountIneligible,
	},

	// STORY-24-02: Instagram & Threads specific subcodes (evaluated before generic code rules).
	{
		Subcode:   2207009,
		ErrCode:   errs.CodeMediaInvalid,
		Category:  errs.CategoryInvalidArgument,
		Retryable: false,
		Hint:      hintAspectRatio,
	},
	{
		Subcode:   36003,
		ErrCode:   errs.CodeMediaInvalid,
		Category:  errs.CategoryInvalidArgument,
		Retryable: false,
		Hint:      hintAspectRatio,
	},
	{
		Subcode:   2207018,
		ErrCode:   errs.CodeInvalidArgument,
		Category:  errs.CategoryInvalidArgument,
		Retryable: false,
		Hint:      hintCollaborator,
	},
	{
		Subcode:   2207032,
		ErrCode:   errs.CodeUnavailable,
		Category:  errs.CategoryUnavailable,
		Retryable: true,
		Hint:      hintTransientPublish,
	},
	{
		Subcode:   2207051,
		ErrCode:   errs.CodeUnavailable,
		Category:  errs.CategoryUnavailable,
		Retryable: true,
		Hint:      hintTransientPublish,
	},
	{
		Subcode:   2207053,
		ErrCode:   errs.CodeMediaInvalid,
		Category:  errs.CategoryInvalidArgument,
		Retryable: false,
		Hint:      hintVideoLimits,
	},
	{
		Subcode:   2207078,
		ErrCode:   errs.CodePolicyViolation,
		Category:  errs.CategoryPermission,
		Retryable: false,
		Hint:      hintTrialReelsLimit,
	},
	{
		Subcode:   2207081,
		ErrCode:   errs.CodeInvalidArgument,
		Category:  errs.CategoryInvalidArgument,
		Retryable: false,
		Hint:      hintTrialReelsInvalid,
	},
	{
		Subcode:   2207082,
		ErrCode:   errs.CodeMediaInvalid,
		Category:  errs.CategoryInvalidArgument,
		Retryable: false,
		Hint:      hintAudioValidation,
	},
	{
		Subcode:   2207099,
		ErrCode:   errs.CodeMediaInvalid,
		Category:  errs.CategoryInvalidArgument,
		Retryable: false,
		Hint:      hintAudioValidation,
	},
	{
		Subcode:   1772107,
		ErrCode:   errs.CodePolicyViolation,
		Category:  errs.CategoryPermission,
		Retryable: false,
		Hint:      hintFirstComment,
	},
	{
		Subcode:   4279009,
		ErrCode:   errs.CodeMediaInvalid,
		Category:  errs.CategoryInvalidArgument,
		Retryable: false,
		Hint:      hintThreadsContainer,
	},
	{
		Subcode:   4279047,
		ErrCode:   errs.CodeInvalidArgument,
		Category:  errs.CategoryInvalidArgument,
		Retryable: false,
		Hint:      hintThreadsLink,
	},
	{
		Subcode:   4279013,
		ErrCode:   errs.CodePolicyViolation,
		Category:  errs.CategoryPermission,
		Retryable: false,
		Hint:      hintThreadsRestricted,
	},

	// Specific code+subcode mappings.
	{
		Code:      100,
		Subcode:   33,
		ErrCode:   errs.CodeNotFound,
		Category:  errs.CategoryNotFound,
		Retryable: false,
		Hint:      hintNotFound,
	},
	{
		Code:      190,
		Subcode:   463,
		ErrCode:   errs.CodeReauthRequired,
		Category:  errs.CategoryAuth,
		Retryable: false,
		Hint:      hintReauthRequired,
	},

	// Rate limit codes (NFR-QUO-3).
	{
		Code:          4,
		ErrCode:       errs.CodeRateLimited,
		Category:      errs.CategoryQuota,
		Retryable:     true,
		Hint:          hintRateLimited,
		DefaultRetryS: 60,
	},
	{
		Code:          17,
		ErrCode:       errs.CodeRateLimited,
		Category:      errs.CategoryQuota,
		Retryable:     true,
		Hint:          hintRateLimited,
		DefaultRetryS: 60,
	},
	{
		Code:          32,
		ErrCode:       errs.CodeRateLimited,
		Category:      errs.CategoryQuota,
		Retryable:     true,
		Hint:          hintRateLimited,
		DefaultRetryS: 60,
	},
	{
		Code:          613,
		ErrCode:       errs.CodeRateLimited,
		Category:      errs.CategoryQuota,
		Retryable:     true,
		Hint:          hintRateLimited,
		DefaultRetryS: 60,
	},

	// Auth and permission codes.
	{
		Code:      190,
		ErrCode:   errs.CodeReauthRequired,
		Category:  errs.CategoryAuth,
		Retryable: false,
		Hint:      hintReauthRequired,
	},
	{
		Code:      10,
		ErrCode:   errs.CodeMissingScope,
		Category:  errs.CategoryPermission,
		Retryable: false,
		Hint:      hintMissingScope,
	},
	{
		Code:      200,
		ErrCode:   errs.CodeMissingScope,
		Category:  errs.CategoryPermission,
		Retryable: false,
		Hint:      hintMissingScope,
	},

	// Validation and transient error codes.
	{
		Code:      100,
		ErrCode:   errs.CodeInvalidArgument,
		Category:  errs.CategoryInvalidArgument,
		Retryable: false,
		Hint:      hintInvalidArgument,
	},
	{
		Code:      1,
		ErrCode:   errs.CodeUnavailable,
		Category:  errs.CategoryUnavailable,
		Retryable: true,
		Hint:      hintUnavailable,
	},
	{
		Code:      2,
		ErrCode:   errs.CodeUnavailable,
		Category:  errs.CategoryUnavailable,
		Retryable: true,
		Hint:      hintUnavailable,
	},
}

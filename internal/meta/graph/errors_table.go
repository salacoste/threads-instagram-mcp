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
	hintRateLimited       = "Meta rate limit reached; wait details.retry_after_s seconds before retrying."
	hintNotFound          = "Check the id; use the matching list tool to find a valid one."
	hintInvalidArgument   = "Meta rejected a request parameter; verify the arguments and try again."
	hintUnavailable       = "Meta service is temporarily unavailable; wait a few seconds and try again."
)

// errorTable is the data-driven classifier table (STORY-04-01 AC6, STORY-03-07 AC3).
var errorTable = []ErrorRule{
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

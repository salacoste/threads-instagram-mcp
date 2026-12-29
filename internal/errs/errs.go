// Package errs is the domain error model and its wire format (architecture section 10).
// It imports nothing under internal/ (architecture section 5, rule 1).
package errs

import (
	"errors"
	"fmt"
	"strings"
)

const (
	untrustedPrefix         = "[untrusted] "
	maxUpstreamMessageRunes = 300
)

// Code is a stable machine-readable error code such as "quota_exceeded".
type Code string

// Wave 0 codes (STORY-01-07). Later waves add their own.
const (
	CodeInvalidArgument Code = "invalid_argument"
	CodeNotFound        Code = "not_found"
	CodeConflict        Code = "conflict"
	CodeInternal        Code = "internal"
	CodeUnavailable     Code = "unavailable"
	CodeUpstreamError   Code = "upstream_error"
	CodeToolDisabled    Code = "tool_disabled"
)

// Wave 1 codes (EPIC-03, EPIC-04, EPIC-05).
const (
	CodeAccountIneligible       Code = "account_ineligible"
	CodeAccountRequired         Code = "account_required"
	CodeConfirmationCodeInvalid Code = "confirmation_code_invalid"
	CodeConfirmationDenied      Code = "confirmation_denied"
	CodeConfirmationMismatch    Code = "confirmation_mismatch"
	CodeKEKUnavailable          Code = "kek_unavailable"
	CodeMissingScope            Code = "missing_scope"
	CodeRateLimited             Code = "rate_limited"
	CodeReauthRequired          Code = "reauth_required"
)

// Wave 2 codes (EPIC-06, EPIC-08).
const (
	CodeCircuitOpen      Code = "circuit_open"
	CodeMediaInvalid     Code = "media_invalid"
	CodeMediaUnreachable Code = "media_unreachable"
	CodeQuotaExceeded    Code = "quota_exceeded"
	CodeURLBlocked       Code = "url_blocked"
)

// Wave 3 codes (EPIC-12).
const (
	CodeApprovalExpired Code = "approval_expired"
	CodeApprovalUsed    Code = "approval_used"
)

// Wave 6 codes (EPIC-20).
const (
	CodePolicyViolation Code = "policy_violation"
)

// Wave 7 codes (EPIC-24).
const (
	CodeUnsupportedProfile Code = "unsupported_profile"
)

// Category groups codes (architecture section 10).
type Category string

const (
	CategoryInvalidArgument Category = "invalid_argument"
	CategoryAuth            Category = "auth"
	CategoryPermission      Category = "permission"
	CategoryQuota           Category = "quota"
	CategoryConflict        Category = "conflict"
	CategoryNotFound        Category = "not_found"
	CategoryUpstream        Category = "upstream"
	CategoryUnavailable     Category = "unavailable"
	CategoryInternal        Category = "internal"
	CategoryConfirmation    Category = "confirmation"
)

// UpstreamError carries Meta's error. Message is normalized by WithUpstream:
// prefix "[untrusted] ", at most 300 code points after the prefix.
type UpstreamError struct {
	Code      int    `json:"code"`
	Subcode   int    `json:"subcode,omitempty"`
	FBTraceID string `json:"fbtrace_id,omitempty"`
	Message   string `json:"message"`
}

// Error is the domain error.
type Error struct {
	Code      Code
	Category  Category
	Retryable bool
	Hint      string
	Details   map[string]any
	Upstream  *UpstreamError
	msg       string
}

// Error implements the error interface.
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.msg == "" {
		return string(e.Code)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.msg)
}

// CodeInfo is one row of the code table.
type CodeInfo struct {
	Code      Code     `json:"code"`
	Category  Category `json:"category"`
	Retryable bool     `json:"retryable"`
	Hint      string   `json:"hint"`
}

// Option customizes an Error built by New.
type Option interface {
	apply(*Error)
}

type optionFunc func(*Error)

func (f optionFunc) apply(e *Error) { f(e) }

// WithDetails sets Error.Details.
type WithDetails map[string]any

func (d WithDetails) apply(e *Error) {
	if d == nil {
		e.Details = nil
		return
	}
	cp := make(map[string]any, len(d))
	for k, v := range d {
		cp[k] = v
	}
	e.Details = cp
}

// WithHint overrides the default hint.
func WithHint(hint string) Option {
	return optionFunc(func(e *Error) {
		e.Hint = hint
	})
}

// WithUpstream attaches and normalizes the upstream error.
func WithUpstream(u UpstreamError) Option {
	return optionFunc(func(e *Error) {
		cp := u
		cp.Message = normalizeUpstreamMessage(u.Message)
		e.Upstream = &cp
	})
}

func normalizeUpstreamMessage(msg string) string {
	src := strings.TrimPrefix(msg, untrustedPrefix)
	count := 0
	cutByte := len(src)
	truncated := false
	for idx := range src {
		if count == maxUpstreamMessageRunes {
			cutByte = idx
			truncated = true
			break
		}
		count++
	}
	if truncated {
		return untrustedPrefix + src[:cutByte] + "…"
	}
	return untrustedPrefix + src
}

// New builds an Error whose category, retryability and default hint come from the code table.
func New(code Code, msg string, opts ...Option) *Error {
	info, ok := lookupCode(code)
	if !ok {
		info, _ = lookupCode(CodeInternal)
	}
	e := &Error{
		Code:      code,
		Category:  info.Category,
		Retryable: info.Retryable,
		Hint:      info.Hint,
		msg:       msg,
	}
	for _, opt := range opts {
		if opt != nil {
			opt.apply(e)
		}
	}
	return e
}

// InvalidArgument builds an invalid_argument error with details.field set.
func InvalidArgument(field, msg string) *Error {
	return New(CodeInvalidArgument, msg, WithDetails{"field": field})
}

// As finds an *Error in err's chain (works through fmt.Errorf("%w")).
func As(err error) (*Error, bool) {
	var e *Error
	if errors.As(err, &e) && e != nil {
		return e, true
	}
	return nil, false
}

package quota

import "github.com/salacoste/threads-instagram-mcp/internal/errs"

// limitErrorRule matches a Meta Graph API rate-limit or publishing-quota error signature.
// A zero Subcode matches any subcode for that Code.
type limitErrorRule struct {
	Code    int
	Subcode int
}

// limitErrorRules is the data-driven table of Meta Graph API error codes/subcodes that
// indicate a rate or publishing quota limit (STORY-08-02 AC6, FR-065 AC1).
// Code 9 / subcode 2207042 comes from testdata/fixtures/threads/error_publishing_limit.json.
var limitErrorRules = []limitErrorRule{
	{Code: 4},
	{Code: 17},
	{Code: 32},
	{Code: 613},
	{Code: 9, Subcode: 2207042},
}

// IsLimitError reports whether err represents a Meta rate-limit or publishing-quota error.
// It checks domain error codes (CodeRateLimited, CodeQuotaExceeded) as well as the
// data-driven Meta Graph error code/subcode table on errs.UpstreamError.
func IsLimitError(err error) bool {
	if err == nil {
		return false
	}
	e, ok := errs.As(err)
	if !ok {
		return false
	}
	if e.Code == errs.CodeRateLimited || e.Code == errs.CodeQuotaExceeded {
		return true
	}
	if e.Upstream == nil {
		return false
	}
	for _, r := range limitErrorRules {
		if r.Code != e.Upstream.Code {
			continue
		}
		if r.Subcode != 0 && r.Subcode != e.Upstream.Subcode {
			continue
		}
		return true
	}
	return false
}

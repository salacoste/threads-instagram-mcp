package doctor

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
)

// ClassifyTokenExpiry classifies a token's expiration at now (UTC).
// Tokens expiring strictly within DefaultRefreshThreshold (7 days) warn with token_expiring;
// tokens with expires_at <= now fail with token_expired; tokens with >= 7 days remaining are ok.
func ClassifyTokenExpiry(now time.Time, handle string, expiresAt time.Time) Check {
	nowUTC := now.UTC()
	expUTC := expiresAt.UTC()
	if expUTC.IsZero() {
		return Check{
			Name:    "tokens_grant",
			Status:  StatusOK,
			Code:    CodeTokensGrantOK,
			Message: fmt.Sprintf("token expiry not set for @%s", handle),
			Details: map[string]any{"account": handle},
		}
	}
	if !expUTC.After(nowUTC) {
		return Check{
			Name:    "tokens_grant",
			Status:  StatusFail,
			Code:    CodeTokenExpired,
			Message: fmt.Sprintf("token for @%s expired at %s", handle, expUTC.Format(time.RFC3339)),
			Hint:    fmt.Sprintf("reconnect @%s via OAuth or import a fresh token", handle),
			Details: map[string]any{
				"account":    handle,
				"expires_at": expUTC.Format(time.RFC3339),
			},
		}
	}
	rem := expUTC.Sub(nowUTC)
	if rem < accounts.DefaultRefreshThreshold {
		day := 24 * time.Hour
		daysLeft := int((rem + day - 1) / day)
		return Check{
			Name:    "tokens_grant",
			Status:  StatusWarn,
			Code:    CodeTokenExpiring,
			Message: fmt.Sprintf("token for @%s expires in %d day(s) (%s)", handle, daysLeft, expUTC.Format(time.RFC3339)),
			Hint:    fmt.Sprintf("refresh or reconnect @%s before %s", handle, expUTC.Format(time.RFC3339)),
			Details: map[string]any{
				"account":    handle,
				"expires_at": expUTC.Format(time.RFC3339),
				"days_left":  daysLeft,
			},
		}
	}
	return Check{
		Name:    "tokens_grant",
		Status:  StatusOK,
		Code:    CodeTokensGrantOK,
		Message: fmt.Sprintf("token for @%s valid until %s", handle, expUTC.Format(time.RFC3339)),
		Details: map[string]any{
			"account":    handle,
			"expires_at": expUTC.Format(time.RFC3339),
		},
	}
}

// ClassifyGrant classifies an account's 90-day data-access grant expiry at now (UTC).
// Grants expiring strictly within GrantWarningWindow (14 days) warn with grant_expiring;
// grants with expires_at <= now fail with grant_expired; grants with >= 14 days remaining are ok.
func ClassifyGrant(now time.Time, handle string, grantExpiresAt time.Time) Check {
	nowUTC := now.UTC()
	expUTC := grantExpiresAt.UTC()
	if expUTC.IsZero() {
		return Check{
			Name:    "tokens_grant",
			Status:  StatusOK,
			Code:    CodeTokensGrantOK,
			Message: fmt.Sprintf("grant expiry not set for @%s", handle),
			Details: map[string]any{"account": handle},
		}
	}
	if !expUTC.After(nowUTC) {
		return Check{
			Name:    "tokens_grant",
			Status:  StatusFail,
			Code:    CodeGrantExpired,
			Message: fmt.Sprintf("data-access grant for @%s expired at %s", handle, expUTC.Format(time.RFC3339)),
			Hint:    fmt.Sprintf("reconnect @%s through Meta OAuth to renew the 90-day grant", handle),
			Details: map[string]any{
				"account":    handle,
				"expires_at": expUTC.Format(time.RFC3339),
				"days_left":  0,
			},
		}
	}
	rem := expUTC.Sub(nowUTC)
	if rem < accounts.GrantWarningWindow {
		day := 24 * time.Hour
		daysLeft := int((rem + day - 1) / day)
		return Check{
			Name:    "tokens_grant",
			Status:  StatusWarn,
			Code:    CodeGrantExpiring,
			Message: fmt.Sprintf("data-access grant for @%s expires in %d day(s) (%s)", handle, daysLeft, expUTC.Format(time.RFC3339)),
			Hint:    fmt.Sprintf("reconnect @%s through Meta OAuth before %s", handle, expUTC.Format(time.RFC3339)),
			Details: map[string]any{
				"account":    handle,
				"expires_at": expUTC.Format(time.RFC3339),
				"days_left":  daysLeft,
			},
		}
	}
	return Check{
		Name:    "tokens_grant",
		Status:  StatusOK,
		Code:    CodeTokensGrantOK,
		Message: fmt.Sprintf("data-access grant for @%s valid until %s", handle, expUTC.Format(time.RFC3339)),
		Details: map[string]any{
			"account":    handle,
			"expires_at": expUTC.Format(time.RFC3339),
		},
	}
}

// ClassifyQuota classifies one account's usage for a single quota bucket.
// used >= limit -> fail (quota_exhausted); used >= 90% of limit -> warn (quota_near_limit); else ok.
func ClassifyQuota(handle, bucket string, used, limit int, resetsAt time.Time) Check {
	details := map[string]any{
		"account": handle,
		"bucket":  bucket,
		"used":    used,
		"limit":   limit,
	}
	resetStr := ""
	if !resetsAt.IsZero() {
		resetStr = resetsAt.UTC().Format(time.RFC3339)
		details["resets_at"] = resetStr
	}

	if limit <= 0 {
		return Check{
			Name:    "quota_breakers",
			Status:  StatusOK,
			Code:    CodeQuotaOK,
			Message: fmt.Sprintf("quota for @%s/%s: %d", handle, bucket, used),
			Details: details,
		}
	}

	if used >= limit {
		hint := "wait until quota window resets before issuing more writes"
		if resetStr != "" {
			hint = fmt.Sprintf("wait until %s", resetStr)
		}
		return Check{
			Name:    "quota_breakers",
			Status:  StatusFail,
			Code:    CodeQuotaExhausted,
			Message: fmt.Sprintf("quota exhausted for @%s/%s (%d/%d)", handle, bucket, used, limit),
			Hint:    hint,
			Details: details,
		}
	}

	// Exact integer comparison for >= 90%: used * 10 >= limit * 9.
	if used*10 >= limit*9 {
		hint := "slow down writes until quota window resets"
		if resetStr != "" {
			hint = fmt.Sprintf("wait until %s", resetStr)
		}
		return Check{
			Name:    "quota_breakers",
			Status:  StatusWarn,
			Code:    CodeQuotaNearLimit,
			Message: fmt.Sprintf("quota near limit for @%s/%s (%d/%d)", handle, bucket, used, limit),
			Hint:    hint,
			Details: details,
		}
	}

	return Check{
		Name:    "quota_breakers",
		Status:  StatusOK,
		Code:    CodeQuotaOK,
		Message: fmt.Sprintf("quota healthy for @%s/%s (%d/%d)", handle, bucket, used, limit),
		Details: details,
	}
}

// CheckPublicURL validates mode/publicURL and optionally probes <publicURL>/healthz using doer.
// Outside remote mode it returns StatusSkip. In remote mode, https:// is required unless
// allowInsecure is true or the host is a loopback address.
func CheckPublicURL(ctx context.Context, mode, publicURL string, allowInsecure bool, doer HTTPDoer) Check {
	if mode != "remote" {
		return Check{
			Name:    "remote_security",
			Status:  StatusSkip,
			Code:    CodeRemoteSecuritySkipped,
			Message: "skipped: remote security check applies only in remote mode",
		}
	}

	raw := strings.TrimSpace(publicURL)
	if raw == "" {
		return Check{
			Name:    "remote_security",
			Status:  StatusFail,
			Code:    CodePublicURLMissing,
			Message: "public_url is required in remote mode",
			Hint:    "set --public-url=https://...",
		}
	}

	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return Check{
			Name:    "remote_security",
			Status:  StatusFail,
			Code:    CodePublicURLNotHTTPS,
			Message: "public_url is invalid in remote mode",
			Hint:    "set --public-url=https://...",
		}
	}

	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "https":
		// valid
	case "http":
		if !allowInsecure && !isLoopbackHost(u.Hostname()) {
			return Check{
				Name:    "remote_security",
				Status:  StatusFail,
				Code:    CodePublicURLNotHTTPS,
				Message: "public_url must use https in remote mode",
				Hint:    "set --public-url=https://...",
			}
		}
	default:
		return Check{
			Name:    "remote_security",
			Status:  StatusFail,
			Code:    CodePublicURLNotHTTPS,
			Message: fmt.Sprintf("public_url must use https in remote mode (got scheme %q)", u.Scheme),
			Hint:    "set --public-url=https://...",
		}
	}

	if doer != nil {
		healthURL := strings.TrimRight(raw, "/") + "/healthz"
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, healthURL, nil)
		if reqErr != nil {
			return Check{
				Name:    "remote_security",
				Status:  StatusFail,
				Code:    CodePublicURLUnreachable,
				Message: fmt.Sprintf("cannot build healthz request for %s", healthURL),
				Hint:    fmt.Sprintf("check that %s answers HTTP 200", healthURL),
			}
		}
		resp, doErr := doer.Do(req)
		if doErr != nil {
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			return Check{
				Name:    "remote_security",
				Status:  StatusFail,
				Code:    CodePublicURLUnreachable,
				Message: fmt.Sprintf("public_url healthz unreachable: %v", doErr),
				Hint:    fmt.Sprintf("check that %s answers HTTP 200", healthURL),
			}
		}
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		if resp == nil || resp.StatusCode != http.StatusOK {
			status := 0
			if resp != nil {
				status = resp.StatusCode
			}
			return Check{
				Name:    "remote_security",
				Status:  StatusFail,
				Code:    CodePublicURLUnreachable,
				Message: fmt.Sprintf("public_url healthz returned HTTP %d", status),
				Hint:    fmt.Sprintf("check that %s answers HTTP 200", healthURL),
				Details: map[string]any{"status": status},
			}
		}
	}

	return Check{
		Name:    "remote_security",
		Status:  StatusOK,
		Code:    CodeRemoteSecurityOK,
		Message: "remote public_url valid",
		Details: map[string]any{"public_url": raw},
	}
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func redactReport(rep Report, reg *obs.SecretRegistry) Report {
	if reg == nil {
		reg = obs.DefaultRegistry()
	}
	for i := range rep.Checks {
		rep.Checks[i] = redactCheck(rep.Checks[i], reg)
	}
	return rep
}

func redactCheck(c Check, reg *obs.SecretRegistry) Check {
	c.Message = redactText(c.Message, reg)
	c.Hint = redactText(c.Hint, reg)
	if len(c.Details) > 0 {
		raw, err := json.Marshal(c.Details)
		if err == nil {
			scrubbed := obs.RedactJSONWith(raw, reg)
			var out map[string]any
			if unmarshalErr := json.Unmarshal(scrubbed, &out); unmarshalErr == nil {
				c.Details = out
			}
		}
	}
	return c
}

func redactText(s string, reg *obs.SecretRegistry) string {
	if s == "" {
		return s
	}
	// Route through obs.RedactJSONWith so both SecretRegistry values and URL query secrets are scrubbed.
	raw, err := json.Marshal(s)
	if err != nil {
		if reg != nil {
			return reg.RedactString(s)
		}
		return s
	}
	scrubbed := obs.RedactJSONWith(raw, reg)
	var out string
	if unmarshalErr := json.Unmarshal(scrubbed, &out); unmarshalErr != nil {
		if reg != nil {
			return reg.RedactString(s)
		}
		return s
	}
	return out
}

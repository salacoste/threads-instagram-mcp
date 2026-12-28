package accounts

import (
	"fmt"
	"sort"
	"time"
)

const (
	// WarningGrantExpiring is emitted within 14 days of an account's 90-day grant expiry.
	WarningGrantExpiring = "grant_expiring"
	// WarningGrantExpired is emitted once an account's 90-day data-access grant has expired.
	WarningGrantExpired = "grant_expired"
	// WarningRule2027Public18 is emitted before 2027-03-22T00:00:00Z for connected Threads accounts.
	WarningRule2027Public18 = "rule_2027_public_18plus"

	// GrantWarningWindow is the lead time before grant expiry when grant_expiring starts firing.
	GrantWarningWindow = 14 * 24 * time.Hour
)

// Rule2027Date is the UTC midnight date when Threads enforces the "public 18+ profiles only" rule (STORY-03-07).
var Rule2027Date = time.Date(2027, 3, 22, 0, 0, 0, 0, time.UTC)

// GrantWarning evaluates the 90-day data-access grant expiry warning for acct at now (UTC).
// It emits grant_expiring when now >= grant_expires_at - 14d, and grant_expired when now >= grant_expires_at.
func GrantWarning(acct Account, now time.Time) (Warning, bool) {
	if acct.Status == StatusDisconnected || acct.GrantExpiresAt.IsZero() {
		return Warning{}, false
	}
	nowUTC := now.UTC()
	expUTC := acct.GrantExpiresAt.UTC()

	if !nowUTC.Before(expUTC) {
		return Warning{
			Code:    WarningGrantExpired,
			Account: acct.Handle,
			Message: fmt.Sprintf("Data-access grant for @%s expired at %s.", acct.Handle, expUTC.Format(time.RFC3339)),
			Hint:    fmt.Sprintf("Call accounts_connect to reconnect @%s and renew its 90-day data-access grant.", acct.Handle),
			Details: map[string]any{
				"account":    acct.Handle,
				"expires_at": expUTC.Format(time.RFC3339),
				"days_left":  0,
			},
		}, true
	}

	warnStart := expUTC.Add(-GrantWarningWindow)
	if nowUTC.Before(warnStart) {
		return Warning{}, false
	}

	rem := expUTC.Sub(nowUTC)
	day := 24 * time.Hour
	daysLeft := int((rem + day - 1) / day)
	return Warning{
		Code:    WarningGrantExpiring,
		Account: acct.Handle,
		Message: fmt.Sprintf("Data-access grant for @%s expires in %d day(s) (%s).", acct.Handle, daysLeft, expUTC.Format(time.RFC3339)),
		Hint:    fmt.Sprintf("Call accounts_connect to reconnect @%s before %s to renew the 90-day grant.", acct.Handle, expUTC.Format(time.RFC3339)),
		Details: map[string]any{
			"account":    acct.Handle,
			"expires_at": expUTC.Format(time.RFC3339),
			"days_left":  daysLeft,
		},
	}, true
}

// Rule2027Warning evaluates the pre-2027-03-22 "public 18+ profiles only" warning for acct at now (UTC).
// It emits rule_2027_public_18plus for connected Threads accounts while now < 2027-03-22T00:00:00Z.
func Rule2027Warning(acct Account, now time.Time) (Warning, bool) {
	if acct.Status == StatusDisconnected {
		return Warning{}, false
	}
	if acct.Platform != "" && acct.Platform != PlatformThreads {
		return Warning{}, false
	}
	if !now.UTC().Before(Rule2027Date) {
		return Warning{}, false
	}
	return Warning{
		Code:    WarningRule2027Public18,
		Account: acct.Handle,
		Message: fmt.Sprintf("Starting 2027-03-22 UTC, Threads API access for @%s requires a public profile owned by a user 18+.", acct.Handle),
		Hint:    fmt.Sprintf("Ensure @%s is a public 18+ profile before 2027-03-22T00:00:00Z.", acct.Handle),
		Details: map[string]any{
			"account":      acct.Handle,
			"effective_at": Rule2027Date.Format(time.RFC3339),
		},
	}, true
}

// AccountWarnings returns all active warnings for a single account, sorted by (code, account).
func AccountWarnings(acct Account, now time.Time) []Warning {
	out := make([]Warning, 0, 2)
	if w, ok := GrantWarning(acct, now); ok {
		out = append(out, w)
	}
	if w, ok := Rule2027Warning(acct, now); ok {
		out = append(out, w)
	}
	sortWarnings(out)
	return out
}

// CollectWarnings returns all active warnings across accts, sorted by (code, account).
func CollectWarnings(accts []Account, now time.Time) []Warning {
	out := make([]Warning, 0, len(accts)*2)
	for _, a := range accts {
		if w, ok := GrantWarning(a, now); ok {
			out = append(out, w)
		}
		if w, ok := Rule2027Warning(a, now); ok {
			out = append(out, w)
		}
	}
	sortWarnings(out)
	return out
}

func sortWarnings(ws []Warning) {
	sort.Slice(ws, func(i, j int) bool {
		if ws[i].Code != ws[j].Code {
			return ws[i].Code < ws[j].Code
		}
		return ws[i].Account < ws[j].Account
	})
}

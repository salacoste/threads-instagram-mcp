package accounts_test

import (
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-03-07-1
// FR-016 AC1
func TestGrantWarning_Window(t *testing.T) {
	const day = 24 * time.Hour
	t0 := testkit.T0
	acct := accounts.Account{
		ID:             "acc_1",
		Platform:       accounts.PlatformThreads,
		Handle:         "alice",
		Status:         accounts.StatusActive,
		GrantExpiresAt: t0.Add(90 * day),
	}

	cases := []struct {
		name         string
		now          time.Time
		wantOK       bool
		wantCode     string
		wantDaysLeft int
	}{
		{
			name:   "before-window-1s",
			now:    t0.Add(75*day + 23*time.Hour + 59*time.Minute + 59*time.Second),
			wantOK: false,
		},
		{
			name:         "window-start-14d",
			now:          t0.Add(76 * day),
			wantOK:       true,
			wantCode:     accounts.WarningGrantExpiring,
			wantDaysLeft: 14,
		},
		{
			name:         "one-day-left",
			now:          t0.Add(89 * day),
			wantOK:       true,
			wantCode:     accounts.WarningGrantExpiring,
			wantDaysLeft: 1,
		},
		{
			name:         "expired-exact",
			now:          t0.Add(90 * day),
			wantOK:       true,
			wantCode:     accounts.WarningGrantExpired,
			wantDaysLeft: 0,
		},
		{
			name:         "expired-past",
			now:          t0.Add(95 * day),
			wantOK:       true,
			wantCode:     accounts.WarningGrantExpired,
			wantDaysLeft: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w, ok := accounts.GrantWarning(acct, tc.now)
			if ok != tc.wantOK {
				t.Fatalf("GrantWarning ok = %v, want %v (warning=%+v)", ok, tc.wantOK, w)
			}
			if !tc.wantOK {
				return
			}
			if w.Code != tc.wantCode {
				t.Errorf("Code = %q, want %q", w.Code, tc.wantCode)
			}
			if w.Account != "alice" {
				t.Errorf("Account = %q, want alice", w.Account)
			}
			if gotDays, _ := w.Details["days_left"].(int); gotDays != tc.wantDaysLeft {
				t.Errorf("details.days_left = %v, want %d", w.Details["days_left"], tc.wantDaysLeft)
			}
			if gotAcc, _ := w.Details["account"].(string); gotAcc != "alice" {
				t.Errorf("details.account = %q, want alice", gotAcc)
			}
			if gotExp, _ := w.Details["expires_at"].(string); gotExp == "" {
				t.Errorf("details.expires_at is empty")
			}
		})
	}
}

// T-03-07-2
// FR-016 AC3
func TestRule2027Warning_Boundary(t *testing.T) {
	acct := accounts.Account{
		ID:       "acc_1",
		Platform: accounts.PlatformThreads,
		Handle:   "alice",
		Status:   accounts.StatusActive,
	}

	cases := []struct {
		name   string
		now    time.Time
		wantOK bool
	}{
		{
			name:   "one-second-before-utc-midnight",
			now:    time.Date(2027, 3, 21, 23, 59, 59, 0, time.UTC),
			wantOK: true,
		},
		{
			name:   "exact-utc-midnight",
			now:    time.Date(2027, 3, 22, 0, 0, 0, 0, time.UTC),
			wantOK: false,
		},
		{
			name:   "after-cutoff",
			now:    time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC),
			wantOK: false,
		},
		{
			name:   "non-utc-timezone-still-same-utc-cutoff",
			now:    time.Date(2027, 3, 21, 20, 0, 0, 0, time.FixedZone("EDT", -4*3600)), // 2027-03-22T00:00:00Z
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w, ok := accounts.Rule2027Warning(acct, tc.now)
			if ok != tc.wantOK {
				t.Fatalf("Rule2027Warning(%v) ok = %v, want %v", tc.now, ok, tc.wantOK)
			}
			if tc.wantOK && w.Code != accounts.WarningRule2027Public18 {
				t.Errorf("Code = %q, want %q", w.Code, accounts.WarningRule2027Public18)
			}
		})
	}
}

package accounts_test

import (
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-03-06-1
// FR-015 AC1
func TestRefreshDue_Table(t *testing.T) {
	const day = 24 * time.Hour
	t0 := testkit.T0

	cases := []struct {
		name      string
		issued    time.Time
		exp       time.Time
		now       time.Time
		threshold time.Duration
		want      accounts.RefreshDecision
	}{
		{
			name:      "fresh",
			issued:    t0,
			exp:       t0.Add(60 * day),
			now:       t0.Add(1 * time.Hour),
			threshold: 7 * day,
			want:      accounts.RefreshSkip,
		},
		{
			name:      "young_but_close",
			issued:    t0.Add(59*day + 12*time.Hour),
			exp:       t0.Add(60 * day),
			now:       t0.Add(59*day + 13*time.Hour),
			threshold: 7 * day,
			want:      accounts.RefreshSkip,
		},
		{
			name:      "far",
			issued:    t0,
			exp:       t0.Add(60 * day),
			now:       t0.Add(30 * day),
			threshold: 7 * day,
			want:      accounts.RefreshSkip,
		},
		{
			name:      "boundary_due",
			issued:    t0,
			exp:       t0.Add(60 * day),
			now:       t0.Add(53 * day),
			threshold: 7 * day,
			want:      accounts.RefreshNeeded,
		},
		{
			name:      "inside",
			issued:    t0,
			exp:       t0.Add(60 * day),
			now:       t0.Add(55 * day),
			threshold: 7 * day,
			want:      accounts.RefreshNeeded,
		},
		{
			name:      "custom_threshold_skip",
			issued:    t0,
			exp:       t0.Add(60 * day),
			now:       t0.Add(55 * day),
			threshold: 3 * day,
			want:      accounts.RefreshSkip,
		},
		{
			name:      "custom_threshold_refresh",
			issued:    t0,
			exp:       t0.Add(60 * day),
			now:       t0.Add(57 * day),
			threshold: 3 * day,
			want:      accounts.RefreshNeeded,
		},
		{
			name:      "expired",
			issued:    t0,
			exp:       t0.Add(60 * day),
			now:       t0.Add(60 * day),
			threshold: 7 * day,
			want:      accounts.RefreshExpired,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tok := accounts.Token{
				AccountID:   "acc_1",
				Kind:        accounts.TokenKindLongLived,
				ExpiresAt:   tc.exp,
				RefreshedAt: tc.issued,
				Source:      accounts.TokenSourceOAuth,
			}
			got := accounts.RefreshDue(tok, tc.now, tc.threshold)
			if got != tc.want {
				t.Errorf("RefreshDue(%s) = %s, want %s", tc.name, got, tc.want)
			}
		})
	}
}

package quota_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/graph"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
)

type fixtureEnvelope struct {
	Status int             `json:"_status"`
	Body   json.RawMessage `json:"body"`
}

func loadFixtureError(t *testing.T, name string) *errs.Error {
	t.Helper()
	path := filepath.Join("..", "..", "testdata", "fixtures", "threads", name)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading fixture %s: %v", path, err)
	}
	var env fixtureEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("unmarshaling fixture %s: %v", name, err)
	}
	return graph.Classify(env.Status, env.Body)
}

// T-08-02-6
// FR-065 AC1
func TestIsLimitError_FixtureTable(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		fixture string
		want    bool
	}{
		{name: "rate_limit_code_4", fixture: "error_rate_limit_4.json", want: true},
		{name: "rate_limit_code_17", fixture: "error_rate_limit_17.json", want: true},
		{name: "rate_limit_code_32", fixture: "error_rate_limit_32.json", want: true},
		{name: "rate_limit_code_613", fixture: "error_rate_limit_613.json", want: true},
		{name: "publishing_limit_code_9_subcode_2207042", fixture: "error_publishing_limit.json", want: true},
		{name: "token_expired_code_190", fixture: "error_token_expired.json", want: false},
		{name: "invalid_param_code_100", fixture: "error_invalid_param.json", want: false},
		{name: "internal_code_2", fixture: "error_internal.json", want: false},
		{name: "account_ineligible_code_10", fixture: "error_account_ineligible.json", want: false},
		{name: "private_profile_code_10", fixture: "error_private_profile.json", want: false},
		{name: "under_18_code_10", fixture: "error_under_18.json", want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := loadFixtureError(t, tc.fixture)
			if got := quota.IsLimitError(err); got != tc.want {
				t.Errorf("IsLimitError(%s) = %v, want %v (err=%+v)", tc.fixture, got, tc.want, err)
			}
			wrapped := fmt.Errorf("upstream write failed: %w", err)
			if got := quota.IsLimitError(wrapped); got != tc.want {
				t.Errorf("IsLimitError(wrapped %s) = %v, want %v", tc.fixture, got, tc.want)
			}
		})
	}

	t.Run("edge_cases", func(t *testing.T) {
		t.Parallel()
		if quota.IsLimitError(nil) {
			t.Error("IsLimitError(nil) = true, want false")
		}
		if quota.IsLimitError(errors.New("plain error")) {
			t.Error("IsLimitError(plain) = true, want false")
		}
		if !quota.IsLimitError(errs.New(errs.CodeQuotaExceeded, "quota exceeded")) {
			t.Error("IsLimitError(CodeQuotaExceeded) = false, want true")
		}
		if !quota.IsLimitError(errs.New(errs.CodeRateLimited, "rate limited")) {
			t.Error("IsLimitError(CodeRateLimited) = false, want true")
		}
		// Code 9 with a non-publishing-limit subcode must not match.
		otherCode9 := errs.New(errs.CodeUpstreamError, "other code 9", errs.WithUpstream(errs.UpstreamError{
			Code:    9,
			Subcode: 999999,
			Message: "unrelated error",
		}))
		if quota.IsLimitError(otherCode9) {
			t.Error("IsLimitError(code 9 / subcode 999999) = true, want false")
		}
	})
}

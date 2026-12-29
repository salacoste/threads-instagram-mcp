package errs_test

import (
	"regexp"
	"sort"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

// T-01-07-6
// FR-005 AC3
func TestCodes_WellFormed(t *testing.T) {
	// Hand-written from STORY-01-07 Scope and architecture section 10.
	categories := map[errs.Category]bool{
		"invalid_argument": true, "auth": true, "permission": true, "quota": true, "conflict": true,
		"not_found": true, "upstream": true, "unavailable": true, "internal": true, "confirmation": true,
	}
	wantCodes := []errs.Code{
		"account_ineligible",
		"account_required",
		"approval_expired",
		"approval_used",
		"circuit_open",
		"confirmation_code_invalid",
		"confirmation_denied",
		"confirmation_mismatch",
		"conflict",
		"internal",
		"invalid_argument",
		"kek_unavailable",
		"media_invalid",
		"media_unreachable",
		"missing_scope",
		"not_found",
		"policy_violation",
		"quota_exceeded",
		"rate_limited",
		"reauth_required",
		"tool_disabled",
		"unavailable",
		"unsupported_profile",
		"upstream_error",
		"url_blocked",
	}
	pattern := regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

	table := errs.Codes()

	if len(table) != len(wantCodes) {
		t.Fatalf("Codes() has %d entries, want the %d Wave 3 codes %v", len(table), len(wantCodes), wantCodes)
	}
	for i, want := range wantCodes {
		if table[i].Code != want {
			t.Errorf("Codes()[%d].Code = %q, want %q (table must be sorted by code)", i, table[i].Code, want)
		}
	}
	if !sort.SliceIsSorted(table, func(i, j int) bool { return table[i].Code < table[j].Code }) {
		t.Error("Codes() is not sorted by code")
	}
	for _, c := range table {
		if !categories[c.Category] {
			t.Errorf("code %q has category %q, not one of the ten section 10 categories", c.Code, c.Category)
		}
		if c.Hint == "" {
			t.Errorf("code %q has an empty hint", c.Code)
		}
		if !pattern.MatchString(string(c.Code)) {
			t.Errorf("code %q does not match %s", c.Code, pattern)
		}
	}

	// Codes() returns a copy: mutating it must not change the table.
	if len(table) > 0 {
		table[0].Hint = "tampered"
		table[0].Code = "tampered"
		if again := errs.Codes(); again[0].Code == "tampered" || again[0].Hint == "tampered" {
			t.Error("Codes() exposes its internal table; it must return a copy")
		}
	}
}

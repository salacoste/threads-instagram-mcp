package tools_test

import (
	"encoding/json"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

// T-16-04-2
// FR-111 AC1
func TestParseIGListMediaArgs_Bounds(t *testing.T) {
	const acct = domain.AccountID("acc_1")
	validCursor := tools.EncodeIGCursor(acct, "after_tok_1")
	foreignCursor := tools.EncodeIGCursor(domain.AccountID("acc_other"), "after_tok_2")

	cases := []struct {
		name       string
		raw        string
		wantLimit  int
		wantCursor string
		wantField  string
	}{
		{name: "default", raw: `{}`, wantLimit: 25},
		{name: "min-limit-1", raw: `{"limit":1}`, wantLimit: 1},
		{name: "max-limit-100", raw: `{"limit":100}`, wantLimit: 100},
		{name: "limit-0-rejected", raw: `{"limit":0}`, wantField: "limit"},
		{name: "limit-101-rejected", raw: `{"limit":101}`, wantField: "limit"},
		{name: "malformed-cursor", raw: `{"cursor":"!!!not-base64!!!"}`, wantField: "cursor"},
		{name: "foreign-account-cursor", raw: `{"cursor":"` + foreignCursor + `"}`, wantField: "cursor"},
		{name: "valid-cursor", raw: `{"limit":10,"cursor":"` + validCursor + `"}`, wantLimit: 10, wantCursor: "after_tok_1"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tools.ParseIGListMediaArgs(json.RawMessage(tc.raw), acct)
			if tc.wantField != "" {
				e, ok := errs.As(err)
				if !ok || e.Code != errs.CodeInvalidArgument {
					t.Fatalf("err = %v, want invalid_argument", err)
				}
				if f, _ := e.Details["field"].(string); f != tc.wantField {
					t.Errorf("details.field = %q, want %q", f, tc.wantField)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.Limit != tc.wantLimit {
				t.Errorf("Limit = %d, want %d", got.Limit, tc.wantLimit)
			}
			if got.Cursor != tc.wantCursor {
				t.Errorf("Cursor = %q, want %q", got.Cursor, tc.wantCursor)
			}
		})
	}
}

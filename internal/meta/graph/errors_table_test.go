package graph_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/graph"
)

type errorFixture struct {
	Status int             `json:"_status"`
	Body   json.RawMessage `json:"body"`
}

func loadErrorFixture(t *testing.T, path string) (int, []byte) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture %s: %v", path, err)
	}
	var fx errorFixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatalf("unmarshal fixture %s: %v", path, err)
	}
	// Fixtures with non-JSON responses store body as a JSON string.
	var strBody string
	if err := json.Unmarshal(fx.Body, &strBody); err == nil {
		return fx.Status, []byte(strBody)
	}
	return fx.Status, fx.Body
}

// T-04-01-8
// FR-005 AC3
func TestClassify_ErrorTable(t *testing.T) {
	dir := filepath.Join("..", "..", "..", "testdata", "fixtures", "threads", "errors")

	cases := []struct {
		file          string
		wantCode      errs.Code
		wantCategory  errs.Category
		wantRetryable bool
		wantRetryS    bool
	}{
		{"code_4.json", errs.CodeRateLimited, errs.CategoryQuota, true, true},
		{"code_17.json", errs.CodeRateLimited, errs.CategoryQuota, true, true},
		{"code_32.json", errs.CodeRateLimited, errs.CategoryQuota, true, true},
		{"code_613.json", errs.CodeRateLimited, errs.CategoryQuota, true, true},
		{"code_190.json", errs.CodeReauthRequired, errs.CategoryAuth, false, false},
		{"code_190_subcode_463.json", errs.CodeReauthRequired, errs.CategoryAuth, false, false},
		{"code_10.json", errs.CodeMissingScope, errs.CategoryPermission, false, false},
		{"code_200.json", errs.CodeMissingScope, errs.CategoryPermission, false, false},
		{"code_100.json", errs.CodeInvalidArgument, errs.CategoryInvalidArgument, false, false},
		{"code_100_subcode_33.json", errs.CodeNotFound, errs.CategoryNotFound, false, false},
		{"code_1.json", errs.CodeUnavailable, errs.CategoryUnavailable, true, false},
		{"code_2.json", errs.CodeUnavailable, errs.CategoryUnavailable, true, false},
		{"http_503_html.json", errs.CodeUnavailable, errs.CategoryUnavailable, true, false},
		{"code_99999.json", errs.CodeUpstreamError, errs.CategoryUpstream, false, false},
		{"http_400_non_json.json", errs.CodeUpstreamError, errs.CategoryUpstream, false, false},
		{"long_injection_message.json", errs.CodeInvalidArgument, errs.CategoryInvalidArgument, false, false},
	}

	covered := make(map[string]bool, len(cases))
	for _, tc := range cases {
		covered[tc.file] = true
		t.Run(tc.file, func(t *testing.T) {
			status, body := loadErrorFixture(t, filepath.Join(dir, tc.file))
			got := graph.Classify(status, body)
			if got == nil {
				t.Fatalf("Classify(%s) returned nil", tc.file)
			}
			if got.Code != tc.wantCode {
				t.Errorf("Code = %q, want %q", got.Code, tc.wantCode)
			}
			if got.Category != tc.wantCategory {
				t.Errorf("Category = %q, want %q", got.Category, tc.wantCategory)
			}
			if got.Retryable != tc.wantRetryable {
				t.Errorf("Retryable = %v, want %v", got.Retryable, tc.wantRetryable)
			}
			if strings.TrimSpace(got.Hint) == "" {
				t.Errorf("Hint is empty")
			}
			if tc.wantRetryS {
				retryS, _ := got.Details["retry_after_s"].(int)
				if retryS <= 0 {
					t.Errorf("details.retry_after_s = %v, want > 0", got.Details["retry_after_s"])
				}
			}
		})
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir %s: %v", dir, err)
	}
	for _, ent := range entries {
		if !ent.IsDir() && strings.HasSuffix(ent.Name(), ".json") && !covered[ent.Name()] {
			t.Errorf("error fixture %q is not covered by TestClassify_ErrorTable", ent.Name())
		}
	}
}

// T-04-01-9
// FR-005 AC2, NFR-SEC-4
func TestClassify_UpstreamMessageUntrustedTruncated(t *testing.T) {
	path := filepath.Join("..", "..", "..", "testdata", "fixtures", "threads", "errors", "long_injection_message.json")
	status, body := loadErrorFixture(t, path)

	got := graph.Classify(status, body)
	if got == nil {
		t.Fatal("Classify returned nil")
	}
	if got.Upstream == nil {
		t.Fatal("Upstream is nil")
	}
	if !strings.HasPrefix(got.Upstream.Message, "[untrusted] ") {
		t.Errorf("Upstream.Message = %q, want prefix [untrusted] ", got.Upstream.Message)
	}
	payload := strings.TrimPrefix(got.Upstream.Message, "[untrusted] ")
	payload = strings.TrimSuffix(payload, "…")
	if n := utf8.RuneCountInString(payload); n > 300 {
		t.Errorf("Upstream.Message payload rune count = %d, want <= 300", n)
	}
	if !strings.HasSuffix(got.Upstream.Message, "…") {
		t.Errorf("Upstream.Message expected truncation ellipsis for 2000-char input")
	}
	if got.Upstream.Code != 100 {
		t.Errorf("Upstream.Code = %d, want 100", got.Upstream.Code)
	}
	if got.Upstream.Subcode != 99 {
		t.Errorf("Upstream.Subcode = %d, want 99", got.Upstream.Subcode)
	}
	if got.Upstream.FBTraceID != "A_TRACE_INJ_01" {
		t.Errorf("Upstream.FBTraceID = %q, want A_TRACE_INJ_01", got.Upstream.FBTraceID)
	}
}

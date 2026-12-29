package tools_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram/dmwindow"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

// T-20-05-1
// FR-123 AC2
// NFR-COMP-4
func TestDecideIGDMSend_PolicyMatrix(t *testing.T) {
	t0 := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

	stdOpen := dmwindow.Evaluate(t0, t0.Add(23*time.Hour+59*time.Minute))
	stdClosedHAOpen := dmwindow.Evaluate(t0, t0.Add(24*time.Hour+1*time.Minute))
	haClosed := dmwindow.Evaluate(t0, t0.Add(7*24*time.Hour+1*time.Minute))
	noUserMsg := dmwindow.Evaluate(time.Time{}, t0)

	cases := []struct {
		name                string
		window              dmwindow.Window
		humanAgentRequested bool
		humanAgentEnabled   bool
		text                string
		wantAllowed         bool
		wantTag             string
		wantErrCode         errs.Code
		wantReason          string
		wantField           string
	}{
		{
			name:        "standard-open",
			window:      stdOpen,
			text:        "Yes, we ship to Berlin.",
			wantAllowed: true,
			wantTag:     "",
		},
		{
			name:        "standard-closed-no-tag",
			window:      stdClosedHAOpen,
			text:        "Checking in",
			wantAllowed: false,
			wantErrCode: errs.CodePolicyViolation,
			wantReason:  "outside_24h_window",
		},
		{
			name:                "tag-open-enabled",
			window:              stdClosedHAOpen,
			humanAgentRequested: true,
			humanAgentEnabled:   true,
			text:                "Human agent follow-up",
			wantAllowed:         true,
			wantTag:             "HUMAN_AGENT",
		},
		{
			name:                "tag-open-disabled",
			window:              stdClosedHAOpen,
			humanAgentRequested: true,
			humanAgentEnabled:   false,
			text:                "Human agent follow-up",
			wantAllowed:         false,
			wantErrCode:         errs.CodePolicyViolation,
			wantReason:          "human_agent_not_enabled",
		},
		{
			name:                "tag-closed",
			window:              haClosed,
			humanAgentRequested: true,
			humanAgentEnabled:   true,
			text:                "Too late even for human agent",
			wantAllowed:         false,
			wantErrCode:         errs.CodePolicyViolation,
			wantReason:          "outside_human_agent_window",
		},
		{
			name:        "no-user-message",
			window:      noUserMsg,
			text:        "Cold outreach",
			wantAllowed: false,
			wantErrCode: errs.CodePolicyViolation,
			wantReason:  "no_user_message",
		},
		{
			name:        "text-empty",
			window:      stdOpen,
			text:        "   ",
			wantAllowed: false,
			wantErrCode: errs.CodeInvalidArgument,
			wantField:   "text",
		},
		{
			name:        "text-1001",
			window:      stdOpen,
			text:        strings.Repeat("a", 1001),
			wantAllowed: false,
			wantErrCode: errs.CodeInvalidArgument,
			wantField:   "text",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dec, err := tools.DecideIGDMSend(tc.window, tc.humanAgentRequested, tc.humanAgentEnabled, tc.text)
			if tc.wantErrCode == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if dec.Allowed != tc.wantAllowed || dec.Tag != tc.wantTag {
					t.Fatalf("decision = %+v, want Allowed=%v Tag=%q", dec, tc.wantAllowed, tc.wantTag)
				}
				return
			}

			if err == nil {
				t.Fatalf("expected error %q, got nil (decision=%+v)", tc.wantErrCode, dec)
			}
			if dec.Allowed {
				t.Errorf("decision.Allowed = true on error, want false")
			}
			e, ok := errs.As(err)
			if !ok {
				t.Fatalf("expected *errs.Error, got %T: %v", err, err)
			}
			if e.Code != tc.wantErrCode {
				t.Errorf("code = %q, want %q", e.Code, tc.wantErrCode)
			}
			if e.Retryable {
				t.Errorf("retryable = true, want false")
			}
			if tc.wantReason != "" {
				if dec.Reason != tc.wantReason {
					t.Errorf("decision.Reason = %q, want %q", dec.Reason, tc.wantReason)
				}
				if gotReason, _ := e.Details["reason"].(string); gotReason != tc.wantReason {
					t.Errorf("details.reason = %q, want %q", gotReason, tc.wantReason)
				}
			}
			if tc.wantField != "" {
				if gotField, _ := e.Details["field"].(string); gotField != tc.wantField {
					t.Errorf("details.field = %q, want %q", gotField, tc.wantField)
				}
			}
		})
	}

	t.Run("schedule_at-rejected", func(t *testing.T) {
		_, err := tools.ParseIGDMSendArgs(json.RawMessage(`{"recipient_igsid":"igsid_100","text":"hi","schedule_at":"2026-12-29T12:00:00Z"}`))
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument {
			t.Fatalf("expected invalid_argument for schedule_at, got %v", err)
		}
		if e.Details["field"] != "schedule_at" {
			t.Errorf("details.field = %v, want schedule_at", e.Details["field"])
		}
	})

	t.Run("dry_run-parsed", func(t *testing.T) {
		args, err := tools.ParseIGDMSendArgs(json.RawMessage(`{"recipient_igsid":"igsid_100","text":"hello","dry_run":true}`))
		if err != nil {
			t.Fatalf("ParseIGDMSendArgs(dry_run): %v", err)
		}
		if !args.DryRun {
			t.Errorf("DryRun = false, want true")
		}
	})
}

func TestParseIGPrivateReplyArgs(t *testing.T) {
	t.Run("valid-with-dry-run", func(t *testing.T) {
		args, err := tools.ParseIGPrivateReplyArgs(json.RawMessage(`{"comment_id":"igc_1","text":"Thanks!","dry_run":true}`))
		if err != nil {
			t.Fatalf("ParseIGPrivateReplyArgs: %v", err)
		}
		if args.CommentID != "igc_1" || args.Text != "Thanks!" || !args.DryRun {
			t.Errorf("got %+v", args)
		}
	})

	t.Run("1000-bytes-ok", func(t *testing.T) {
		raw, _ := json.Marshal(map[string]any{
			"comment_id": "igc_1",
			"text":       strings.Repeat("a", 1000),
		})
		if _, err := tools.ParseIGPrivateReplyArgs(raw); err != nil {
			t.Fatalf("expected 1000 bytes to pass, got %v", err)
		}
	})

	t.Run("1001-utf8-bytes-rejected", func(t *testing.T) {
		// 501 two-byte characters = 1002 UTF-8 bytes (> 1000 byte limit)
		raw, _ := json.Marshal(map[string]any{
			"comment_id": "igc_1",
			"text":       strings.Repeat("é", 501),
		})
		_, err := tools.ParseIGPrivateReplyArgs(raw)
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument {
			t.Fatalf("err = %v, want invalid_argument", err)
		}
		if e.Details["field"] != "text" {
			t.Errorf("details.field = %v, want text", e.Details["field"])
		}
	})

	t.Run("missing-comment-id", func(t *testing.T) {
		_, err := tools.ParseIGPrivateReplyArgs(json.RawMessage(`{"text":"hello"}`))
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument || e.Details["field"] != "comment_id" {
			t.Fatalf("err = %v, want invalid_argument(comment_id)", err)
		}
	})

	t.Run("empty-text", func(t *testing.T) {
		_, err := tools.ParseIGPrivateReplyArgs(json.RawMessage(`{"comment_id":"igc_1","text":"   "}`))
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument || e.Details["field"] != "text" {
			t.Fatalf("err = %v, want invalid_argument(text)", err)
		}
	})
}

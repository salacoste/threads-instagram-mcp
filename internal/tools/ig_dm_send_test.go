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

func TestParseIGDMSetProfile_Validation(t *testing.T) {
	t.Run("valid-full", func(t *testing.T) {
		intent, err := tools.ParseIGDMSetProfile(map[string]any{
			"account": "creator",
			"ice_breakers": []map[string]any{
				{"question": "Shipping?", "payload": "SHIP"},
				{"question": "Pricing?", "payload": "PRICE"},
			},
			"persistent_menu": []map[string]any{
				{"type": "postback", "title": "Support", "payload": "SUPPORT"},
				{"type": "web_url", "title": "Shop", "url": "https://example.com/shop"},
			},
			"clear":   []string{"ice_breakers"},
			"dry_run": true,
		})
		if err != nil {
			t.Fatalf("ParseIGDMSetProfile: %v", err)
		}
		if len(intent.IceBreakers) != 2 || len(intent.PersistentMenu) != 2 || len(intent.Clear) != 1 || !intent.DryRun {
			t.Fatalf("unexpected intent: %+v", intent)
		}
	})

	t.Run("5-ice-breakers-rejected", func(t *testing.T) {
		ibs := make([]map[string]any, 5)
		for i := range ibs {
			ibs[i] = map[string]any{"question": "Q", "payload": "P"}
		}
		_, err := tools.ParseIGDMSetProfile(map[string]any{"ice_breakers": ibs})
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument || e.Details["field"] != "ice_breakers" {
			t.Fatalf("err = %v, want invalid_argument(ice_breakers)", err)
		}
	})

	t.Run("4-persistent-menu-items-rejected", func(t *testing.T) {
		items := make([]map[string]any, 4)
		for i := range items {
			items[i] = map[string]any{"type": "postback", "title": "T", "payload": "P"}
		}
		_, err := tools.ParseIGDMSetProfile(map[string]any{"persistent_menu": items})
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument || e.Details["field"] != "persistent_menu" {
			t.Fatalf("err = %v, want invalid_argument(persistent_menu)", err)
		}
	})

	t.Run("web-url-http-rejected", func(t *testing.T) {
		_, err := tools.ParseIGDMSetProfile(map[string]any{
			"persistent_menu": []map[string]any{
				{"type": "web_url", "title": "Insecure", "url": "http://example.com"},
			},
		})
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument {
			t.Fatalf("err = %v, want invalid_argument", err)
		}
	})

	t.Run("postback-missing-payload-rejected", func(t *testing.T) {
		_, err := tools.ParseIGDMSetProfile(map[string]any{
			"persistent_menu": []map[string]any{
				{"type": "postback", "title": "NoPayload"},
			},
		})
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument {
			t.Fatalf("err = %v, want invalid_argument", err)
		}
	})

	t.Run("invalid-clear-field-rejected", func(t *testing.T) {
		_, err := tools.ParseIGDMSetProfile(map[string]any{
			"clear": []string{"unknown_field"},
		})
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument || e.Details["field"] != "clear" {
			t.Fatalf("err = %v, want invalid_argument(clear)", err)
		}
	})

	t.Run("empty-payload-rejected", func(t *testing.T) {
		_, err := tools.ParseIGDMSetProfile(map[string]any{"account": "creator"})
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument {
			t.Fatalf("err = %v, want invalid_argument", err)
		}
	})

	t.Run("catalog-entry-well-formed", func(t *testing.T) {
		entry := tools.DMProfileCatalogEntry()
		if entry.Name != "ig_dm_set_profile" || entry.Toolset != "ig.dm" || entry.Class != tools.ClassWrite {
			t.Fatalf("unexpected catalog entry: %+v", entry)
		}
	})
}

func TestParseIGDMRichSend_Validation(t *testing.T) {
	t.Run("13-quick-replies-and-20-rune-title-ok", func(t *testing.T) {
		qrs := make([]map[string]any, 13)
		for i := range qrs {
			qrs[i] = map[string]any{
				"title":   strings.Repeat("é", 20),
				"payload": "P",
			}
		}
		args, err := tools.ParseIGDMRichSend(map[string]any{
			"recipient_igsid": "igsid_1",
			"text":            "Choose one",
			"quick_replies":   qrs,
			"reply_to_mid":    "mid_prev",
		})
		if err != nil {
			t.Fatalf("ParseIGDMRichSend: %v", err)
		}
		if len(args.QuickReplies) != 13 || args.ReplyToMID != "mid_prev" || !args.HasRichFields() {
			t.Fatalf("unexpected args: %+v", args)
		}
	})

	t.Run("14-quick-replies-rejected", func(t *testing.T) {
		qrs := make([]map[string]any, 14)
		for i := range qrs {
			qrs[i] = map[string]any{"title": "Opt", "payload": "P"}
		}
		_, err := tools.ParseIGDMRichSend(map[string]any{
			"recipient_igsid": "igsid_1",
			"text":            "Too many",
			"quick_replies":   qrs,
		})
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument || e.Details["field"] != "quick_replies" {
			t.Fatalf("err = %v, want invalid_argument(quick_replies)", err)
		}
	})

	t.Run("21-char-quick-reply-title-rejected", func(t *testing.T) {
		_, err := tools.ParseIGDMRichSend(map[string]any{
			"recipient_igsid": "igsid_1",
			"text":            "Title too long",
			"quick_replies": []map[string]any{
				{"title": strings.Repeat("a", 21), "payload": "P"},
			},
		})
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument || e.Details["field"] != "quick_replies" {
			t.Fatalf("err = %v, want invalid_argument(quick_replies)", err)
		}
	})

	t.Run("media-attachment-without-text-ok", func(t *testing.T) {
		args, err := tools.ParseIGDMRichSend(map[string]any{
			"recipient_igsid": "igsid_1",
			"media_attachment": map[string]any{
				"type": "image",
				"url":  "https://cdn.example.com/photo.jpg",
			},
		})
		if err != nil {
			t.Fatalf("ParseIGDMRichSend(media only): %v", err)
		}
		if args.MediaAttachment == nil || args.MediaAttachment.Type != "image" {
			t.Fatalf("unexpected media_attachment: %+v", args.MediaAttachment)
		}
	})

	t.Run("media-attachment-http-rejected", func(t *testing.T) {
		_, err := tools.ParseIGDMRichSend(map[string]any{
			"recipient_igsid": "igsid_1",
			"media_attachment": map[string]any{
				"type": "image",
				"url":  "http://127.0.0.1/secret.png",
			},
		})
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument {
			t.Fatalf("err = %v, want invalid_argument", err)
		}
	})

	t.Run("reaction-without-text-ok", func(t *testing.T) {
		args, err := tools.ParseIGDMRichSend(map[string]any{
			"recipient_igsid": "igsid_1",
			"reaction": map[string]any{
				"action": "react",
				"mid":    "mid_1",
				"emoji":  "❤️",
			},
		})
		if err != nil {
			t.Fatalf("ParseIGDMRichSend(reaction): %v", err)
		}
		if args.Reaction == nil || args.Reaction.Action != "react" || args.Reaction.Emoji != "❤️" {
			t.Fatalf("unexpected reaction: %+v", args.Reaction)
		}
	})

	t.Run("reaction-react-missing-emoji-rejected", func(t *testing.T) {
		_, err := tools.ParseIGDMRichSend(map[string]any{
			"recipient_igsid": "igsid_1",
			"reaction": map[string]any{
				"action": "react",
				"mid":    "mid_1",
			},
		})
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument || e.Details["field"] != "reaction.emoji" {
			t.Fatalf("err = %v, want invalid_argument(reaction.emoji)", err)
		}
	})

	t.Run("reaction-unreact-without-emoji-ok", func(t *testing.T) {
		args, err := tools.ParseIGDMRichSend(map[string]any{
			"recipient_igsid": "igsid_1",
			"reaction": map[string]any{
				"action": "unreact",
				"mid":    "mid_1",
			},
		})
		if err != nil {
			t.Fatalf("ParseIGDMRichSend(unreact): %v", err)
		}
		if args.Reaction == nil || args.Reaction.Action != "unreact" {
			t.Fatalf("unexpected reaction: %+v", args.Reaction)
		}
	})
}

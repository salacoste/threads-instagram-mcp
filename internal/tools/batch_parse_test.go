package tools

import (
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

func TestBatchCatalog_Entries(t *testing.T) {
	entries := BatchCatalog()
	if len(entries) != 2 {
		t.Fatalf("len(BatchCatalog()) = %d, want 2", len(entries))
	}
	byName := make(map[string]Entry, len(entries))
	for _, e := range entries {
		byName[e.Name] = e
	}

	ig, ok := byName["ig_batch_comment_actions"]
	if !ok {
		t.Fatalf("missing ig_batch_comment_actions entry")
	}
	if ig.Toolset != ToolsetIGModeration || ig.Class != ClassWrite || !ig.Annotations.OpenWorldHint {
		t.Errorf("unexpected ig_batch_comment_actions metadata: %+v", ig)
	}

	th, ok := byName["threads_batch_reply_actions"]
	if !ok {
		t.Fatalf("missing threads_batch_reply_actions entry")
	}
	if th.Toolset != ToolsetThreadsModeration || th.Class != ClassWrite || !th.Annotations.OpenWorldHint {
		t.Errorf("unexpected threads_batch_reply_actions metadata: %+v", th)
	}
}

func TestParseIGBatchCommentActions_ValidAllOps(t *testing.T) {
	raw := map[string]any{
		"account": "ig_acct",
		"dry_run": true,
		"actions": []map[string]any{
			{"op": "reply", "comment_id": "c1", "text": "thanks"},
			{"op": "comment", "media_id": "m1", "text": "first!"},
			{"op": "hide", "comment_id": "c2"},
			{"op": "unhide", "comment_id": "c3"},
			{"op": "delete", "comment_id": "c4"},
			{"op": "private_reply", "comment_id": "c5", "text": "DM reply"},
		},
	}

	intent, err := ParseIGBatchCommentActions(raw)
	if err != nil {
		t.Fatalf("ParseIGBatchCommentActions: %v", err)
	}
	if intent.Account != "ig_acct" || !intent.DryRun || len(intent.Actions) != 6 {
		t.Fatalf("unexpected intent: %+v", intent)
	}
	if !intent.HasDestructive() {
		t.Errorf("HasDestructive() = false, want true")
	}
	if !intent.HasPrivateReply() {
		t.Errorf("HasPrivateReply() = false, want true")
	}
}

func TestParseIGBatchCommentActions_ValidationErrors(t *testing.T) {
	tooMany := make([]map[string]any, 51)
	for i := range tooMany {
		tooMany[i] = map[string]any{"op": "hide", "comment_id": "c1"}
	}

	// 334 3-byte UTF-8 runes = 1002 bytes > 1000 byte limit for private_reply.
	over1000Bytes := strings.Repeat("€", 334)

	cases := []struct {
		name string
		raw  map[string]any
	}{
		{"empty map", map[string]any{}},
		{"empty actions", map[string]any{"actions": []any{}}},
		{"over 50 actions", map[string]any{"actions": tooMany}},
		{"unknown op", map[string]any{"actions": []map[string]any{{"op": "pin", "comment_id": "c1"}}}},
		{"reply missing comment_id", map[string]any{"actions": []map[string]any{{"op": "reply", "text": "hi"}}}},
		{"reply empty text", map[string]any{"actions": []map[string]any{{"op": "reply", "comment_id": "c1", "text": "   "}}}},
		{"reply over 2200 runes", map[string]any{"actions": []map[string]any{{"op": "reply", "comment_id": "c1", "text": strings.Repeat("a", 2201)}}}},
		{"comment missing media_id", map[string]any{"actions": []map[string]any{{"op": "comment", "text": "hi"}}}},
		{"hide missing comment_id", map[string]any{"actions": []map[string]any{{"op": "hide"}}}},
		{"delete missing comment_id", map[string]any{"actions": []map[string]any{{"op": "delete"}}}},
		{"private_reply missing comment_id", map[string]any{"actions": []map[string]any{{"op": "private_reply", "text": "hi"}}}},
		{"private_reply over 1000 bytes", map[string]any{"actions": []map[string]any{{"op": "private_reply", "comment_id": "c1", "text": over1000Bytes}}}},
		{"unknown field", map[string]any{"actions": []map[string]any{{"op": "hide", "comment_id": "c1"}}, "bogus": true}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseIGBatchCommentActions(tc.raw)
			if err == nil {
				t.Fatalf("expected error, got nil")
			}
			de, ok := errs.As(err)
			if !ok || de.Code != errs.CodeInvalidArgument {
				t.Fatalf("err = %v, want CodeInvalidArgument", err)
			}
		})
	}
}

func TestParseThreadsBatchReplyActions_ValidAllOps(t *testing.T) {
	raw := map[string]any{
		"account": "th_acct",
		"actions": []map[string]any{
			{"op": "reply", "post_id": "p1", "text": "reply to post"},
			{"op": "reply", "reply_id": "r0", "text": "reply to reply"},
			{"op": "hide", "reply_id": "r1"},
			{"op": "unhide", "reply_id": "r2"},
			{"op": "approve_pending", "reply_id": "r3"},
			{"op": "ignore_pending", "reply_id": "r4"},
		},
	}

	intent, err := ParseThreadsBatchReplyActions(raw)
	if err != nil {
		t.Fatalf("ParseThreadsBatchReplyActions: %v", err)
	}
	if intent.Account != "th_acct" || len(intent.Actions) != 6 {
		t.Fatalf("unexpected intent: %+v", intent)
	}
	if intent.Actions[0].Op != domain.ThreadsBatchOpReply || intent.Actions[4].Op != domain.ThreadsBatchOpApprovePending {
		t.Fatalf("unexpected ops: %+v", intent.Actions)
	}
}

func TestParseThreadsBatchReplyActions_ValidationErrors(t *testing.T) {
	tooMany := make([]map[string]any, 51)
	for i := range tooMany {
		tooMany[i] = map[string]any{"op": "hide", "reply_id": "r1"}
	}

	cases := []struct {
		name string
		raw  map[string]any
	}{
		{"empty map", map[string]any{}},
		{"empty actions", map[string]any{"actions": []any{}}},
		{"over 50 actions", map[string]any{"actions": tooMany}},
		{"unknown op", map[string]any{"actions": []map[string]any{{"op": "delete", "reply_id": "r1"}}}},
		{"reply missing target", map[string]any{"actions": []map[string]any{{"op": "reply", "text": "hi"}}}},
		{"reply empty text", map[string]any{"actions": []map[string]any{{"op": "reply", "post_id": "p1", "text": "  "}}}},
		{"reply over 500 graphemes", map[string]any{"actions": []map[string]any{{"op": "reply", "post_id": "p1", "text": strings.Repeat("a", 501)}}}},
		{"hide missing reply_id", map[string]any{"actions": []map[string]any{{"op": "hide"}}}},
		{"unhide missing reply_id", map[string]any{"actions": []map[string]any{{"op": "unhide"}}}},
		{"approve_pending missing reply_id", map[string]any{"actions": []map[string]any{{"op": "approve_pending"}}}},
		{"ignore_pending missing reply_id", map[string]any{"actions": []map[string]any{{"op": "ignore_pending"}}}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseThreadsBatchReplyActions(tc.raw)
			if err == nil {
				t.Fatalf("expected error, got nil")
			}
			de, ok := errs.As(err)
			if !ok || de.Code != errs.CodeInvalidArgument {
				t.Fatalf("err = %v, want CodeInvalidArgument", err)
			}
		})
	}
}

func TestSubOpToPolicyAction(t *testing.T) {
	cases := []struct {
		platform string
		op       string
		want     string
	}{
		{"ig", "delete", "ig_delete_comment"},
		{"ig", "hide", "ig_hide_comment"},
		{"ig", "unhide", "ig_hide_comment"},
		{"ig", "reply", "ig_reply_comment"},
		{"ig", "comment", "ig_reply_comment"},
		{"ig", "private_reply", "ig_private_reply"},
		{"threads", "reply", "threads_reply"},
		{"threads", "hide", "threads_hide_reply"},
		{"threads", "unhide", "threads_unhide_reply"},
		{"threads", "approve_pending", "threads_review_pending_reply"},
		{"threads", "ignore_pending", "threads_review_pending_reply"},
		{"ig", "unknown", ""},
		{"unknown", "reply", ""},
	}

	for _, tc := range cases {
		if got := SubOpToPolicyAction(tc.platform, tc.op); got != tc.want {
			t.Errorf("SubOpToPolicyAction(%q, %q) = %q, want %q", tc.platform, tc.op, got, tc.want)
		}
	}
}

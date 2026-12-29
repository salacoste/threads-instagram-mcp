package tools_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

// T-17-02-1
// FR-114 AC1
func TestParseIGReplyComment_Validation(t *testing.T) {
	cases := []struct {
		name      string
		in        tools.IGReplyCommentInput
		wantErr   bool
		wantField string
	}{
		{
			name:      "empty",
			in:        tools.IGReplyCommentInput{CommentID: "igc_001", Text: ""},
			wantErr:   true,
			wantField: "text",
		},
		{
			name:      "whitespace",
			in:        tools.IGReplyCommentInput{CommentID: "igc_001", Text: "   \t\n  "},
			wantErr:   true,
			wantField: "text",
		},
		{
			name:    "2200-ok",
			in:      tools.IGReplyCommentInput{AccountID: "acct_1", CommentID: "igc_001", Text: strings.Repeat("a", 2200)},
			wantErr: false,
		},
		{
			name:      "2201-too-long",
			in:        tools.IGReplyCommentInput{CommentID: "igc_001", Text: strings.Repeat("a", 2201)},
			wantErr:   true,
			wantField: "text",
		},
		{
			name:      "missing-comment-id",
			in:        tools.IGReplyCommentInput{CommentID: "   ", Text: "Thanks"},
			wantErr:   true,
			wantField: "comment_id",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tools.ParseIGReplyComment(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseIGReplyComment(%s) succeeded with %+v, want invalid_argument", tc.name, got)
				}
				e, ok := errs.As(err)
				if !ok || e.Code != errs.CodeInvalidArgument {
					t.Fatalf("err = %v, want errs.CodeInvalidArgument", err)
				}
				if e.Details["field"] != tc.wantField {
					t.Errorf("details.field = %v, want %q", e.Details["field"], tc.wantField)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseIGReplyComment(%s) unexpected error: %v", tc.name, err)
			}
			if got.Kind() != domain.KindIGCommentReply {
				t.Errorf("Kind() = %q, want %q", got.Kind(), domain.KindIGCommentReply)
			}
			if got.CommentID != tc.in.CommentID || got.Text != tc.in.Text {
				t.Errorf("got = %+v, want comment_id=%q len(text)=%d", got, tc.in.CommentID, len(tc.in.Text))
			}
		})
	}
}

func TestParseIGEngagementArgs(t *testing.T) {
	t.Run("toggle-comments-valid", func(t *testing.T) {
		got, err := tools.ParseIGToggleCommentsArgs(json.RawMessage(`{"media_id":"igm_1","comment_enabled":false,"dry_run":true}`))
		if err != nil {
			t.Fatalf("ParseIGToggleCommentsArgs: %v", err)
		}
		if got.MediaID != "igm_1" || got.CommentEnabled || !got.DryRun {
			t.Errorf("got %+v", got)
		}
	})

	t.Run("toggle-comments-missing-bool", func(t *testing.T) {
		_, err := tools.ParseIGToggleCommentsArgs(json.RawMessage(`{"media_id":"igm_1"}`))
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument || e.Details["field"] != "comment_enabled" {
			t.Fatalf("err = %v, want invalid_argument(comment_enabled)", err)
		}
	})

	t.Run("delete-media-valid", func(t *testing.T) {
		got, err := tools.ParseIGDeleteMediaArgs(json.RawMessage(`{"media_id":"igm_9","dry_run":true}`))
		if err != nil {
			t.Fatalf("ParseIGDeleteMediaArgs: %v", err)
		}
		if got.MediaID != "igm_9" || !got.DryRun {
			t.Errorf("got %+v", got)
		}
	})

	t.Run("delete-media-missing-id", func(t *testing.T) {
		_, err := tools.ParseIGDeleteMediaArgs(json.RawMessage(`{}`))
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument || e.Details["field"] != "media_id" {
			t.Fatalf("err = %v, want invalid_argument(media_id)", err)
		}
	})

	t.Run("list-collab-invites-defaults-and-cursor", func(t *testing.T) {
		cur := tools.EncodeIGCursor("acct_1", "CUR_NEXT")
		raw, _ := json.Marshal(map[string]any{"limit": 10, "cursor": cur})
		got, err := tools.ParseIGListCollabInvitesArgs(raw, "acct_1")
		if err != nil {
			t.Fatalf("ParseIGListCollabInvitesArgs: %v", err)
		}
		if got.Limit != 10 || got.Cursor != "CUR_NEXT" {
			t.Errorf("got %+v", got)
		}

		// Foreign account cursor must be rejected.
		if _, err := tools.ParseIGListCollabInvitesArgs(raw, "acct_2"); err == nil {
			t.Fatalf("expected foreign-account cursor error")
		}
	})

	t.Run("respond-collab-invite-valid", func(t *testing.T) {
		got, err := tools.ParseIGRespondCollabInviteArgs(json.RawMessage(`{"media_id":"igm_c1","accept":true,"dry_run":true}`))
		if err != nil {
			t.Fatalf("ParseIGRespondCollabInviteArgs: %v", err)
		}
		if got.MediaID != "igm_c1" || !got.Accept || !got.DryRun {
			t.Errorf("got %+v", got)
		}
	})

	t.Run("respond-collab-invite-missing-accept", func(t *testing.T) {
		_, err := tools.ParseIGRespondCollabInviteArgs(json.RawMessage(`{"media_id":"igm_c1"}`))
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument || e.Details["field"] != "accept" {
			t.Fatalf("err = %v, want invalid_argument(accept)", err)
		}
	})
}

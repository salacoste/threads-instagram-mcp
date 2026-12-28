package tools_test

import (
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

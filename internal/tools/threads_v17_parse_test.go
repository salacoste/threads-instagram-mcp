package tools_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

func TestParsePollAttachment(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		raw       any
		want      *threads.PollAttachment
		wantField string
	}{
		{
			name: "nil_input_returns_nil",
			raw:  nil,
			want: nil,
		},
		{
			name: "typed_nil_pointer_returns_nil",
			raw:  (*threads.PollAttachment)(nil),
			want: nil,
		},
		{
			name: "json_null_returns_nil",
			raw:  json.RawMessage("null"),
			want: nil,
		},
		{
			name: "map_two_options_trimmed",
			raw: map[string]any{
				"option_a": "  Coffee  ",
				"option_b": "Tea",
			},
			want: &threads.PollAttachment{OptionA: "Coffee", OptionB: "Tea"},
		},
		{
			name: "map_four_options",
			raw: map[string]any{
				"option_a": "One",
				"option_b": "Two",
				"option_c": "Three",
				"option_d": "Four",
			},
			want: &threads.PollAttachment{OptionA: "One", OptionB: "Two", OptionC: "Three", OptionD: "Four"},
		},
		{
			name: "options_array_shorthand",
			raw: map[string]any{
				"options": []any{"Alpha", "Beta", "Gamma"},
			},
			want: &threads.PollAttachment{OptionA: "Alpha", OptionB: "Beta", OptionC: "Gamma"},
		},
		{
			name: "json_string_input",
			raw:  `{"option_a":"Yes","option_b":"No"}`,
			want: &threads.PollAttachment{OptionA: "Yes", OptionB: "No"},
		},
		{
			name: "struct_value_input",
			raw:  threads.PollAttachment{OptionA: "A", OptionB: "B"},
			want: &threads.PollAttachment{OptionA: "A", OptionB: "B"},
		},
		{
			name:      "missing_option_b",
			raw:       map[string]any{"option_a": "Only A"},
			wantField: "poll_attachment.option_b",
		},
		{
			name:      "option_d_without_c",
			raw:       map[string]any{"option_a": "A", "option_b": "B", "option_d": "D"},
			wantField: "poll_attachment.option_d",
		},
		{
			name:      "exceeds_25_runes",
			raw:       map[string]any{"option_a": strings.Repeat("a", 26), "option_b": "B"},
			wantField: "poll_attachment.option_a",
		},
		{
			name:      "unknown_field_rejected",
			raw:       map[string]any{"option_a": "A", "option_b": "B", "extra": "nope"},
			wantField: "poll_attachment",
		},
		{
			name:      "mix_named_and_options_rejected",
			raw:       map[string]any{"option_a": "A", "options": []any{"A", "B"}},
			wantField: "poll_attachment",
		},
		{
			name:      "options_over_four_rejected",
			raw:       map[string]any{"options": []any{"1", "2", "3", "4", "5"}},
			wantField: "poll_attachment.options",
		},
		{
			name:      "non_string_option_rejected",
			raw:       map[string]any{"option_a": 123, "option_b": "B"},
			wantField: "poll_attachment.option_a",
		},
		{
			name:      "invalid_type_rejected",
			raw:       42,
			wantField: "poll_attachment",
		},
		{
			name:      "malformed_json_rejected",
			raw:       json.RawMessage(`{bad`),
			wantField: "poll_attachment",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tools.ParsePollAttachment(tc.raw)
			if tc.wantField != "" {
				e, ok := errs.As(err)
				if !ok || e.Code != errs.CodeInvalidArgument {
					t.Fatalf("ParsePollAttachment err = %v, want invalid_argument", err)
				}
				if e.Details["field"] != tc.wantField {
					t.Errorf("details.field = %v, want %q", e.Details["field"], tc.wantField)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParsePollAttachment unexpected error: %v", err)
			}
			if tc.want == nil {
				if got != nil {
					t.Fatalf("got %+v, want nil", got)
				}
				return
			}
			if got == nil || *got != *tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestParseGIFAttachment(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		raw       any
		want      *threads.GIFAttachment
		wantField string
	}{
		{
			name: "nil_input_returns_nil",
			raw:  nil,
			want: nil,
		},
		{
			name: "typed_nil_pointer_returns_nil",
			raw:  (*threads.GIFAttachment)(nil),
			want: nil,
		},
		{
			name: "map_giphy_lowercase",
			raw: map[string]any{
				"gif_id":   " EXAMPLE_GIF_1 ",
				"provider": "giphy",
			},
			want: &threads.GIFAttachment{GIFID: "EXAMPLE_GIF_1", Provider: "GIPHY"},
		},
		{
			name: "map_tenor_with_id_alias",
			raw: map[string]any{
				"id":       "EXAMPLE_TENOR_2",
				"provider": "Tenor",
			},
			want: &threads.GIFAttachment{GIFID: "EXAMPLE_TENOR_2", Provider: "TENOR"},
		},
		{
			name: "json_raw_message",
			raw:  json.RawMessage(`{"gif_id":"EXAMPLE_GIF_3","provider":"GIPHY"}`),
			want: &threads.GIFAttachment{GIFID: "EXAMPLE_GIF_3", Provider: "GIPHY"},
		},
		{
			name:      "missing_gif_id",
			raw:       map[string]any{"provider": "GIPHY"},
			wantField: "gif_attachment.gif_id",
		},
		{
			name:      "invalid_provider",
			raw:       map[string]any{"gif_id": "EXAMPLE_GIF_1", "provider": "klipy"},
			wantField: "gif_attachment.provider",
		},
		{
			name:      "conflicting_gif_id_and_id",
			raw:       map[string]any{"gif_id": "A", "id": "B", "provider": "GIPHY"},
			wantField: "gif_attachment.gif_id",
		},
		{
			name:      "unknown_field_rejected",
			raw:       map[string]any{"gif_id": "A", "provider": "GIPHY", "url": "https://example.com"},
			wantField: "gif_attachment",
		},
		{
			name:      "non_string_provider_rejected",
			raw:       map[string]any{"gif_id": "A", "provider": 99},
			wantField: "gif_attachment.provider",
		},
		{
			name:      "invalid_type_rejected",
			raw:       []string{"not", "an", "object"},
			wantField: "gif_attachment",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tools.ParseGIFAttachment(tc.raw)
			if tc.wantField != "" {
				e, ok := errs.As(err)
				if !ok || e.Code != errs.CodeInvalidArgument {
					t.Fatalf("ParseGIFAttachment err = %v, want invalid_argument", err)
				}
				if e.Details["field"] != tc.wantField {
					t.Errorf("details.field = %v, want %q", e.Details["field"], tc.wantField)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseGIFAttachment unexpected error: %v", err)
			}
			if tc.want == nil {
				if got != nil {
					t.Fatalf("got %+v, want nil", got)
				}
				return
			}
			if got == nil || *got != *tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestValidateThreadsReplyControl(t *testing.T) {
	t.Parallel()

	valid := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"everyone", "everyone"},
		{"accounts_you_follow", "accounts_you_follow"},
		{"mentioned_only", "mentioned_only"},
		{"parent_post_author_only", "parent_post_author_only"},
		{"followers_only", "followers_only"},
		{" FOLLOWERS_ONLY ", "followers_only"},
	}
	for _, tc := range valid {
		got, err := tools.ValidateThreadsReplyControl(tc.in)
		if err != nil {
			t.Errorf("ValidateThreadsReplyControl(%q) unexpected err: %v", tc.in, err)
		}
		if got != tc.want {
			t.Errorf("ValidateThreadsReplyControl(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	for _, bad := range []string{"nobody", "close_friends", "authors_only"} {
		_, err := tools.ValidateThreadsReplyControl(bad)
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument {
			t.Errorf("ValidateThreadsReplyControl(%q) err = %v, want invalid_argument", bad, err)
			continue
		}
		if e.Details["field"] != "reply_control" {
			t.Errorf("details.field = %v, want reply_control", e.Details["field"])
		}
	}
}

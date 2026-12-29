package threads_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/graph"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
)

func TestPollAttachment_MarshalMetaJSON(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		poll      *threads.PollAttachment
		wantJSON  string
		wantField string
	}{
		{
			name:     "two_options",
			poll:     &threads.PollAttachment{OptionA: "Go", OptionB: "Rust"},
			wantJSON: `{"option_a":"Go","option_b":"Rust"}`,
		},
		{
			name:     "four_options_with_unicode_25_runes",
			poll:     &threads.PollAttachment{OptionA: "☕️", OptionB: strings.Repeat("é", 25), OptionC: "Three", OptionD: "Four"},
			wantJSON: `{"option_a":"☕️","option_b":"` + strings.Repeat("é", 25) + `","option_c":"Three","option_d":"Four"}`,
		},
		{
			name:      "nil_poll",
			poll:      nil,
			wantField: "poll_attachment",
		},
		{
			name:      "missing_option_a",
			poll:      &threads.PollAttachment{OptionB: "Yes"},
			wantField: "poll_attachment.option_a",
		},
		{
			name:      "missing_option_b",
			poll:      &threads.PollAttachment{OptionA: "Yes"},
			wantField: "poll_attachment.option_b",
		},
		{
			name:      "blank_option_b",
			poll:      &threads.PollAttachment{OptionA: "Yes", OptionB: "   "},
			wantField: "poll_attachment.option_b",
		},
		{
			name:      "option_d_without_option_c",
			poll:      &threads.PollAttachment{OptionA: "A", OptionB: "B", OptionD: "D"},
			wantField: "poll_attachment.option_d",
		},
		{
			name:      "option_exceeds_25_runes",
			poll:      &threads.PollAttachment{OptionA: "A", OptionB: strings.Repeat("x", 26)},
			wantField: "poll_attachment.option_b",
		},
		{
			name:      "option_c_exceeds_25_unicode_runes",
			poll:      &threads.PollAttachment{OptionA: "A", OptionB: "B", OptionC: strings.Repeat("界", 26)},
			wantField: "poll_attachment.option_c",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.poll.MarshalMetaJSON()
			if tc.wantField != "" {
				e, ok := errs.As(err)
				if !ok || e.Code != errs.CodeInvalidArgument {
					t.Fatalf("MarshalMetaJSON err = %v, want invalid_argument", err)
				}
				if e.Details["field"] != tc.wantField {
					t.Errorf("details.field = %v, want %q", e.Details["field"], tc.wantField)
				}
				return
			}
			if err != nil {
				t.Fatalf("MarshalMetaJSON unexpected error: %v", err)
			}
			if got != tc.wantJSON {
				t.Errorf("MarshalMetaJSON = %s, want %s", got, tc.wantJSON)
			}
		})
	}
}

func TestGIFAttachment_MarshalMetaJSON(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		gif       *threads.GIFAttachment
		wantJSON  string
		wantField string
	}{
		{
			name:     "giphy_lowercase_normalized",
			gif:      &threads.GIFAttachment{GIFID: "EXAMPLE_GIF_123", Provider: "giphy"},
			wantJSON: `{"gif_id":"EXAMPLE_GIF_123","provider":"GIPHY"}`,
		},
		{
			name:     "tenor_mixed_case_normalized",
			gif:      &threads.GIFAttachment{GIFID: "EXAMPLE_TENOR_456", Provider: " Tenor "},
			wantJSON: `{"gif_id":"EXAMPLE_TENOR_456","provider":"TENOR"}`,
		},
		{
			name:      "nil_gif",
			gif:       nil,
			wantField: "gif_attachment",
		},
		{
			name:      "missing_gif_id",
			gif:       &threads.GIFAttachment{GIFID: "  ", Provider: "GIPHY"},
			wantField: "gif_attachment.gif_id",
		},
		{
			name:      "invalid_provider",
			gif:       &threads.GIFAttachment{GIFID: "EXAMPLE_GIF_1", Provider: "imgur"},
			wantField: "gif_attachment.provider",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.gif.MarshalMetaJSON()
			if tc.wantField != "" {
				e, ok := errs.As(err)
				if !ok || e.Code != errs.CodeInvalidArgument {
					t.Fatalf("MarshalMetaJSON err = %v, want invalid_argument", err)
				}
				if e.Details["field"] != tc.wantField {
					t.Errorf("details.field = %v, want %q", e.Details["field"], tc.wantField)
				}
				return
			}
			if err != nil {
				t.Fatalf("MarshalMetaJSON unexpected error: %v", err)
			}
			if got != tc.wantJSON {
				t.Errorf("MarshalMetaJSON = %s, want %s", got, tc.wantJSON)
			}
		})
	}
}

func TestThreadsClient_CreateContainer_PollGIFAndReplyControl(t *testing.T) {
	t.Parallel()

	var (
		calls   atomic.Int32
		gotForm url.Values
		gotPath string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		gotPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = r.Body.Close()
		gotForm, _ = url.ParseQuery(string(raw))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"EXAMPLE_CONTAINER_1"}`))
	}))
	defer srv.Close()

	client := threads.New(&graph.Client{
		Doer:    srv.Client(),
		BaseURL: srv.URL,
		Version: "v1.0",
		Clock:   clock.Real{},
	})
	ctx := context.Background()

	t.Run("poll_attachment_form_payload", func(t *testing.T) {
		id, err := client.CreateContainer(ctx, "EXAMPLE_THREADS_TOKEN", "EXAMPLE_USER_1", threads.CreateContainerRequest{
			MediaType:    "TEXT",
			Text:         "Best language?",
			ReplyControl: "followers_only",
			PollAttachment: &threads.PollAttachment{
				OptionA: "Go",
				OptionB: "Rust",
				OptionC: "Zig",
			},
		})
		if err != nil {
			t.Fatalf("CreateContainer(poll): %v", err)
		}
		if id != "EXAMPLE_CONTAINER_1" {
			t.Fatalf("id = %q, want EXAMPLE_CONTAINER_1", id)
		}
		if gotPath != "/v1.0/EXAMPLE_USER_1/threads" {
			t.Errorf("path = %q, want /v1.0/EXAMPLE_USER_1/threads", gotPath)
		}
		if got := gotForm.Get("media_type"); got != "TEXT" {
			t.Errorf("media_type = %q, want TEXT", got)
		}
		if got := gotForm.Get("reply_control"); got != "followers_only" {
			t.Errorf("reply_control = %q, want followers_only", got)
		}
		wantPoll := `{"option_a":"Go","option_b":"Rust","option_c":"Zig"}`
		if got := gotForm.Get("poll_attachment"); got != wantPoll {
			t.Errorf("poll_attachment = %q, want %q", got, wantPoll)
		}
		if got := gotForm.Get("gif_attachment"); got != "" {
			t.Errorf("gif_attachment = %q, want empty", got)
		}
	})

	t.Run("gif_attachment_form_payload", func(t *testing.T) {
		id, err := client.CreateContainer(ctx, "EXAMPLE_THREADS_TOKEN", "EXAMPLE_USER_1", threads.CreateContainerRequest{
			MediaType:    "TEXT",
			Text:         "Ship it!",
			ReplyControl: "parent_post_author_only",
			GIFAttachment: &threads.GIFAttachment{
				GIFID:    "EXAMPLE_GIF_99",
				Provider: "tenor",
			},
		})
		if err != nil {
			t.Fatalf("CreateContainer(gif): %v", err)
		}
		if id != "EXAMPLE_CONTAINER_1" {
			t.Fatalf("id = %q, want EXAMPLE_CONTAINER_1", id)
		}
		wantGIF := `{"gif_id":"EXAMPLE_GIF_99","provider":"TENOR"}`
		if got := gotForm.Get("gif_attachment"); got != wantGIF {
			t.Errorf("gif_attachment = %q, want %q", got, wantGIF)
		}
		if got := gotForm.Get("reply_control"); got != "parent_post_author_only" {
			t.Errorf("reply_control = %q, want parent_post_author_only", got)
		}
	})

	t.Run("all_official_reply_control_values", func(t *testing.T) {
		for _, rc := range []string{"everyone", "accounts_you_follow", "mentioned_only", "parent_post_author_only", "followers_only"} {
			_, err := client.CreateContainer(ctx, "EXAMPLE_THREADS_TOKEN", "EXAMPLE_USER_1", threads.CreateContainerRequest{
				MediaType:    "TEXT",
				Text:         "hello",
				ReplyControl: rc,
			})
			if err != nil {
				t.Errorf("ReplyControl=%q unexpectedly failed: %v", rc, err)
			}
			if got := gotForm.Get("reply_control"); got != rc {
				t.Errorf("form reply_control = %q, want %q", got, rc)
			}
		}
	})

	t.Run("validation_rejections_make_zero_http_calls", func(t *testing.T) {
		before := calls.Load()
		badCases := []struct {
			name string
			req  threads.CreateContainerRequest
		}{
			{
				name: "poll_missing_option_b",
				req: threads.CreateContainerRequest{
					MediaType:      "TEXT",
					PollAttachment: &threads.PollAttachment{OptionA: "Only A"},
				},
			},
			{
				name: "poll_over_25_runes",
				req: threads.CreateContainerRequest{
					MediaType:      "TEXT",
					PollAttachment: &threads.PollAttachment{OptionA: "A", OptionB: strings.Repeat("b", 26)},
				},
			},
			{
				name: "poll_option_d_without_c",
				req: threads.CreateContainerRequest{
					MediaType:      "TEXT",
					PollAttachment: &threads.PollAttachment{OptionA: "A", OptionB: "B", OptionD: "D"},
				},
			},
			{
				name: "poll_with_non_text_media_type",
				req: threads.CreateContainerRequest{
					MediaType:      "IMAGE",
					PollAttachment: &threads.PollAttachment{OptionA: "A", OptionB: "B"},
				},
			},
			{
				name: "poll_with_image_url",
				req: threads.CreateContainerRequest{
					MediaType:      "TEXT",
					ImageURL:       "https://example.com/pic.jpg",
					PollAttachment: &threads.PollAttachment{OptionA: "A", OptionB: "B"},
				},
			},
			{
				name: "poll_with_video_url",
				req: threads.CreateContainerRequest{
					MediaType:      "TEXT",
					VideoURL:       "https://example.com/clip.mp4",
					PollAttachment: &threads.PollAttachment{OptionA: "A", OptionB: "B"},
				},
			},
			{
				name: "poll_and_gif_mutually_exclusive",
				req: threads.CreateContainerRequest{
					MediaType:      "TEXT",
					PollAttachment: &threads.PollAttachment{OptionA: "A", OptionB: "B"},
					GIFAttachment:  &threads.GIFAttachment{GIFID: "EXAMPLE_GIF_1", Provider: "GIPHY"},
				},
			},
			{
				name: "gif_invalid_provider",
				req: threads.CreateContainerRequest{
					MediaType:     "TEXT",
					GIFAttachment: &threads.GIFAttachment{GIFID: "EXAMPLE_GIF_1", Provider: "UNKNOWN"},
				},
			},
			{
				name: "gif_with_non_text_media_type",
				req: threads.CreateContainerRequest{
					MediaType:     "VIDEO",
					GIFAttachment: &threads.GIFAttachment{GIFID: "EXAMPLE_GIF_1", Provider: "GIPHY"},
				},
			},
			{
				name: "gif_with_image_url",
				req: threads.CreateContainerRequest{
					MediaType:     "TEXT",
					ImageURL:      "https://example.com/pic.jpg",
					GIFAttachment: &threads.GIFAttachment{GIFID: "EXAMPLE_GIF_1", Provider: "GIPHY"},
				},
			},
			{
				name: "invalid_reply_control",
				req: threads.CreateContainerRequest{
					MediaType:    "TEXT",
					Text:         "hi",
					ReplyControl: "friends_only",
				},
			},
		}

		for _, tc := range badCases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := client.CreateContainer(ctx, "EXAMPLE_THREADS_TOKEN", "EXAMPLE_USER_1", tc.req)
				e, ok := errs.As(err)
				if !ok || e.Code != errs.CodeInvalidArgument {
					t.Fatalf("CreateContainer err = %v, want invalid_argument", err)
				}
			})
		}

		if got := calls.Load(); got != before {
			t.Errorf("HTTP calls increased from %d to %d on invalid requests", before, got)
		}
	})
}

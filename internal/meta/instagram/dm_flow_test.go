package instagram_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/graph"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

// T-20-03-1
// FR-123 AC2
func TestFlow_DMListAndThread_DecodeAndErrors(t *testing.T) {
	ctx := context.Background()
	prof, ok := instagram.ProfileFor(domain.AuthUnified)
	if !ok {
		t.Fatal("missing unified profile")
	}

	t.Run("three-threads-pagination-and-messages", func(t *testing.T) {
		mf := metafake.New(t)
		mf.Seed("ig-dm-three-threads")
		client := instagram.NewClient(instagram.ClientConfig{
			Doer:     &http.Client{Transport: mf.RoundTripper()},
			Profile:  prof,
			Token:    metafake.IGUnifiedToken,
			IGUserID: metafake.IGBusinessAccountID,
		})

		p1, err := client.ListConversations(ctx, metafake.IGBusinessAccountID, 2, "")
		if err != nil {
			t.Fatalf("ListConversations page 1: %v", err)
		}
		if len(p1.Items) != 2 {
			t.Fatalf("page 1 len = %d, want 2", len(p1.Items))
		}
		if p1.After == "" {
			t.Fatalf("page 1 missing After cursor")
		}
		if p1.Items[0].ID != "igconv_1" || p1.Items[1].ID != "igconv_2" {
			t.Errorf("page 1 IDs = [%s, %s], want [igconv_1, igconv_2]", p1.Items[0].ID, p1.Items[1].ID)
		}
		if len(p1.Items[0].Participants) != 2 {
			t.Errorf("conv 1 participants len = %d, want 2", len(p1.Items[0].Participants))
		}

		p2, err := client.ListConversations(ctx, metafake.IGBusinessAccountID, 2, p1.After)
		if err != nil {
			t.Fatalf("ListConversations page 2: %v", err)
		}
		if len(p2.Items) != 1 || p2.Items[0].ID != "igconv_3" {
			t.Fatalf("page 2 items = %+v, want [igconv_3]", p2.Items)
		}
		if p2.After != "" {
			t.Errorf("page 2 unexpected After cursor %q", p2.After)
		}

		conv, err := client.GetConversation(ctx, "igconv_1", 20)
		if err != nil {
			t.Fatalf("GetConversation(igconv_1): %v", err)
		}
		if conv.ID != "igconv_1" {
			t.Errorf("conv.ID = %q, want igconv_1", conv.ID)
		}
		if len(conv.Messages) != 12 {
			t.Fatalf("len(conv.Messages) = %d, want 12", len(conv.Messages))
		}
		if !conv.Messages[0].At.After(conv.Messages[len(conv.Messages)-1].At) {
			t.Errorf("messages not newest first: first=%v last=%v", conv.Messages[0].At, conv.Messages[len(conv.Messages)-1].At)
		}
	})

	t.Run("access-disabled-maps-to-missing-scope", func(t *testing.T) {
		mf := metafake.New(t)
		mf.Seed("ig-dm-access-disabled")
		client := instagram.NewClient(instagram.ClientConfig{
			Doer:     &http.Client{Transport: mf.RoundTripper()},
			Profile:  prof,
			Token:    metafake.IGUnifiedToken,
			IGUserID: metafake.IGBusinessAccountID,
		})

		for _, op := range []struct {
			name string
			fn   func() error
		}{
			{"list", func() error {
				_, err := client.ListConversations(ctx, metafake.IGBusinessAccountID, 10, "")
				return err
			}},
			{"get", func() error {
				_, err := client.GetConversation(ctx, metafake.IGDMConversationID, 20)
				return err
			}},
		} {
			t.Run(op.name, func(t *testing.T) {
				err := op.fn()
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				e, ok := errs.As(err)
				if !ok {
					t.Fatalf("expected *errs.Error, got %T: %v", err, err)
				}
				if e.Code != errs.CodeMissingScope {
					t.Errorf("code = %q, want %q", e.Code, errs.CodeMissingScope)
				}
				if e.Details["reason"] != "ig_messages_access_disabled" {
					t.Errorf("details.reason = %v, want ig_messages_access_disabled", e.Details["reason"])
				}
				if !strings.Contains(e.Hint, "Allow access to messages") {
					t.Errorf("hint = %q, want to mention 'Allow access to messages'", e.Hint)
				}
			})
		}
	})
}

type dmRoundTripFunc func(*http.Request) (*http.Response, error)

func (f dmRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func dmJSONResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

// T-24-05-1
// FR-220 AC1
func TestFlow_DM_U41SenderFallback(t *testing.T) {
	ctx := context.Background()
	prof, ok := instagram.ProfileFor(domain.AuthUnified)
	if !ok {
		t.Fatal("missing unified profile")
	}

	noRetryPolicy := &graph.RetryPolicy{
		AllowedMethods: []string{http.MethodGet},
		MaxAttempts:    1,
	}

	for _, tc := range []struct {
		name       string
		failStatus int
		failBody   string
	}{
		{
			name:       "http-500-u41",
			failStatus: http.StatusInternalServerError,
			failBody:   `{"error":{"message":"An unknown error has occurred.","type":"OAuthException","code":1,"fbtrace_id":"trace_u41_500"}}`,
		},
		{
			name:       "meta-code-1-u41",
			failStatus: http.StatusBadRequest,
			failBody:   `{"error":{"message":"An unknown error has occurred.","type":"OAuthException","code":1,"fbtrace_id":"trace_u41_1"}}`,
		},
	} {
		t.Run(tc.name+"/get_conversation", func(t *testing.T) {
			var seenFields []string
			client := instagram.NewClient(instagram.ClientConfig{
				Doer: &http.Client{Transport: dmRoundTripFunc(func(r *http.Request) (*http.Response, error) {
					fields := r.URL.Query().Get("fields")
					seenFields = append(seenFields, fields)
					if strings.Contains(fields, "from") {
						return dmJSONResponse(tc.failStatus, tc.failBody), nil
					}
					return dmJSONResponse(http.StatusOK, `{
						"id": "igconv_u41",
						"messages": {
							"data": [
								{
									"id": "mid_u41_1",
									"created_time": "2026-12-01T11:55:00+0000",
									"to": {"data": [{"id": "igb_1"}]},
									"message": "hello without from"
								}
							]
						}
					}`), nil
				})},
				Profile:  prof,
				Token:    "FAKE_TOK",
				IGUserID: "igb_1",
				Clock:    clock.Real{},
				Policy:   noRetryPolicy,
			})

			conv, err := client.GetConversation(ctx, "igconv_u41", 20)
			if err != nil {
				t.Fatalf("GetConversation fallback failed: %v", err)
			}
			if len(seenFields) != 2 {
				t.Fatalf("request count = %d, want 2 (initial + 1 fallback)", len(seenFields))
			}
			if !strings.Contains(seenFields[0], "from") || strings.Contains(seenFields[1], "from") {
				t.Fatalf("fields sequence = %v, want first with 'from' and second without 'from'", seenFields)
			}
			if conv.SenderSource != instagram.DMSenderSourceUnavailable {
				t.Errorf("SenderSource = %q, want %q", conv.SenderSource, instagram.DMSenderSourceUnavailable)
			}
			if len(conv.Messages) != 1 || conv.Messages[0].ID != "mid_u41_1" || conv.Messages[0].FromID != "" {
				t.Errorf("unexpected decoded messages: %+v", conv.Messages)
			}
		})

		t.Run(tc.name+"/list_conversations", func(t *testing.T) {
			var seenFields []string
			client := instagram.NewClient(instagram.ClientConfig{
				Doer: &http.Client{Transport: dmRoundTripFunc(func(r *http.Request) (*http.Response, error) {
					fields := r.URL.Query().Get("fields")
					seenFields = append(seenFields, fields)
					if strings.Contains(fields, "participants") {
						return dmJSONResponse(tc.failStatus, tc.failBody), nil
					}
					return dmJSONResponse(http.StatusOK, `{
						"data": [
							{
								"id": "igconv_u41_list",
								"updated_time": "2026-12-01T11:55:00+0000"
							}
						]
					}`), nil
				})},
				Profile:  prof,
				Token:    "FAKE_TOK",
				IGUserID: "igb_1",
				Clock:    clock.Real{},
				Policy:   noRetryPolicy,
			})

			page, err := client.ListConversations(ctx, "igb_1", 10, "")
			if err != nil {
				t.Fatalf("ListConversations fallback failed: %v", err)
			}
			if len(seenFields) != 2 {
				t.Fatalf("request count = %d, want 2", len(seenFields))
			}
			if !strings.Contains(seenFields[0], "participants") || strings.Contains(seenFields[1], "participants") {
				t.Fatalf("fields sequence = %v, want first with 'participants' and second without", seenFields)
			}
			if len(page.Items) != 1 || page.Items[0].SenderSource != instagram.DMSenderSourceUnavailable {
				t.Fatalf("items = %+v, want 1 item with SenderSource=%q", page.Items, instagram.DMSenderSourceUnavailable)
			}
		})
	}

	t.Run("retry-once-only-when-fallback-also-fails", func(t *testing.T) {
		calls := 0
		client := instagram.NewClient(instagram.ClientConfig{
			Doer: &http.Client{Transport: dmRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				return dmJSONResponse(http.StatusInternalServerError, `{"error":{"message":"still broken","code":1}}`), nil
			})},
			Profile:  prof,
			Token:    "FAKE_TOK",
			IGUserID: "igb_1",
			Clock:    clock.Real{},
			Policy:   noRetryPolicy,
		})

		_, err := client.GetConversation(ctx, "igconv_u41", 20)
		if err == nil {
			t.Fatal("expected error when fallback also fails")
		}
		if calls != 2 {
			t.Fatalf("calls = %d, want 2 (initial + 1 retry)", calls)
		}
	})

	t.Run("non-u41-error-does-not-fallback", func(t *testing.T) {
		calls := 0
		client := instagram.NewClient(instagram.ClientConfig{
			Doer: &http.Client{Transport: dmRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				return dmJSONResponse(http.StatusBadRequest, `{"error":{"message":"Missing permissions","code":10}}`), nil
			})},
			Profile:  prof,
			Token:    "FAKE_TOK",
			IGUserID: "igb_1",
			Clock:    clock.Real{},
			Policy:   noRetryPolicy,
		})

		_, err := client.GetConversation(ctx, "igconv_u41", 20)
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeMissingScope {
			t.Fatalf("err = %v, want missing_scope", err)
		}
		if calls != 1 {
			t.Fatalf("calls = %d, want 1 (no fallback on code 10)", calls)
		}
	})
}

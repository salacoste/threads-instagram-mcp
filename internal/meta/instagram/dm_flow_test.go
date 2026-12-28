package instagram_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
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

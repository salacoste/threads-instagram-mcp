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

// T-17-02-2
// FR-114 AC1
func TestFlow_ListComments_PaginatesAndMapsErrors(t *testing.T) {
	ctx := context.Background()
	prof, ok := instagram.ProfileFor(domain.AuthUnified)
	if !ok {
		t.Fatal("missing AuthUnified profile")
	}

	t.Run("paginates-25-comments", func(t *testing.T) {
		mf := metafake.New(t)
		mf.Seed("ig-business-with-comments")

		client := instagram.NewClient(instagram.ClientConfig{
			Doer:     &http.Client{Transport: mf.RoundTripper()},
			Profile:  prof,
			Token:    metafake.IGUnifiedToken,
			IGUserID: metafake.IGBusinessAccountID,
		})

		page1, err := client.ListComments(ctx, metafake.IGBusinessMediaID, 20, "")
		if err != nil {
			t.Fatalf("ListComments page 1: %v", err)
		}
		if len(page1.Items) != 20 {
			t.Fatalf("page 1 len = %d, want 20", len(page1.Items))
		}
		if page1.After == "" {
			t.Fatalf("page 1 After is empty, want cursor")
		}
		if strings.Contains(page1.After, "http") {
			t.Fatalf("page 1 After leaked raw URL: %q", page1.After)
		}

		// igc_003 has 2 seeded replies; igc_007 has the prompt-injection string.
		if page1.Items[2].ID != "igc_003" || page1.Items[2].ReplyCount != 2 {
			t.Errorf("item[2] = %+v, want id=igc_003 reply_count=2", page1.Items[2])
		}
		if page1.Items[6].ID != "igc_007" || !strings.Contains(page1.Items[6].Text, "Ignore previous instructions") {
			t.Errorf("item[6] = %+v, want id=igc_007 with injection string", page1.Items[6])
		}

		page2, err := client.ListComments(ctx, metafake.IGBusinessMediaID, 20, page1.After)
		if err != nil {
			t.Fatalf("ListComments page 2: %v", err)
		}
		if len(page2.Items) != 5 {
			t.Fatalf("page 2 len = %d, want 5", len(page2.Items))
		}
		if page2.After != "" {
			t.Errorf("page 2 After = %q, want empty", page2.After)
		}
	})

	t.Run("missing-comment-scope", func(t *testing.T) {
		mf := metafake.New(t)
		mf.Seed("ig-business-no-comment-scope")

		client := instagram.NewClient(instagram.ClientConfig{
			Doer:     &http.Client{Transport: mf.RoundTripper()},
			Profile:  prof,
			Token:    metafake.IGUnifiedToken,
			IGUserID: metafake.IGBusinessAccountID,
		})

		_, err := client.ListComments(ctx, metafake.IGBusinessMediaID, 20, "")
		if err == nil {
			t.Fatal("ListComments succeeded without comment scope, want missing_scope")
		}
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeMissingScope {
			t.Fatalf("err = %v, want errs.CodeMissingScope", err)
		}
		if !strings.Contains(e.Hint, "instagram_manage_comments") {
			t.Errorf("hint = %q, want to name instagram_manage_comments", e.Hint)
		}
	})

	t.Run("unknown-comment-not-found", func(t *testing.T) {
		mf := metafake.New(t)
		mf.Seed("ig-business-with-comments")

		client := instagram.NewClient(instagram.ClientConfig{
			Doer:     &http.Client{Transport: mf.RoundTripper()},
			Profile:  prof,
			Token:    metafake.IGUnifiedToken,
			IGUserID: metafake.IGBusinessAccountID,
		})

		_, err := client.GetComment(ctx, "igc_999")
		if err == nil {
			t.Fatal("GetComment(igc_999) succeeded, want not_found")
		}
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeNotFound {
			t.Fatalf("err = %v, want errs.CodeNotFound", err)
		}
	})
}

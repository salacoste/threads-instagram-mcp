package instagram_test

import (
	"context"
	"net/http"
	"testing"
	"testing/synctest"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

// T-16-04-3
// FR-111 AC1
func TestFlow_IGListMedia_TwoPages(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mf := metafake.New(t)
		mf.Seed("ig-media-30")
		prof, _ := instagram.ProfileFor(domain.AuthUnified)

		client := instagram.NewClient(instagram.ClientConfig{
			Doer:     &http.Client{Transport: mf.RoundTripper()},
			Profile:  prof,
			Token:    metafake.IGUnifiedToken,
			IGUserID: metafake.IGUnifiedAccountID,
			Clock:    clock.Real{},
		})

		ctx := context.Background()
		p1, err := client.ListMedia(ctx, 25, "")
		if err != nil {
			t.Fatalf("ListMedia(page 1): %v", err)
		}
		if len(p1.Items) != 25 {
			t.Fatalf("page 1 len = %d, want 25", len(p1.Items))
		}
		if p1.After == "" {
			t.Fatalf("page 1 After is empty, want non-empty cursor")
		}

		p2, err := client.ListMedia(ctx, 25, p1.After)
		if err != nil {
			t.Fatalf("ListMedia(page 2): %v", err)
		}
		if len(p2.Items) != 5 {
			t.Fatalf("page 2 len = %d, want 5", len(p2.Items))
		}
		if p2.After != "" {
			t.Errorf("page 2 After = %q, want empty", p2.After)
		}
	})
}

// T-16-04-4
// FR-111 AC1
func TestFlow_IGRead_RetryAndTokenExpired(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mf := metafake.New(t)
		mf.Seed("ig-media-30")
		prof, _ := instagram.ProfileFor(domain.AuthUnified)

		client := instagram.NewClient(instagram.ClientConfig{
			Doer:     &http.Client{Transport: mf.RoundTripper()},
			Profile:  prof,
			Token:    metafake.IGUnifiedToken,
			IGUserID: metafake.IGUnifiedAccountID,
			Clock:    clock.Real{},
		})

		ctx := context.Background()

		// 1. 2x Status5xx on ig_media_list -> succeeds after retries.
		mf.Faults().Add(metafake.Fault{Kind: metafake.Status5xx, Endpoint: "ig_media_list", Times: 2})
		page, err := client.ListMedia(ctx, 10, "")
		if err != nil {
			t.Fatalf("ListMedia after 2x 5xx: %v", err)
		}
		if len(page.Items) != 10 {
			t.Fatalf("len(Items) = %d, want 10", len(page.Items))
		}

		// 2. TokenExpired on ig_me -> reauth_required.
		mf.Faults().Add(metafake.Fault{Kind: metafake.TokenExpired, Endpoint: "ig_me", Times: 1})
		_, err = client.Me(ctx)
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeReauthRequired {
			t.Fatalf("Me on TokenExpired err = %v, want reauth_required", err)
		}
	})
}

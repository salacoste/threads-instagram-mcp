package tools_test

import (
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

// T-16-03-2
// FR-110 AC2
func TestIGAvailability_ByProfileAndScopes(t *testing.T) {
	t.Run("unified-full-scopes", func(t *testing.T) {
		av := tools.IGAvailability(domain.AuthUnified, []string{"instagram_basic", "instagram_content_publish"})
		for _, tool := range []string{"ig_me", "ig_list_media", "ig_get_quota", "ig_publish"} {
			got, ok := av[tool]
			if !ok {
				t.Fatalf("missing tool %q in availability map", tool)
			}
			if !got.Available || got.Reason != "" {
				t.Errorf("%s = %+v, want Available=true", tool, got)
			}
		}
	})

	t.Run("unified-missing-publish-scope", func(t *testing.T) {
		av := tools.IGAvailability(domain.AuthUnified, []string{"instagram_basic"})
		for _, tool := range []string{"ig_me", "ig_list_media", "ig_get_quota"} {
			if !av[tool].Available {
				t.Errorf("%s should be available, got %+v", tool, av[tool])
			}
		}
		pub := av["ig_publish"]
		if pub.Available {
			t.Fatalf("ig_publish should be unavailable when instagram_content_publish is missing")
		}
		if pub.Reason != errs.CodeMissingScope {
			t.Errorf("ig_publish Reason = %q, want %q", pub.Reason, errs.CodeMissingScope)
		}
		if !strings.Contains(pub.Hint, "instagram_content_publish") {
			t.Errorf("ig_publish Hint = %q, want to name instagram_content_publish", pub.Hint)
		}
	})

	t.Run("ig-login-missing-publish-scope", func(t *testing.T) {
		av := tools.IGAvailability(domain.AuthIGLogin, []string{"instagram_business_basic"})
		pub := av["ig_publish"]
		if pub.Available || pub.Reason != errs.CodeMissingScope || !strings.Contains(pub.Hint, "instagram_business_content_publish") {
			t.Errorf("ig_login ig_publish = %+v, want unavailable missing_scope mentioning instagram_business_content_publish", pub)
		}
	})

	t.Run("fb-login-page-missing-pages-scope", func(t *testing.T) {
		av := tools.IGAvailability(domain.AuthFBLoginPage, []string{"instagram_basic", "instagram_content_publish"})
		for _, tool := range []string{"ig_me", "ig_list_media", "ig_get_quota", "ig_publish"} {
			got := av[tool]
			if got.Available || got.Reason != errs.CodeMissingScope || !strings.Contains(got.Hint, "pages_show_list") {
				t.Errorf("%s = %+v, want unavailable missing_scope mentioning pages_show_list", tool, got)
			}
		}
	})

	t.Run("unknown-profile", func(t *testing.T) {
		av := tools.IGAvailability(domain.AuthProfile("bogus"), []string{"instagram_basic"})
		for _, tool := range []string{"ig_me", "ig_list_media", "ig_get_quota", "ig_publish"} {
			got := av[tool]
			if got.Available || got.Reason != errs.CodeInvalidArgument {
				t.Errorf("%s = %+v, want unavailable invalid_argument", tool, got)
			}
		}
	})

	t.Run("unsupported-tools-checked-before-scopes", func(t *testing.T) {
		prof := instagram.Profile{
			Name: domain.AuthIGLogin,
			ToolScopes: map[string][]string{
				"ig_me":                 {"instagram_business_basic"},
				"ig_business_discovery": {"instagram_business_basic"}, // even if listed in ToolScopes, UnsupportedTools wins
			},
			UnsupportedTools: map[string]string{
				"ig_business_discovery": "Business Discovery requires fb_login_page or unified profile",
				"ig_search_hashtag":     "",
			},
		}
		all := []string{"ig_me", "ig_business_discovery", "ig_search_hashtag", "ig_unlisted_tool"}
		av := tools.IGAvailabilityForProfile(prof, all, []string{"instagram_business_basic"})

		if !av["ig_me"].Available {
			t.Errorf("ig_me = %+v, want Available=true", av["ig_me"])
		}

		bd := av["ig_business_discovery"]
		if bd.Available || bd.Reason != errs.CodeUnsupportedProfile || !strings.Contains(bd.Hint, "fb_login_page") {
			t.Errorf("ig_business_discovery = %+v, want unsupported_profile with custom hint", bd)
		}

		ht := av["ig_search_hashtag"]
		if ht.Available || ht.Reason != errs.CodeUnsupportedProfile || ht.Hint == "" {
			t.Errorf("ig_search_hashtag = %+v, want unsupported_profile with fallback hint", ht)
		}

		unlisted := av["ig_unlisted_tool"]
		if unlisted.Available || unlisted.Reason != errs.CodeUnsupportedProfile || unlisted.Hint == "" {
			t.Errorf("ig_unlisted_tool = %+v, want unsupported_profile (never silently available)", unlisted)
		}
	})
}

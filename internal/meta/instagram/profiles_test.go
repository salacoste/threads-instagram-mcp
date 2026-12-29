package instagram_test

import (
	"slices"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
)

// T-16-03-1
// FR-110 AC1
func TestProfiles_HostTokenAndScopes(t *testing.T) {
	profs := instagram.Profiles()
	if len(profs) != 3 {
		t.Fatalf("len(Profiles()) = %d, want 3", len(profs))
	}

	cases := []struct {
		profile      domain.AuthProfile
		wantHost     string
		wantToken    instagram.TokenType
		wantRefresh  instagram.RefreshStrategy
		wantMeScopes []string
		wantPubScope string
	}{
		{
			profile:      domain.AuthIGLogin,
			wantHost:     "graph.instagram.com",
			wantToken:    instagram.TokenTypeIGAA,
			wantRefresh:  instagram.RefreshEndpoint,
			wantMeScopes: []string{"instagram_business_basic"},
			wantPubScope: "instagram_business_content_publish",
		},
		{
			profile:      domain.AuthFBLoginPage,
			wantHost:     "graph.facebook.com",
			wantToken:    instagram.TokenTypeFBUser,
			wantRefresh:  instagram.RefreshReauth,
			wantMeScopes: []string{"instagram_basic", "pages_show_list"},
			wantPubScope: "instagram_content_publish",
		},
		{
			profile:      domain.AuthUnified,
			wantHost:     "graph.facebook.com",
			wantToken:    instagram.TokenTypeSUAT,
			wantRefresh:  instagram.RefreshNone,
			wantMeScopes: []string{"instagram_basic"},
			wantPubScope: "instagram_content_publish",
		},
	}

	for _, tc := range cases {
		t.Run(string(tc.profile), func(t *testing.T) {
			p, ok := profs[tc.profile]
			if !ok {
				t.Fatalf("profile %q missing from Profiles()", tc.profile)
			}
			if p.Host != tc.wantHost {
				t.Errorf("Host = %q, want %q", p.Host, tc.wantHost)
			}
			if p.TokenType != tc.wantToken {
				t.Errorf("TokenType = %q, want %q", p.TokenType, tc.wantToken)
			}
			if p.Refresh != tc.wantRefresh {
				t.Errorf("Refresh = %q, want %q", p.Refresh, tc.wantRefresh)
			}
			for _, tool := range []string{"ig_me", "ig_list_media", "ig_list_stories", "ig_get_quota", "ig_publish", "ig_get_story_insights"} {
				if len(p.ToolScopes[tool]) == 0 {
					t.Errorf("ToolScopes[%q] is empty", tool)
				}
			}
			if !slices.Equal(p.ToolScopes["ig_me"], tc.wantMeScopes) {
				t.Errorf("ToolScopes[ig_me] = %v, want %v", p.ToolScopes["ig_me"], tc.wantMeScopes)
			}
			if !slices.Equal(p.ToolScopes["ig_list_stories"], tc.wantMeScopes) {
				t.Errorf("ToolScopes[ig_list_stories] = %v, want %v", p.ToolScopes["ig_list_stories"], tc.wantMeScopes)
			}
			if !slices.Equal(p.ToolScopes["ig_get_story_insights"], p.ToolScopes["ig_get_insights"]) {
				t.Errorf("ToolScopes[ig_get_story_insights] = %v, want %v", p.ToolScopes["ig_get_story_insights"], p.ToolScopes["ig_get_insights"])
			}
			if !slices.Contains(p.ToolScopes["ig_publish"], tc.wantPubScope) {
				t.Errorf("ToolScopes[ig_publish] = %v, want to contain %q", p.ToolScopes["ig_publish"], tc.wantPubScope)
			}
		})
	}

	for _, tool := range []string{"ig_list_stories", "ig_get_story_insights"} {
		if !slices.Contains(instagram.AllTools, tool) {
			t.Errorf("AllTools missing %q", tool)
		}
	}
}

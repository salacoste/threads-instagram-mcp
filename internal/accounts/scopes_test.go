package accounts_test

import (
	"net/url"
	"slices"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-03-04-1
// FR-013 AC1
func TestAuthorizeURL_ParamsAndSortedScopes(t *testing.T) {
	conn := accounts.NewConnector(nil, nil, nil, nil, testkit.FixedClock(testkit.T0), accounts.OAuthConfig{
		ClientID:    "app_1",
		RedirectURI: "https://cb.example/oauth/meta/callback",
	})

	rawURL, err := conn.AuthorizeURL("s1", []string{
		accounts.ScopeThreadsContentPublish,
		accounts.ScopeThreadsBasic,
		accounts.ScopeThreadsBasic, // duplicate
	})
	if err != nil {
		t.Fatalf("AuthorizeURL() = %v", err)
	}

	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q) = %v", rawURL, err)
	}
	if u.Scheme != "https" || u.Host != "threads.net" || u.Path != "/oauth/authorize" {
		t.Errorf("URL base = %s://%s%s, want https://threads.net/oauth/authorize", u.Scheme, u.Host, u.Path)
	}
	q := u.Query()
	if got := q.Get("client_id"); got != "app_1" {
		t.Errorf("client_id = %q, want app_1", got)
	}
	if got := q.Get("redirect_uri"); got != "https://cb.example/oauth/meta/callback" {
		t.Errorf("redirect_uri = %q, want https://cb.example/oauth/meta/callback", got)
	}
	if got := q.Get("scope"); got != "threads_basic,threads_content_publish" {
		t.Errorf("scope = %q, want threads_basic,threads_content_publish", got)
	}
	if got := q.Get("response_type"); got != "code" {
		t.Errorf("response_type = %q, want code", got)
	}
	if got := q.Get("state"); got != "s1" {
		t.Errorf("state = %q, want s1", got)
	}
}

// T-03-04-2
// FR-013 AC2
func TestRequiredScopes_PerToolset(t *testing.T) {
	cases := []struct {
		name     string
		toolsets []string
		want     []string
	}{
		{
			name:     "empty-always-includes-basic",
			toolsets: nil,
			want:     []string{"threads_basic"},
		},
		{
			name:     "write-only",
			toolsets: []string{"threads.write"},
			want:     []string{"threads_basic", "threads_content_publish"},
		},
		{
			name:     "read-only",
			toolsets: []string{"threads.read"},
			want:     []string{"threads_basic", "threads_keyword_search", "threads_manage_mentions", "threads_read_replies"},
		},
		{
			name:     "moderation",
			toolsets: []string{"threads.moderation"},
			want:     []string{"threads_basic", "threads_manage_replies"},
		},
		{
			name:     "insights",
			toolsets: []string{"insights"},
			want:     []string{"threads_basic", "threads_manage_insights"},
		},
		{
			name:     "delete",
			toolsets: []string{"threads.delete"},
			want:     []string{"threads_basic", "threads_delete"},
		},
		{
			name:     "all-combined-deduplicated-sorted",
			toolsets: []string{"threads.delete", "insights", "threads.write", "threads.read", "threads.moderation", "accounts", "threads.write"},
			want: []string{
				"threads_basic",
				"threads_content_publish",
				"threads_delete",
				"threads_keyword_search",
				"threads_manage_insights",
				"threads_manage_mentions",
				"threads_manage_replies",
				"threads_read_replies",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := accounts.RequiredScopes(tc.toolsets)
			if !slices.Equal(got, tc.want) {
				t.Errorf("RequiredScopes(%v) = %v, want %v", tc.toolsets, got, tc.want)
			}
		})
	}
}

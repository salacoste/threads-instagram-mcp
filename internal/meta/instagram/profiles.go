// Package instagram implements the Instagram Graph API auth profile table,
// types, media decoder, and HTTP client on top of internal/meta/graph
// (STORY-16-03, STORY-16-04).
package instagram

import "github.com/salacoste/threads-instagram-mcp/internal/domain"

const (
	// DefaultAPIVersion is the pinned Instagram Graph API version (NFR-COMP-5).
	DefaultAPIVersion = "v22.0"

	// HostInstagram is the allowlisted Instagram Login Graph API host (R3).
	HostInstagram = "graph.instagram.com"
	// HostFacebook is the allowlisted Facebook/Unified Login Graph API host (R3).
	HostFacebook = "graph.facebook.com"

	// AuthorizeURLInstagram is the Instagram Login OAuth authorize endpoint (R3).
	AuthorizeURLInstagram = "https://www.instagram.com/oauth/authorize"
	// AuthorizeURLFacebook is the Facebook Login OAuth authorize endpoint (R3).
	AuthorizeURLFacebook = "https://www.facebook.com/" + DefaultAPIVersion + "/dialog/oauth"
)

// RefreshStrategy describes how an Instagram auth profile handles token expiry.
type RefreshStrategy string

const (
	// RefreshNone means tokens are not refreshed (e.g., SUAT under unified profile).
	RefreshNone RefreshStrategy = "none"
	// RefreshReauth means the user must re-authenticate when the long-lived token expires.
	RefreshReauth RefreshStrategy = "reauth"
	// RefreshEndpoint means the token can be refreshed via GET /refresh_access_token.
	RefreshEndpoint RefreshStrategy = "refresh_endpoint"
)

// TokenType names the kind of Meta token issued for a profile.
type TokenType string

const (
	TokenTypeIGAA   TokenType = "igaa"
	TokenTypeFBUser TokenType = "fb_user"
	TokenTypeSUAT   TokenType = "suat"
)

// W4Tools lists the Wave 4 Instagram MCP tools in canonical order.
var W4Tools = []string{
	"ig_get_quota",
	"ig_list_media",
	"ig_me",
	"ig_publish",
}

// DMTools lists the Wave 6 Instagram DM MCP tools in canonical order.
var DMTools = []string{
	"ig_dm_get_thread",
	"ig_dm_list_threads",
	"ig_dm_send",
}

// AllTools lists all Instagram MCP tools (Wave 4 + Wave 5 + Wave 6) in canonical order.
var AllTools = []string{
	"ig_delete_comment",
	"ig_dm_get_thread",
	"ig_dm_list_threads",
	"ig_dm_send",
	"ig_get_insights",
	"ig_get_quota",
	"ig_hide_comment",
	"ig_list_comments",
	"ig_list_media",
	"ig_me",
	"ig_publish",
	"ig_reply_comment",
}

// Profile describes one Instagram Graph API authentication profile: its host,
// token type, refresh strategy, required scopes per IG tool, and any tools
// explicitly unsupported on this profile (mapped to an actionable hint).
type Profile struct {
	Name             domain.AuthProfile
	Host             string
	TokenType        TokenType
	Refresh          RefreshStrategy
	ToolScopes       map[string][]string
	UnsupportedTools map[string]string
}

// Profiles returns a fresh copy of the Instagram auth profile table keyed by AuthProfile.
func Profiles() map[domain.AuthProfile]Profile {
	return map[domain.AuthProfile]Profile{
		domain.AuthIGLogin: {
			Name:      domain.AuthIGLogin,
			Host:      HostInstagram,
			TokenType: TokenTypeIGAA,
			Refresh:   RefreshEndpoint,
			ToolScopes: map[string][]string{
				"ig_me":             {"instagram_business_basic"},
				"ig_list_media":     {"instagram_business_basic"},
				"ig_get_quota":      {"instagram_business_basic"},
				"ig_publish":        {"instagram_business_basic", "instagram_business_content_publish"},
				"ig_list_comments":  {"instagram_business_basic", "instagram_business_manage_comments"},
				"ig_reply_comment":  {"instagram_business_basic", "instagram_business_manage_comments"},
				"ig_hide_comment":   {"instagram_business_basic", "instagram_business_manage_comments"},
				"ig_delete_comment":  {"instagram_business_basic", "instagram_business_manage_comments"},
				"ig_get_insights":    {"instagram_business_basic", "instagram_business_manage_insights"},
				"ig_dm_list_threads": {"instagram_business_basic", "instagram_business_manage_messages"},
				"ig_dm_get_thread":   {"instagram_business_basic", "instagram_business_manage_messages"},
				"ig_dm_send":         {"instagram_business_basic", "instagram_business_manage_messages"},
			},
		},
		domain.AuthFBLoginPage: {
			Name:      domain.AuthFBLoginPage,
			Host:      HostFacebook,
			TokenType: TokenTypeFBUser,
			Refresh:   RefreshReauth,
			ToolScopes: map[string][]string{
				"ig_me":              {"instagram_basic", "pages_show_list"},
				"ig_list_media":      {"instagram_basic", "pages_show_list"},
				"ig_get_quota":       {"instagram_basic", "pages_show_list"},
				"ig_publish":         {"instagram_basic", "instagram_content_publish", "pages_show_list"},
				"ig_list_comments":   {"instagram_basic", "instagram_manage_comments", "pages_show_list"},
				"ig_reply_comment":   {"instagram_basic", "instagram_manage_comments", "pages_show_list"},
				"ig_hide_comment":    {"instagram_basic", "instagram_manage_comments", "pages_show_list"},
				"ig_delete_comment":  {"instagram_basic", "instagram_manage_comments", "pages_show_list"},
				"ig_get_insights":    {"instagram_basic", "instagram_manage_insights", "pages_show_list"},
				"ig_dm_list_threads": {"instagram_basic", "instagram_manage_messages", "pages_show_list"},
				"ig_dm_get_thread":   {"instagram_basic", "instagram_manage_messages", "pages_show_list"},
				"ig_dm_send":         {"instagram_basic", "instagram_manage_messages", "pages_show_list"},
			},
		},
		domain.AuthUnified: {
			Name:      domain.AuthUnified,
			Host:      HostFacebook,
			TokenType: TokenTypeSUAT,
			Refresh:   RefreshNone,
			ToolScopes: map[string][]string{
				"ig_me":              {"instagram_basic"},
				"ig_list_media":      {"instagram_basic"},
				"ig_get_quota":       {"instagram_basic"},
				"ig_publish":         {"instagram_basic", "instagram_content_publish"},
				"ig_list_comments":   {"instagram_basic", "instagram_manage_comments"},
				"ig_reply_comment":   {"instagram_basic", "instagram_manage_comments"},
				"ig_hide_comment":    {"instagram_basic", "instagram_manage_comments"},
				"ig_delete_comment":  {"instagram_basic", "instagram_manage_comments"},
				"ig_get_insights":    {"instagram_basic", "instagram_manage_insights"},
				"ig_dm_list_threads": {"instagram_basic", "instagram_manage_messages"},
				"ig_dm_get_thread":   {"instagram_basic", "instagram_manage_messages"},
				"ig_dm_send":         {"instagram_basic", "instagram_manage_messages"},
			},
		},
	}
}

// ProfileFor returns the Profile for p, if p is a known Instagram auth profile.
func ProfileFor(p domain.AuthProfile) (Profile, bool) {
	prof, ok := Profiles()[p]
	return prof, ok
}

// AuthorizeBaseURL returns the OAuth authorize URL for an OAuth-based IG profile.
func AuthorizeBaseURL(p domain.AuthProfile) string {
	switch p {
	case domain.AuthIGLogin:
		return AuthorizeURLInstagram
	case domain.AuthFBLoginPage:
		return AuthorizeURLFacebook
	case domain.AuthThreads, domain.AuthUnified:
		return ""
	default:
		return ""
	}
}

// BaseURLForHost returns the HTTPS base URL for a profile host.
func BaseURLForHost(host string) string {
	return "https://" + host
}

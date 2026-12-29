package mcp_test

import (
	"slices"
	"strings"
	"testing"
)

// T-16-03-11
// FR-110 AC1
func TestMCP_Both_Catalog_IGToolsetsOffByDefault(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			t.Run("default-no-ig-tools", func(t *testing.T) {
				ts := newServer(t, withWave2())
				c := connect(t, ts, era, tpStdio)
				names := c.listNames()
				for _, n := range names {
					if strings.HasPrefix(n, "ig_") {
						t.Errorf("default tools/list unexpectedly includes %q", n)
					}
				}
			})

			t.Run("ig-read-only", func(t *testing.T) {
				ts := newServer(t, withWave2(), withToolsets("ig.read"))
				c := connect(t, ts, era, tpStdio)
				got := c.listNames()
				want := []string{
					"ig_business_discovery",
					"ig_get_hashtag_media",
					"ig_get_media",
					"ig_get_quota",
					"ig_list_collab_invites",
					"ig_list_comments",
					"ig_list_media",
					"ig_list_mentions",
					"ig_list_stories",
					"ig_me",
					"ig_search_audio",
					"ig_search_hashtag",
				}
				if !slices.Equal(got, want) {
					t.Errorf("tools/list(ig.read) = %v, want %v", got, want)
				}
			})

			t.Run("ig-read-and-write", func(t *testing.T) {
				ts := newServer(t, withWave2(), withToolsets("ig.read", "ig.write"))
				c := connect(t, ts, era, tpStdio)
				got := c.listNames()
				want := []string{
					"ig_business_discovery",
					"ig_get_hashtag_media",
					"ig_get_media",
					"ig_get_quota",
					"ig_list_collab_invites",
					"ig_list_comments",
					"ig_list_media",
					"ig_list_mentions",
					"ig_list_stories",
					"ig_me",
					"ig_publish",
					"ig_reply_comment",
					"ig_respond_collab_invite",
					"ig_search_audio",
					"ig_search_hashtag",
				}
				if !slices.Equal(got, want) {
					t.Errorf("tools/list(ig.read,ig.write) = %v, want %v", got, want)
				}
			})
		})
	}
}

package instagram_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func jsonResponse(status int, body []byte) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(body)),
	}
}

func loadDiscoveryFixtureBody(t *testing.T, name string) []byte {
	t.Helper()
	p := filepath.Join("..", "..", "..", "testdata", "fixtures", "instagram", name)
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	var env struct {
		Body json.RawMessage `json:"body"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("unmarshal fixture %s: %v", name, err)
	}
	if len(env.Body) == 0 {
		t.Fatalf("fixture %s has empty body", name)
	}
	return env.Body
}

func newTestDiscoveryClient(rt roundTripFunc) *instagram.HTTPClient {
	prof, _ := instagram.ProfileFor(domain.AuthUnified)
	return instagram.NewClient(instagram.ClientConfig{
		Doer:     &http.Client{Transport: rt},
		Profile:  prof,
		Token:    "test-token",
		IGUserID: "17841400000010001",
		Clock:    clock.Real{},
	})
}

func TestFlow_IGBusinessDiscovery_OKAndCursor(t *testing.T) {
	body := loadDiscoveryFixtureBody(t, "business_discovery_ok.json")
	var capturedFields string
	var capturedPath string

	client := newTestDiscoveryClient(func(req *http.Request) (*http.Response, error) {
		capturedPath = req.URL.Path
		capturedFields = req.URL.Query().Get("fields")
		return jsonResponse(http.StatusOK, body), nil
	})

	res, err := client.BusinessDiscovery(context.Background(), "17841400000010001", "@competitor_studio", 2, "PREV_CUR")
	if err != nil {
		t.Fatalf("BusinessDiscovery: %v", err)
	}
	if capturedPath != "/v22.0/17841400000010001" {
		t.Errorf("path = %q, want /v22.0/17841400000010001", capturedPath)
	}
	if !strings.Contains(capturedFields, "business_discovery.username(competitor_studio)") {
		t.Errorf("fields = %q, missing stripped username", capturedFields)
	}
	if !strings.Contains(capturedFields, "media.limit(2).after(PREV_CUR)") {
		t.Errorf("fields = %q, missing media.limit(2).after(PREV_CUR)", capturedFields)
	}
	if res.FallbackUsed {
		t.Errorf("FallbackUsed = true, want false")
	}
	if res.Username != "competitor_studio" || res.FollowersCount != 42500 || res.MediaCount != 128 {
		t.Errorf("unexpected profile: %+v", res)
	}
	if len(res.Media) != 2 {
		t.Fatalf("len(Media) = %d, want 2", len(res.Media))
	}
	if res.Media[0].LikeCount == nil || *res.Media[0].LikeCount != 1420 {
		t.Errorf("Media[0].LikeCount = %v, want 1420", res.Media[0].LikeCount)
	}
	if res.After != "BD_AFTER_CURSOR_1" {
		t.Errorf("After = %q, want BD_AFTER_CURSOR_1 (never paging.next)", res.After)
	}
}

func TestFlow_IGBusinessDiscovery_Code100Fallback(t *testing.T) {
	var calls []string
	client := newTestDiscoveryClient(func(req *http.Request) (*http.Response, error) {
		fields := req.URL.Query().Get("fields")
		calls = append(calls, fields)
		if len(calls) == 1 {
			return jsonResponse(http.StatusBadRequest, []byte(`{
				"error": {
					"message": "(#100) Tried accessing nonexisting field (website) on node type (IGUser)",
					"type": "OAuthException",
					"code": 100
				}
			}`)), nil
		}
		return jsonResponse(http.StatusOK, []byte(`{
			"business_discovery": {
				"followers_count": 1200,
				"media_count": 45,
				"media": {
					"data": [
						{
							"id": "17900000000020099",
							"media_type": "IMAGE",
							"timestamp": "2026-12-21T10:00:00+0000",
							"like_count": 88,
							"comments_count": 4
						}
					]
				}
			},
			"id": "17841400000010001"
		}`)), nil
	})

	res, err := client.BusinessDiscovery(context.Background(), "", "restricted_biz", 5, "")
	if err != nil {
		t.Fatalf("BusinessDiscovery fallback: %v", err)
	}
	if len(calls) != 2 {
		t.Fatalf("calls = %d, want 2 (initial + single code-100 fallback)", len(calls))
	}
	if !strings.Contains(calls[0], "website") {
		t.Errorf("first call should request full fields, got %q", calls[0])
	}
	if strings.Contains(calls[1], "website") || strings.Contains(calls[1], "biography") {
		t.Errorf("fallback call should use minimal safe fields, got %q", calls[1])
	}
	if !res.FallbackUsed {
		t.Errorf("FallbackUsed = false, want true")
	}
	if res.Username != "restricted_biz" || res.FollowersCount != 1200 || len(res.Media) != 1 {
		t.Errorf("unexpected fallback result: %+v", res)
	}
}

func TestFlow_IGGetMedia_FullAndStoryFallback(t *testing.T) {
	t.Run("full_carousel_media", func(t *testing.T) {
		client := newTestDiscoveryClient(func(req *http.Request) (*http.Response, error) {
			if req.URL.Path != "/v22.0/17900000000030099" {
				t.Errorf("path = %q", req.URL.Path)
			}
			fields := req.URL.Query().Get("fields")
			if !strings.Contains(fields, "like_count") || !strings.Contains(fields, "comments_count") {
				t.Errorf("fields = %q, missing like_count/comments_count", fields)
			}
			return jsonResponse(http.StatusOK, []byte(`{
				"id": "17900000000030099",
				"media_type": "CAROUSEL_ALBUM",
				"media_product_type": "FEED",
				"caption": "Carousel post",
				"permalink": "https://www.instagram.com/p/CAR01/",
				"timestamp": "2026-12-27T12:00:00+0000",
				"like_count": 321,
				"comments_count": 12,
				"children": {
					"data": [
						{"id": "17900000000030100", "media_type": "IMAGE", "media_url": "https://cdn.example/1.jpg"}
					]
				}
			}`)), nil
		})

		d, err := client.GetMedia(context.Background(), "17900000000030099")
		if err != nil {
			t.Fatalf("GetMedia: %v", err)
		}
		if d.FallbackUsed {
			t.Errorf("FallbackUsed = true, want false")
		}
		if d.LikeCount == nil || *d.LikeCount != 321 || d.CommentsCount == nil || *d.CommentsCount != 12 {
			t.Errorf("counts = (%v, %v), want (321, 12)", d.LikeCount, d.CommentsCount)
		}
		if len(d.Children) != 1 || d.Children[0].ID != "17900000000030100" {
			t.Errorf("Children = %+v, want 1 child", d.Children)
		}
	})

	t.Run("story_fallback_strips_counts", func(t *testing.T) {
		storyBody := loadDiscoveryFixtureBody(t, "media_story_fallback.json")
		var fieldsSeen []string
		client := newTestDiscoveryClient(func(req *http.Request) (*http.Response, error) {
			fieldsSeen = append(fieldsSeen, req.URL.Query().Get("fields"))
			if len(fieldsSeen) == 1 {
				return jsonResponse(http.StatusBadRequest, []byte(`{
					"error": {
						"message": "(#100) Tried accessing nonexisting field (like_count) on node type (IGMedia)",
						"type": "OAuthException",
						"code": 100
					}
				}`)), nil
			}
			return jsonResponse(http.StatusOK, storyBody), nil
		})

		d, err := client.GetMedia(context.Background(), "17900000000030001")
		if err != nil {
			t.Fatalf("GetMedia story fallback: %v", err)
		}
		if len(fieldsSeen) != 2 {
			t.Fatalf("requests = %d, want 2", len(fieldsSeen))
		}
		if strings.Contains(fieldsSeen[1], "like_count") || strings.Contains(fieldsSeen[1], "comments_count") {
			t.Errorf("fallback fields must omit like_count & comments_count: %q", fieldsSeen[1])
		}
		if !d.FallbackUsed {
			t.Errorf("FallbackUsed = false, want true")
		}
		if d.MediaProductType != "STORY" || d.LikeCount != nil || d.CommentsCount != nil {
			t.Errorf("unexpected story detail: %+v", d)
		}
	})
}

func TestFlow_IGHashtagSearchAndMedia(t *testing.T) {
	searchBody := loadDiscoveryFixtureBody(t, "hashtag_search.json")
	mediaBody := loadDiscoveryFixtureBody(t, "hashtag_media.json")

	var seenPaths []string
	var seenQueries []string
	client := newTestDiscoveryClient(func(req *http.Request) (*http.Response, error) {
		seenPaths = append(seenPaths, req.URL.Path)
		seenQueries = append(seenQueries, req.URL.RawQuery)
		switch req.URL.Path {
		case "/v22.0/ig_hashtag_search":
			return jsonResponse(http.StatusOK, searchBody), nil
		case "/v22.0/17843857450040591/top_media", "/v22.0/17843857450040591/recent_media":
			return jsonResponse(http.StatusOK, mediaBody), nil
		default:
			t.Fatalf("unexpected path %q", req.URL.Path)
			return nil, nil
		}
	})

	ctx := context.Background()
	sr, err := client.SearchHashtag(ctx, "17841400000010001", "москва")
	if err != nil {
		t.Fatalf("SearchHashtag: %v", err)
	}
	if sr.ID != "17843857450040591" || sr.Name != "москва" {
		t.Errorf("SearchHashtag = %+v", sr)
	}

	page, err := client.GetHashtagMedia(ctx, "17841400000010001", sr.ID, "recent", 10, "PREV_HT")
	if err != nil {
		t.Fatalf("GetHashtagMedia: %v", err)
	}
	if len(page.Items) != 2 {
		t.Fatalf("len(Items) = %d, want 2", len(page.Items))
	}
	if page.Items[1].ChildrenCount != 2 {
		t.Errorf("Items[1].ChildrenCount = %d, want 2", page.Items[1].ChildrenCount)
	}
	if page.After != "HT_AFTER_CURSOR_1" {
		t.Errorf("After = %q, want HT_AFTER_CURSOR_1", page.After)
	}
	if seenPaths[1] != "/v22.0/17843857450040591/recent_media" {
		t.Errorf("second path = %q, want recent_media", seenPaths[1])
	}
	if !strings.Contains(seenQueries[1], "user_id=17841400000010001") || !strings.Contains(seenQueries[1], "after=PREV_HT") {
		t.Errorf("query = %q, missing user_id or after", seenQueries[1])
	}

	// Empty search result -> not_found.
	emptyClient := newTestDiscoveryClient(func(req *http.Request) (*http.Response, error) {
		return jsonResponse(http.StatusOK, []byte(`{"data":[]}`)), nil
	})
	_, err = emptyClient.SearchHashtag(ctx, "", "nonexistent")
	e, ok := errs.As(err)
	if !ok || e.Code != errs.CodeNotFound {
		t.Errorf("empty hashtag search err = %v, want not_found", err)
	}
}

func TestFlow_IGMentions_TagsMediaAndComment(t *testing.T) {
	tagsBody := loadDiscoveryFixtureBody(t, "mentions_tags.json")

	client := newTestDiscoveryClient(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/v22.0/17841400000010001/tags" {
			return jsonResponse(http.StatusOK, tagsBody), nil
		}
		fields := req.URL.Query().Get("fields")
		if strings.HasPrefix(fields, "mentioned_media.media_id(17900000000050002)") {
			return jsonResponse(http.StatusOK, []byte(`{
				"mentioned_media": {
					"id": "17900000000050002",
					"caption": "Shoutout to @demo_creator",
					"media_type": "VIDEO",
					"media_product_type": "REELS",
					"permalink": "https://www.instagram.com/reel/MM01/",
					"timestamp": "2026-12-26T15:00:00+0000",
					"username": "fan_account",
					"like_count": 77,
					"comments_count": 3
				},
				"id": "17841400000010001"
			}`)), nil
		}
		if strings.HasPrefix(fields, "mentioned_comment.comment_id(17900000000050003)") {
			return jsonResponse(http.StatusOK, []byte(`{
				"mentioned_comment": {
					"id": "17900000000050003",
					"text": "Hey @demo_creator check this out!",
					"timestamp": "2026-12-26T16:00:00+0000",
					"username": "commenter_one",
					"like_count": 5,
					"media": {
						"id": "17900000000050002",
						"media_type": "VIDEO",
						"permalink": "https://www.instagram.com/reel/MM01/",
						"caption": "Parent media caption",
						"timestamp": "2026-12-26T15:00:00+0000"
					}
				},
				"id": "17841400000010001"
			}`)), nil
		}
		t.Fatalf("unexpected request: path=%q fields=%q", req.URL.Path, fields)
		return nil, nil
	})

	ctx := context.Background()

	tags, err := client.ListTags(ctx, "17841400000010001", 25, "")
	if err != nil {
		t.Fatalf("ListTags: %v", err)
	}
	if len(tags.Items) != 1 || tags.Items[0].Username != "partner_brand" || tags.After != "TAGS_AFTER_CURSOR_1" {
		t.Errorf("ListTags = %+v", tags)
	}

	mm, err := client.GetMentionedMedia(ctx, "17841400000010001", "17900000000050002")
	if err != nil {
		t.Fatalf("GetMentionedMedia: %v", err)
	}
	if mm.ID != "17900000000050002" || mm.Username != "fan_account" {
		t.Errorf("GetMentionedMedia = %+v", mm)
	}

	mc, err := client.GetMentionedComment(ctx, "17841400000010001", "17900000000050003")
	if err != nil {
		t.Fatalf("GetMentionedComment: %v", err)
	}
	if mc.ID != "17900000000050003" || mc.Username != "commenter_one" || mc.Media == nil || mc.Media.ID != "17900000000050002" {
		t.Errorf("GetMentionedComment = %+v", mc)
	}

	// Metacharacter injection rejected before HTTP call.
	if _, err := client.GetMentionedMedia(ctx, "", "123){id}"); err == nil {
		t.Errorf("expected invalid_argument for metacharacter media_id")
	}
}

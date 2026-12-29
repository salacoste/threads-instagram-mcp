package threads_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/graph"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

func newThreadsClient(mf *metafake.Fake) *threads.Client {
	return threads.New(&graph.Client{
		Doer:  &http.Client{Transport: mf.RoundTripper()},
		Clock: clock.Real{},
	})
}

// T-04-01-1
// NFR-COMP-5
func TestThreadsClient_EndToEndAgainstMetafake(t *testing.T) {
	ctx := context.Background()
	mf := metafake.New(t)
	mf.Seed("post-with-thread")
	mf.SeedMention(metafake.OneAccountID, "hey @metafake_one", "other_user")
	mf.SeedApp(metafake.App{
		ClientID:     "app_1",
		ClientSecret: "secret_1",
		RedirectURIs: []string{"http://127.0.0.1:8787/callback"},
	})

	c := newThreadsClient(mf)
	tok := metafake.OneAccountToken

	// Me
	prof, err := c.Me(ctx, tok)
	if err != nil {
		t.Fatalf("Me: %v", err)
	}
	if prof.ID != metafake.OneAccountID || prof.Username != metafake.OneAccountHandle {
		t.Fatalf("Me = %+v, want ID=%s Username=%s", prof, metafake.OneAccountID, metafake.OneAccountHandle)
	}

	// ListPosts & GetPost
	posts, err := c.ListPosts(ctx, tok, "", threads.ListPostsOptions{Limit: 10})
	if err != nil || len(posts.Posts) == 0 {
		t.Fatalf("ListPosts: posts=%d err=%v", len(posts.Posts), err)
	}
	post, err := c.GetPost(ctx, tok, "P1", []string{"id", "text", "permalink"})
	if err != nil || post.ID != "P1" {
		t.Fatalf("GetPost: post=%+v err=%v", post, err)
	}

	// Replies & Conversation
	replies, err := c.Replies(ctx, tok, "P1", threads.PageOptions{Limit: 10})
	if err != nil || len(replies.Replies) != 3 {
		t.Fatalf("Replies: len=%d err=%v", len(replies.Replies), err)
	}
	conv, err := c.Conversation(ctx, tok, "P1", threads.PageOptions{Limit: 10})
	if err != nil || len(conv.Replies) != 5 {
		t.Fatalf("Conversation: len=%d err=%v", len(conv.Replies), err)
	}

	// Mentions & KeywordSearch
	mentions, err := c.Mentions(ctx, tok, "", threads.PageOptions{Limit: 10})
	if err != nil || len(mentions.Posts) != 1 {
		t.Fatalf("Mentions: len=%d err=%v", len(mentions.Posts), err)
	}
	search, err := c.KeywordSearch(ctx, tok, threads.SearchOptions{Query: "Root", SearchType: "TOP", SearchMode: "KEYWORD", Limit: 5})
	if err != nil || len(search.Posts) == 0 {
		t.Fatalf("KeywordSearch: len=%d err=%v", len(search.Posts), err)
	}

	// MediaInsights & UserInsights
	mediaMetrics, err := c.MediaInsights(ctx, tok, "P1", []string{"likes", "replies"})
	if err != nil || len(mediaMetrics) != 2 {
		t.Fatalf("MediaInsights: len=%d err=%v", len(mediaMetrics), err)
	}
	userMetrics, err := c.UserInsights(ctx, tok, "", threads.UserInsightsOptions{Metrics: []string{"followers_count"}})
	if err != nil || len(userMetrics) != 1 {
		t.Fatalf("UserInsights: len=%d err=%v", len(userMetrics), err)
	}
	if v, ok := userMetrics[0].IntValue(); !ok || v != 1000 {
		t.Fatalf("followers_count = %d (ok=%v), want 1000", v, ok)
	}

	// CreateContainer -> ContainerStatus -> Publish -> Delete
	cid, err := c.CreateContainer(ctx, tok, "", threads.CreateContainerRequest{MediaType: "TEXT", Text: "new post"})
	if err != nil || cid == "" {
		t.Fatalf("CreateContainer: cid=%q err=%v", cid, err)
	}
	mf.Clock().Advance(15 * time.Second)
	st, err := c.ContainerStatus(ctx, tok, cid)
	if err != nil || st.Status != "FINISHED" {
		t.Fatalf("ContainerStatus: %+v err=%v", st, err)
	}
	pid, err := c.Publish(ctx, tok, "", cid)
	if err != nil || pid == "" {
		t.Fatalf("Publish: pid=%q err=%v", pid, err)
	}
	del, err := c.Delete(ctx, tok, pid)
	if err != nil || !del.Success || del.DeletedID != pid {
		t.Fatalf("Delete: %+v err=%v", del, err)
	}

	// OAuth: ExchangeCode -> ExchangeLongLived -> DebugToken -> RefreshToken
	authURL := "https://threads.net/oauth/authorize?client_id=app_1&redirect_uri=" +
		url.QueryEscape("http://127.0.0.1:8787/callback") +
		"&scope=threads_basic&state=st1"
	redir, err := mf.OAuth().Approve(authURL, metafake.Grant{})
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	parsed, _ := url.Parse(redir)
	code := parsed.Query().Get("code")

	shortTok, err := c.ExchangeCode(ctx, threads.ExchangeCodeRequest{
		ClientID:     "app_1",
		ClientSecret: "secret_1",
		RedirectURI:  "http://127.0.0.1:8787/callback",
		Code:         code,
	})
	if err != nil || shortTok.AccessToken == "" || string(shortTok.UserID) != metafake.OneAccountID {
		t.Fatalf("ExchangeCode: %+v err=%v", shortTok, err)
	}
	longTok, err := c.ExchangeLongLived(ctx, shortTok.AccessToken, "secret_1")
	if err != nil || longTok.AccessToken == "" || longTok.ExpiresIn <= 0 {
		t.Fatalf("ExchangeLongLived: %+v err=%v", longTok, err)
	}
	dbg, err := c.DebugToken(ctx, longTok.AccessToken, longTok.AccessToken)
	if err != nil || !dbg.IsValid || dbg.UserID != metafake.OneAccountID {
		t.Fatalf("DebugToken: %+v err=%v", dbg, err)
	}
	refreshed, err := c.RefreshToken(ctx, longTok.AccessToken)
	if err != nil || refreshed.AccessToken == "" || refreshed.ExpiresIn <= 0 {
		t.Fatalf("RefreshToken: %+v err=%v", refreshed, err)
	}

	// PublishingLimit against metafake
	limit, err := c.PublishingLimit(ctx, tok, "")
	if err != nil {
		t.Fatalf("PublishingLimit: %v", err)
	}
	if limit.QuotaTotal != 250 || limit.ReplyQuotaTotal != 1000 || limit.DeleteQuotaTotal != 100 {
		t.Fatalf("PublishingLimit totals = %+v, want 250/1000/100", limit)
	}
	if limit.ConfigJSON == "" {
		t.Fatalf("PublishingLimit ConfigJSON is empty")
	}

	// HideReply / UnhideReply against metafake
	replyID := replies.Replies[0].ID
	if err := c.HideReply(ctx, tok, replyID); err != nil {
		t.Fatalf("HideReply: %v", err)
	}
	if err := c.UnhideReply(ctx, tok, replyID); err != nil {
		t.Fatalf("UnhideReply: %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestThreadsClient_Wave2MethodsAnd2026ContainerFields(t *testing.T) {
	ctx := context.Background()

	var (
		gotMethod string
		gotPath   string
		gotQuery  url.Values
		gotForm   url.Values
		respBody  string
	)
	c := threads.New(&graph.Client{
		Doer: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				gotMethod = r.Method
				gotPath = r.URL.Path
				gotQuery = r.URL.Query()
				gotForm = nil
				if r.Body != nil {
					raw, _ := io.ReadAll(r.Body)
					_ = r.Body.Close()
					if len(raw) > 0 {
						gotForm, _ = url.ParseQuery(string(raw))
					}
				}
				return jsonResponse(http.StatusOK, respBody), nil
			}),
		},
		Clock: clock.Real{},
	})

	// Repost
	respBody = `{"id":"repost_99"}`
	repostID, err := c.Repost(ctx, "tok", "post_1")
	if err != nil || repostID != "repost_99" {
		t.Fatalf("Repost = %q, %v; want repost_99", repostID, err)
	}
	if gotMethod != http.MethodPost || !strings.HasSuffix(gotPath, "/post_1/repost") {
		t.Fatalf("Repost request = %s %s", gotMethod, gotPath)
	}

	// PendingReplies
	respBody = `{"data":[{"id":"pr_1","text":"hi","username":"bob","reply_approval_status":"pending"}],"paging":{"cursors":{"after":"cur_2"}}}`
	page, err := c.PendingReplies(ctx, "tok", "post_1", threads.PageOptions{Limit: 10, Cursor: "cur_1", Status: "pending"})
	if err != nil {
		t.Fatalf("PendingReplies: %v", err)
	}
	if gotMethod != http.MethodGet || !strings.HasSuffix(gotPath, "/post_1/pending_replies") {
		t.Fatalf("PendingReplies request = %s %s", gotMethod, gotPath)
	}
	if gotQuery.Get("approval_status") != "pending" || gotQuery.Get("after") != "cur_1" || gotQuery.Get("limit") != "10" {
		t.Fatalf("PendingReplies query = %v", gotQuery)
	}
	if len(page.Replies) != 1 || page.Replies[0].ID != "pr_1" || page.NextCursor != "cur_2" {
		t.Fatalf("PendingReplies page = %+v", page)
	}

	// ManagePendingReply (approve & ignore)
	respBody = `{"success":true}`
	if err := c.ManagePendingReply(ctx, "tok", "pr_1", true); err != nil {
		t.Fatalf("ManagePendingReply(approve): %v", err)
	}
	if gotMethod != http.MethodPost || !strings.HasSuffix(gotPath, "/pr_1/manage_pending_reply") || gotForm.Get("approve") != "true" {
		t.Fatalf("ManagePendingReply(approve) = %s %s form=%v", gotMethod, gotPath, gotForm)
	}
	if err := c.ManagePendingReply(ctx, "tok", "pr_2", false); err != nil {
		t.Fatalf("ManagePendingReply(ignore): %v", err)
	}
	if gotForm.Get("approve") != "false" {
		t.Fatalf("ManagePendingReply(ignore) form=%v", gotForm)
	}

	// CreateContainer with all 2026 fields
	respBody = `{"id":"cid_2026"}`
	cid, err := c.CreateContainer(ctx, "tok", "user_1", threads.CreateContainerRequest{
		MediaType:      "TEXT",
		Text:           "hello world",
		AltText:        "alt",
		ReplyControl:   string(domain.ReplyControlMentionedOnly),
		TopicTag:       "golang",
		LinkAttachment: "https://example.com",
		Poll: &domain.PollSpec{
			Options:         []string{"yes", "no", "maybe"},
			DurationSeconds: 86400,
		},
		GIF: &domain.GIFRef{
			Provider: "GIPHY",
			ID:       "gif_123",
		},
		Ghost:        true,
		SpoilerMedia: true,
		TextSpoilers: []domain.TextSpoiler{{Offset: 6, Length: 5}},
		TextAttachment: &domain.TextAttachment{
			Plaintext: "long form text",
			LinkURL:   "https://example.com/more",
			Styling:   []domain.TextStyling{{Offset: 0, Length: 4, Style: "bold"}},
		},
		IsMadeWithAI:         true,
		LocationID:           "loc_42",
		EnableReplyApprovals: true,
	})
	if err != nil || cid != "cid_2026" {
		t.Fatalf("CreateContainer = %q, %v", cid, err)
	}

	checks := map[string]string{
		"media_type":             "TEXT",
		"text":                   "hello world",
		"alt_text":               "alt",
		"reply_control":          "mentioned_only",
		"topic_tag":              "golang",
		"link_attachment":        "https://example.com",
		"is_ghost_post":          "true",
		"is_spoiler_media":       "true",
		"is_ai_generated":        "true",
		"location_id":            "loc_42",
		"enable_reply_approvals": "true",
	}
	for k, want := range checks {
		if got := gotForm.Get(k); got != want {
			t.Errorf("form[%q] = %q, want %q", k, got, want)
		}
	}

	var poll map[string]any
	if err := json.Unmarshal([]byte(gotForm.Get("poll_attachment")), &poll); err != nil {
		t.Fatalf("unmarshal poll_attachment: %v", err)
	}
	if poll["option_a"] != "yes" || poll["option_b"] != "no" || poll["option_c"] != "maybe" {
		t.Errorf("poll_attachment = %v", poll)
	}

	var gif map[string]string
	if err := json.Unmarshal([]byte(gotForm.Get("gif_attachment")), &gif); err != nil {
		t.Fatalf("unmarshal gif_attachment: %v", err)
	}
	if gif["gif_id"] != "gif_123" || gif["provider"] != "GIPHY" {
		t.Errorf("gif_attachment = %v", gif)
	}

	var entities []map[string]any
	if err := json.Unmarshal([]byte(gotForm.Get("text_entities")), &entities); err != nil {
		t.Fatalf("unmarshal text_entities: %v", err)
	}
	if len(entities) != 1 || entities[0]["entity_type"] != "spoiler" {
		t.Errorf("text_entities = %v", entities)
	}

	var textAtt domain.TextAttachment
	if err := json.Unmarshal([]byte(gotForm.Get("text_attachment")), &textAtt); err != nil {
		t.Fatalf("unmarshal text_attachment: %v", err)
	}
	if textAtt.Plaintext != "long form text" || textAtt.LinkURL != "https://example.com/more" || len(textAtt.Styling) != 1 {
		t.Errorf("text_attachment = %+v", textAtt)
	}
}

func TestThreadsClient_Wave7B_CrossreshareGeoGatingAndCarouselChildAILabel(t *testing.T) {
	ctx := context.Background()
	var forms []url.Values

	c := threads.New(&graph.Client{
		Doer: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				raw, _ := io.ReadAll(r.Body)
				_ = r.Body.Close()
				f, _ := url.ParseQuery(string(raw))
				forms = append(forms, f)
				return jsonResponse(http.StatusOK, `{"id":"cid_1"}`), nil
			}),
		},
		Clock: clock.Real{},
	})

	// Parent container gets crossreshare, geo-gating, and is_ai_generated.
	if _, err := c.CreateContainer(ctx, "tok", "user_1", threads.CreateContainerRequest{
		MediaType:                "CAROUSEL",
		Children:                 []string{"c1", "c2"},
		IsMadeWithAI:             true,
		CrossreshareToIG:         true,
		CrossreshareToIGDarkMode: true,
		AllowlistedCountryCodes:  []string{"US", "CA"},
	}); err != nil {
		t.Fatalf("CreateContainer parent: %v", err)
	}

	// Carousel child container must NEVER emit is_ai_generated, crossreshare_to_ig, or allowlisted_country_codes.
	if _, err := c.CreateContainer(ctx, "tok", "user_1", threads.CreateContainerRequest{
		MediaType:                "IMAGE",
		ImageURL:                 "https://cdn.example/1.jpg",
		IsCarouselItem:           true,
		IsMadeWithAI:             true,
		CrossreshareToIG:         true,
		CrossreshareToIGDarkMode: true,
		AllowlistedCountryCodes:  []string{"US"},
	}); err != nil {
		t.Fatalf("CreateContainer child: %v", err)
	}

	if len(forms) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(forms))
	}
	parentForm, childForm := forms[0], forms[1]

	if parentForm.Get("is_ai_generated") != "true" {
		t.Errorf("parent is_ai_generated = %q, want true", parentForm.Get("is_ai_generated"))
	}
	if parentForm.Get("crossreshare_to_ig") != "true" || parentForm.Get("crossreshare_to_ig_dark_mode") != "true" {
		t.Errorf("parent crossreshare flags = %q / %q", parentForm.Get("crossreshare_to_ig"), parentForm.Get("crossreshare_to_ig_dark_mode"))
	}
	if parentForm.Get("allowlisted_country_codes") != `["US","CA"]` {
		t.Errorf("parent allowlisted_country_codes = %q, want [\"US\",\"CA\"]", parentForm.Get("allowlisted_country_codes"))
	}

	for _, forbidden := range []string{"is_ai_generated", "is_made_with_ai", "crossreshare_to_ig", "crossreshare_to_ig_dark_mode", "allowlisted_country_codes"} {
		if got := childForm.Get(forbidden); got != "" {
			t.Errorf("child container must not emit %s, got %q", forbidden, got)
		}
	}
}

func TestThreadsClient_Wave7B_DiscoveryAndLocationFallback(t *testing.T) {
	ctx := context.Background()

	t.Run("location_search_q_to_query_fallback", func(t *testing.T) {
		var seenQueries []url.Values
		c := threads.New(&graph.Client{
			Doer: &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					q := r.URL.Query()
					seenQueries = append(seenQueries, q)
					if q.Get("q") != "" {
						return jsonResponse(http.StatusBadRequest, `{"error":{"message":"Invalid parameter q","type":"OAuthException","code":100}}`), nil
					}
					if q.Get("query") == "Tokyo" {
						return jsonResponse(http.StatusOK, `{"data":[{"id":"104022926303756","name":"Tokyo","city":"Tokyo","country":"Japan"}]}`), nil
					}
					return jsonResponse(http.StatusBadRequest, `{"error":{"message":"missing query","code":100}}`), nil
				}),
			},
			Clock: clock.Real{},
		})

		locs, err := c.SearchLocations(ctx, "tok", "Tokyo", nil, nil)
		if err != nil {
			t.Fatalf("SearchLocations: %v", err)
		}
		if len(seenQueries) != 2 {
			t.Fatalf("expected 2 attempts (q then query), got %d", len(seenQueries))
		}
		if seenQueries[0].Get("q") != "Tokyo" || seenQueries[1].Get("query") != "Tokyo" || seenQueries[1].Get("q") != "" {
			t.Fatalf("unexpected queries: first=%v second=%v", seenQueries[0], seenQueries[1])
		}
		if len(locs) != 1 || locs[0].ID != "104022926303756" || locs[0].Name != "Tokyo" {
			t.Fatalf("locs = %+v", locs)
		}
	})

	t.Run("profile_lookup_enriches_discovery_hint", func(t *testing.T) {
		c := threads.New(&graph.Client{
			Doer: &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					return jsonResponse(http.StatusBadRequest, `{"error":{"message":"Profile not accessible","type":"OAuthException","code":100}}`), nil
				}),
			},
			Clock: clock.Real{},
		})
		_, err := c.ProfileLookup(ctx, "tok", "@someone")
		e, ok := errs.As(err)
		if !ok {
			t.Fatalf("expected *errs.Error, got %v", err)
		}
		if !strings.Contains(e.Hint, "threads_profile_discovery") {
			t.Fatalf("expected hint to mention threads_profile_discovery, got %q", e.Hint)
		}
	})

	t.Run("metafake_profile_and_locations_end_to_end", func(t *testing.T) {
		mf := metafake.New(t)
		mf.Seed("post-with-thread")
		c := newThreadsClient(mf)
		tok := metafake.OneAccountToken

		prof, err := c.ProfileLookup(ctx, tok, "@"+metafake.OneAccountHandle)
		if err != nil {
			t.Fatalf("ProfileLookup: %v", err)
		}
		if prof.Username != metafake.OneAccountHandle {
			t.Fatalf("Username = %q, want %q", prof.Username, metafake.OneAccountHandle)
		}

		posts, err := c.ProfilePosts(ctx, tok, "@"+metafake.OneAccountHandle, 5, "")
		if err != nil || len(posts.Posts) == 0 {
			t.Fatalf("ProfilePosts: len=%d err=%v", len(posts.Posts), err)
		}

		locs, err := c.SearchLocations(ctx, tok, "Tokyo", nil, nil)
		if err != nil || len(locs) != 1 || locs[0].ID != "104022926303756" {
			t.Fatalf("SearchLocations: locs=%+v err=%v", locs, err)
		}

		loc, err := c.GetLocation(ctx, tok, "104022926303756")
		if err != nil || loc.Name != "Tokyo" {
			t.Fatalf("GetLocation: loc=%+v err=%v", loc, err)
		}
	})
}

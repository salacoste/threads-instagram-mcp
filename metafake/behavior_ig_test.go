package metafake_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/metafake"
)

const (
	igFBBase   = "https://graph.facebook.com/v22.0"
	igFBRoot   = "https://graph.facebook.com"
	igHostBase = "https://graph.instagram.com/v22.0"
	igHostRoot = "https://graph.instagram.com"
)

func igRTFacebook(t testing.TB, f *metafake.Fake) *api {
	return &api{t: t, c: &http.Client{Transport: f.RoundTripper()}, base: igFBBase, root: igFBRoot}
}

func igRTInstagram(t testing.TB, f *metafake.Fake) *api {
	return &api{t: t, c: &http.Client{Transport: f.RoundTripper()}, base: igHostBase, root: igHostRoot}
}

func igSrvAPI(t testing.TB, f *metafake.Fake) *api {
	u := strings.TrimRight(f.URL(), "/")
	return &api{t: t, c: f.Server().Client(), base: u + "/v22.0", root: u}
}

func loadIGFixture(t testing.TB, relPath string) fixture {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "testdata", "fixtures", "instagram", filepath.FromSlash(relPath)))
	if err != nil {
		t.Fatalf("read IG fixture %s: %v", relPath, err)
	}
	var env struct {
		Status float64        `json:"_status"`
		Body   map[string]any `json:"body"`
	}
	if err := json.Unmarshal(b, &env); err != nil {
		t.Fatalf("parse IG fixture %s: %v", relPath, err)
	}
	return fixture{Status: int(env.Status), Body: env.Body}
}

func assertKeySetEqual(t testing.TB, label string, got, want map[string]any) {
	t.Helper()
	gk := sortedKeys(got)
	wk := sortedKeys(want)
	if !reflect.DeepEqual(gk, wk) {
		t.Errorf("%s: keys = %v, want %v", label, gk, wk)
	}
}

func assertIGErrorMatch(t testing.TB, label string, r reply, fx fixture) {
	t.Helper()
	if r.status != fx.Status {
		t.Errorf("%s: HTTP %d, want %d (body: %s)", label, r.status, fx.Status, r.body)
	}
	gotBody := r.json(t)
	assertKeySetEqual(t, label, gotBody, fx.Body)
	gotErr, _ := gotBody["error"].(map[string]any)
	wantErr, _ := fx.Body["error"].(map[string]any)
	assertKeySetEqual(t, label+".error", gotErr, wantErr)
	if gotErr["code"] != wantErr["code"] {
		t.Errorf("%s: error.code = %v, want %v", label, gotErr["code"], wantErr["code"])
	}
	if gotErr["error_subcode"] != wantErr["error_subcode"] {
		t.Errorf("%s: error.error_subcode = %v, want %v", label, gotErr["error_subcode"], wantErr["error_subcode"])
	}
}

func igCreateImage(t testing.TB, a *api, acct, tok, imgURL, caption string) string {
	t.Helper()
	q := url.Values{"image_url": {imgURL}}
	if caption != "" {
		q.Set("caption", caption)
	}
	return idOf(t, a.do("POST", "/"+acct+"/media", q, tok))
}

func igPublish(t testing.TB, a *api, acct, tok, creationID string) reply {
	t.Helper()
	return a.do("POST", "/"+acct+"/media_publish", url.Values{"creation_id": {creationID}}, tok)
}

func igContainerStatus(t testing.TB, a *api, tok, cid string) (statusCode, statusText string, r reply) {
	t.Helper()
	r = a.do("GET", "/"+cid, url.Values{"fields": {"id,status_code,status"}}, tok)
	if r.status != http.StatusOK {
		t.Fatalf("GET /%s: HTTP %d: %s", cid, r.status, r.body)
	}
	m := r.json(t)
	statusCode, _ = m["status_code"].(string)
	statusText, _ = m["status"].(string)
	return statusCode, statusText, r
}

func igQuota(t testing.TB, a *api, acct, tok string) (usage, total, duration float64, r reply) {
	t.Helper()
	r = a.do("GET", "/"+acct+"/content_publishing_limit", url.Values{"fields": {"config,quota_usage"}}, tok)
	if r.status != http.StatusOK {
		t.Fatalf("GET /%s/content_publishing_limit: HTTP %d: %s", acct, r.status, r.body)
	}
	data, _ := r.json(t)["data"].([]any)
	if len(data) != 1 {
		t.Fatalf("content_publishing_limit data len = %d, want 1", len(data))
	}
	row, _ := data[0].(map[string]any)
	usage, _ = row["quota_usage"].(float64)
	cfg, _ := row["config"].(map[string]any)
	total, _ = cfg["quota_total"].(float64)
	duration, _ = cfg["quota_duration"].(float64)
	return usage, total, duration, r
}

// T-16-02-1
// FR-110 AC1
func TestBehavior_IG_UnifiedAssignedAccounts(t *testing.T) {
	f := metafake.New(t)
	f.Seed("ig-unified-one")
	fx := loadIGFixture(t, "unified/assigned_instagram_accounts.json")
	a := igRTFacebook(t, f)

	r := a.do("GET", "/me/assigned_instagram_accounts", nil, metafake.IGUnifiedToken)
	if r.status != fx.Status {
		t.Fatalf("GET /me/assigned_instagram_accounts: HTTP %d, want %d: %s", r.status, fx.Status, r.body)
	}
	body := r.json(t)
	assertKeySetEqual(t, "assigned_instagram_accounts", body, fx.Body)
	data, _ := body["data"].([]any)
	if len(data) != 1 {
		t.Fatalf("assigned_instagram_accounts data len = %d, want 1", len(data))
	}
	row, _ := data[0].(map[string]any)
	fxRow := fx.Body["data"].([]any)[0].(map[string]any)
	assertKeySetEqual(t, "assigned_instagram_accounts.data[0]", row, fxRow)
	if row["id"] != metafake.IGUnifiedAccountID {
		t.Errorf("assigned account id = %v, want %s", row["id"], metafake.IGUnifiedAccountID)
	}

	// Verify debug_token matches unified/debug_token_suat.json shape.
	dbgFx := loadIGFixture(t, "unified/debug_token_suat.json")
	dbg := a.do("GET", "/debug_token", url.Values{"input_token": {metafake.IGUnifiedToken}}, metafake.IGUnifiedToken)
	if dbg.status != dbgFx.Status {
		t.Fatalf("GET /debug_token: HTTP %d: %s", dbg.status, dbg.body)
	}
	dbgBody := dbg.json(t)
	assertKeySetEqual(t, "debug_token_suat.data", dbgBody["data"].(map[string]any), dbgFx.Body["data"].(map[string]any))
}

// T-16-02-2
// FR-110 AC1
func TestBehavior_IG_FBPageLinkedAccount(t *testing.T) {
	f := metafake.New(t)
	f.Seed("ig-fb-page-one")
	pagesFx := loadIGFixture(t, "fb_login_page/me_accounts_pages.json")
	pageIGFx := loadIGFixture(t, "fb_login_page/page_instagram_business_account.json")
	a := igRTFacebook(t, f)

	rPages := a.do("GET", "/me/accounts", nil, metafake.IGFBPageToken)
	if rPages.status != pagesFx.Status {
		t.Fatalf("GET /me/accounts: HTTP %d: %s", rPages.status, rPages.body)
	}
	pagesBody := rPages.json(t)
	assertKeySetEqual(t, "me_accounts", pagesBody, pagesFx.Body)
	data, _ := pagesBody["data"].([]any)
	if len(data) != 1 {
		t.Fatalf("me/accounts data len = %d, want 1", len(data))
	}
	pageRow, _ := data[0].(map[string]any)
	assertKeySetEqual(t, "me_accounts.data[0]", pageRow, pagesFx.Body["data"].([]any)[0].(map[string]any))
	pageID, _ := pageRow["id"].(string)
	if pageID != metafake.IGFBPageID {
		t.Fatalf("page id = %q, want %q", pageID, metafake.IGFBPageID)
	}

	rLink := a.do("GET", "/"+pageID, url.Values{"fields": {"instagram_business_account"}}, metafake.IGFBPageToken)
	if rLink.status != pageIGFx.Status {
		t.Fatalf("GET /%s: HTTP %d: %s", pageID, rLink.status, rLink.body)
	}
	linkBody := rLink.json(t)
	assertKeySetEqual(t, "page_instagram_business_account", linkBody, pageIGFx.Body)
	iba, _ := linkBody["instagram_business_account"].(map[string]any)
	if iba["id"] != metafake.IGFBPageAccountID {
		t.Errorf("instagram_business_account.id = %v, want %s", iba["id"], metafake.IGFBPageAccountID)
	}
}

// T-16-02-3
// FR-110 AC1
func TestBehavior_IG_ProfileHostRouting(t *testing.T) {
	f := metafake.New(t)
	f.Seed("ig-login-one")
	f.Seed("ig-unified-one")
	f.Seed("ig-fb-page-one")
	wrongHostFx := loadIGFixture(t, "errors/oauth_wrong_host_190.json")

	fb := igRTFacebook(t, f)
	ig := igRTInstagram(t, f)

	cases := []struct {
		name      string
		client    *api
		token     string
		wantOK    bool
		wantHost  string
	}{
		{"ig_login on graph.instagram.com", ig, metafake.IGLoginToken, true, "graph.instagram.com"},
		{"ig_login on graph.facebook.com rejected", fb, metafake.IGLoginToken, false, "graph.facebook.com"},
		{"unified on graph.facebook.com", fb, metafake.IGUnifiedToken, true, "graph.facebook.com"},
		{"unified on graph.instagram.com rejected", ig, metafake.IGUnifiedToken, false, "graph.instagram.com"},
		{"fb_login_page on graph.facebook.com", fb, metafake.IGFBPageToken, true, "graph.facebook.com"},
		{"fb_login_page on graph.instagram.com rejected", ig, metafake.IGFBPageToken, false, "graph.instagram.com"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := tc.client.do("GET", "/me", url.Values{"fields": {"id,username"}}, tc.token)
			if tc.wantOK {
				if r.status != http.StatusOK {
					t.Fatalf("HTTP %d, want 200: %s", r.status, r.body)
				}
			} else {
				assertIGErrorMatch(t, tc.name, r, wrongHostFx)
			}
			calls := f.Inspect().Calls()
			last := calls[len(calls)-1]
			if last.Host != tc.wantHost {
				t.Errorf("Call.Host = %q, want %q", last.Host, tc.wantHost)
			}
			if last.Path != "/v22.0/me" {
				t.Errorf("Call.Path = %q, want /v22.0/me", last.Path)
			}
		})
	}
}

// T-16-02-4
// FR-110 AC3
func TestBehavior_IG_PersonalAccountError10(t *testing.T) {
	f := metafake.New(t)
	f.Seed("ig-personal")
	fx := loadIGFixture(t, "errors/personal_account_error_10.json")
	a := igRTFacebook(t, f)

	r := a.do("GET", "/"+metafake.IGPersonalAccountID, url.Values{"fields": {"id,username,account_type"}}, metafake.IGPersonalToken)
	assertIGErrorMatch(t, "personal account GET /{ig-user-id}", r, fx)
}

// T-16-02-5
// FR-111 AC1
func TestBehavior_IG_MediaPagination(t *testing.T) {
	f := metafake.New(t)
	f.Seed("ig-media-30")
	fx1 := loadIGFixture(t, "media_list_page1.json")
	fx2 := loadIGFixture(t, "media_list_page2.json")
	a := igRTFacebook(t, f)

	r1 := a.do("GET", "/"+metafake.IGUnifiedAccountID+"/media", url.Values{"limit": {"25"}}, metafake.IGUnifiedToken)
	if r1.status != http.StatusOK {
		t.Fatalf("page 1: HTTP %d: %s", r1.status, r1.body)
	}
	b1 := r1.json(t)
	assertKeySetEqual(t, "media_list_page1", b1, fx1.Body)
	d1, _ := b1["data"].([]any)
	if len(d1) != 25 {
		t.Fatalf("page 1 len = %d, want 25", len(d1))
	}
	p1, _ := b1["paging"].(map[string]any)
	if _, hasNext := p1["next"]; !hasNext {
		t.Fatalf("page 1 missing paging.next: %s", r1.body)
	}
	cur1, _ := p1["cursors"].(map[string]any)
	after, _ := cur1["after"].(string)
	if after == "" {
		t.Fatalf("page 1 missing paging.cursors.after: %s", r1.body)
	}

	r2 := a.do("GET", "/"+metafake.IGUnifiedAccountID+"/media", url.Values{"limit": {"25"}, "after": {after}}, metafake.IGUnifiedToken)
	if r2.status != http.StatusOK {
		t.Fatalf("page 2: HTTP %d: %s", r2.status, r2.body)
	}
	b2 := r2.json(t)
	assertKeySetEqual(t, "media_list_page2", b2, fx2.Body)
	d2, _ := b2["data"].([]any)
	if len(d2) != 5 {
		t.Fatalf("page 2 len = %d, want 5", len(d2))
	}
	p2, _ := b2["paging"].(map[string]any)
	if _, hasNext := p2["next"]; hasNext {
		t.Errorf("page 2 unexpectedly has paging.next: %s", r2.body)
	}

	seen := map[string]bool{}
	for _, item := range append(d1, d2...) {
		id, _ := item.(map[string]any)["id"].(string)
		if seen[id] {
			t.Errorf("duplicate media id across pages: %s", id)
		}
		seen[id] = true
	}
	if len(seen) != 30 {
		t.Errorf("unique media count = %d, want 30", len(seen))
	}
}

// T-16-02-6
// FR-112 AC1
func TestBehavior_IG_ContainerLifecycle(t *testing.T) {
	f := metafake.New(t)
	f.Seed("ig-unified-one")
	a := igRTFacebook(t, f)
	acct, tok := metafake.IGUnifiedAccountID, metafake.IGUnifiedToken

	cid := igCreateImage(t, a, acct, tok, "https://cdn.example.com/photo.jpg", "hello ig")

	if st, _, r := igContainerStatus(t, a, tok, cid); st != "IN_PROGRESS" {
		t.Fatalf("status at T+0 = %q, want IN_PROGRESS", st)
	} else {
		assertKeySetEqual(t, "in_progress", r.json(t), loadIGFixture(t, "container_status_in_progress.json").Body)
	}

	f.Clock().Advance(9 * time.Second)
	if st, _, _ := igContainerStatus(t, a, tok, cid); st != "IN_PROGRESS" {
		t.Fatalf("status at T+9s = %q, want IN_PROGRESS", st)
	}

	f.Clock().Advance(1 * time.Second)
	if st, _, r := igContainerStatus(t, a, tok, cid); st != "FINISHED" {
		t.Fatalf("status at T+10s = %q, want FINISHED", st)
	} else {
		assertKeySetEqual(t, "finished", r.json(t), loadIGFixture(t, "container_status_finished.json").Body)
	}

	pub := igPublish(t, a, acct, tok, cid)
	if pub.status != http.StatusOK {
		t.Fatalf("media_publish: HTTP %d: %s", pub.status, pub.body)
	}
	if st, _, r := igContainerStatus(t, a, tok, cid); st != "PUBLISHED" {
		t.Fatalf("status after publish = %q, want PUBLISHED", st)
	} else {
		assertKeySetEqual(t, "published", r.json(t), loadIGFixture(t, "container_status_published.json").Body)
	}

	// Second container: unpublished until T+24h -> EXPIRED.
	cid2 := igCreateImage(t, a, acct, tok, "https://cdn.example.com/photo2.jpg", "expire me")
	f.Clock().Advance(24 * time.Hour)
	if st, _, r := igContainerStatus(t, a, tok, cid2); st != "EXPIRED" {
		t.Fatalf("status at T+24h = %q, want EXPIRED", st)
	} else {
		assertKeySetEqual(t, "expired", r.json(t), loadIGFixture(t, "container_status_expired.json").Body)
	}

	// Reels video container: default 60s processing time.
	reelCID := idOf(t, a.do("POST", "/"+acct+"/media", url.Values{
		"media_type": {"REELS"}, "video_url": {"https://cdn.example.com/clip.mp4"},
	}, tok))
	f.Clock().Advance(10 * time.Second)
	if st, _, _ := igContainerStatus(t, a, tok, reelCID); st != "IN_PROGRESS" {
		t.Fatalf("reel status at T+10s = %q, want IN_PROGRESS", st)
	}
	f.Clock().Advance(50 * time.Second)
	if st, _, _ := igContainerStatus(t, a, tok, reelCID); st != "FINISHED" {
		t.Fatalf("reel status at T+60s = %q, want FINISHED", st)
	}
}

// T-16-02-7
// FR-112 AC2
func TestBehavior_IG_DropAfterCommit(t *testing.T) {
	f := metafake.New(t)
	f.Seed("ig-unified-one")
	f.Faults().Add(metafake.Fault{Kind: metafake.DropAfterCommit, Endpoint: "ig_media_publish", Times: 1})
	a := igRTFacebook(t, f)
	acct, tok := metafake.IGUnifiedAccountID, metafake.IGUnifiedToken

	cid := igCreateImage(t, a, acct, tok, "https://cdn.example.com/photo.jpg", "drop test")
	f.Clock().Advance(10 * time.Second)

	_, err := a.send(context.Background(), "POST", a.base+"/"+acct+"/media_publish", url.Values{"creation_id": {cid}}, tok)
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("publish err = %v, want io.ErrUnexpectedEOF", err)
	}

	media := f.Inspect().IGMedia(acct)
	if len(media) != 1 {
		t.Fatalf("Inspect().IGMedia len = %d, want 1", len(media))
	}
	if media[0].ContainerID != cid {
		t.Errorf("IGMedia[0].ContainerID = %q, want %q", media[0].ContainerID, cid)
	}
	if st, _, _ := igContainerStatus(t, a, tok, cid); st != "PUBLISHED" {
		t.Errorf("container status after DropAfterCommit = %q, want PUBLISHED", st)
	}
}

// T-16-02-8
// FR-112 AC2
func TestBehavior_IG_RepeatCreationID(t *testing.T) {
	f := metafake.New(t)
	f.Seed("ig-unified-one")
	repeatFx := loadIGFixture(t, "media_publish_repeat_same_creation_id.json")
	a := igRTFacebook(t, f)
	acct, tok := metafake.IGUnifiedAccountID, metafake.IGUnifiedToken

	cid := igCreateImage(t, a, acct, tok, "https://cdn.example.com/photo.jpg", "once")
	f.Clock().Advance(10 * time.Second)

	first := igPublish(t, a, acct, tok, cid)
	if first.status != http.StatusOK {
		t.Fatalf("first publish: HTTP %d: %s", first.status, first.body)
	}
	second := igPublish(t, a, acct, tok, cid)
	assertIGErrorMatch(t, "repeat media_publish", second, repeatFx)

	if n := len(f.Inspect().IGMedia(acct)); n != 1 {
		t.Errorf("IGMedia count after repeat publish = %d, want 1", n)
	}
}

// T-16-02-9
// FR-113 AC1
func TestBehavior_IG_ContentPublishingLimit(t *testing.T) {
	t.Run("ig-limit-50", func(t *testing.T) {
		f := metafake.New(t)
		f.Seed("ig-limit-50")
		a := igRTFacebook(t, f)
		acct, tok := metafake.IGUnifiedAccountID, metafake.IGUnifiedToken

		usage, total, dur, r := igQuota(t, a, acct, tok)
		if total != 50 || dur != 86400 || usage != 0 {
			t.Fatalf("initial limit = (usage=%v, total=%v, dur=%v), want (0, 50, 86400)", usage, total, dur)
		}
		assertKeySetEqual(t, "content_publishing_limit", r.json(t), loadIGFixture(t, "content_publishing_limit.json").Body)

		// Publish 1 feed image -> quota_usage = 1.
		imgCID := igCreateImage(t, a, acct, tok, "https://cdn.example.com/1.jpg", "feed 1")
		f.Clock().Advance(10 * time.Second)
		if pub := igPublish(t, a, acct, tok, imgCID); pub.status != http.StatusOK {
			t.Fatalf("publish image: HTTP %d: %s", pub.status, pub.body)
		}
		if u, _, _, _ := igQuota(t, a, acct, tok); u != 1 {
			t.Fatalf("quota_usage after feed image = %v, want 1", u)
		}

		// Publish 1 carousel (2 children + 1 parent) -> +1 unit (quota_usage = 2).
		ch1 := idOf(t, a.do("POST", "/"+acct+"/media", url.Values{
			"image_url": {"https://cdn.example.com/c1.jpg"}, "is_carousel_item": {"true"},
		}, tok))
		ch2 := idOf(t, a.do("POST", "/"+acct+"/media", url.Values{
			"image_url": {"https://cdn.example.com/c2.jpg"}, "is_carousel_item": {"true"},
		}, tok))
		parent := idOf(t, a.do("POST", "/"+acct+"/media", url.Values{
			"media_type": {"CAROUSEL"}, "children": {ch1 + "," + ch2}, "caption": {"carousel"},
		}, tok))
		f.Clock().Advance(10 * time.Second)
		if pub := igPublish(t, a, acct, tok, parent); pub.status != http.StatusOK {
			t.Fatalf("publish carousel: HTTP %d: %s", pub.status, pub.body)
		}
		if u, _, _, _ := igQuota(t, a, acct, tok); u != 2 {
			t.Fatalf("quota_usage after carousel = %v, want 2", u)
		}

		// Publish 1 story -> +1 unit (quota_usage = 3), matching publishing_limit_after_carousel_and_story.json semantics.
		storyCID := idOf(t, a.do("POST", "/"+acct+"/media", url.Values{
			"media_type": {"STORIES"}, "image_url": {"https://cdn.example.com/story.jpg"},
		}, tok))
		f.Clock().Advance(10 * time.Second)
		if pub := igPublish(t, a, acct, tok, storyCID); pub.status != http.StatusOK {
			t.Fatalf("publish story: HTTP %d: %s", pub.status, pub.body)
		}
		u, _, _, rAfter := igQuota(t, a, acct, tok)
		if u != 3 {
			t.Fatalf("quota_usage after story = %v, want 3", u)
		}
		assertKeySetEqual(t, "publishing_limit_after_carousel_and_story", rAfter.json(t), loadIGFixture(t, "publishing_limit_after_carousel_and_story.json").Body)
	})

	t.Run("ig-limit-100", func(t *testing.T) {
		f := metafake.New(t)
		f.Seed("ig-limit-100")
		a := igRTFacebook(t, f)
		usage, total, dur, _ := igQuota(t, a, metafake.IGUnifiedAccountID, metafake.IGUnifiedToken)
		if total != 100 || dur != 86400 || usage != 0 {
			t.Fatalf("ig-limit-100 = (usage=%v, total=%v, dur=%v), want (0, 100, 86400)", usage, total, dur)
		}
	})
}

// T-16-02-10
// FR-112 AC1
func TestBehavior_IG_RejectsPNGAndOversizeCarousel(t *testing.T) {
	pngBytes, err := os.ReadFile(filepath.Join("..", "testdata", "fixtures", "media", "ok_1080x1350.png"))
	if err != nil {
		t.Fatalf("read PNG media fixture: %v", err)
	}
	jpegBytes, err := os.ReadFile(filepath.Join("..", "testdata", "fixtures", "media", "320x320.jpg"))
	if err != nil {
		t.Fatalf("read JPEG media fixture: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/pic.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBytes)
	})
	mux.HandleFunc("/disguised.jpg", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(pngBytes)
	})
	mux.HandleFunc("/ok.jpg", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(jpegBytes)
	})
	mediaSrv := httptest.NewTLSServer(mux)
	t.Cleanup(mediaSrv.Close)

	f := metafake.New(t, metafake.WithMediaClient(mediaSrv.Client()))
	f.Seed("ig-unified-one")
	a := igSrvAPI(t, f)
	acct, tok := metafake.IGUnifiedAccountID, metafake.IGUnifiedToken

	pngFx := loadIGFixture(t, "errors/image_png_rejected.json")
	t.Run("png rejected", func(t *testing.T) {
		r := a.do("POST", "/"+acct+"/media", url.Values{"image_url": {mediaSrv.URL + "/pic.png"}}, tok)
		assertIGErrorMatch(t, "image_png_rejected", r, pngFx)
	})
	t.Run("png bytes disguised as jpeg rejected", func(t *testing.T) {
		r := a.do("POST", "/"+acct+"/media", url.Values{"image_url": {mediaSrv.URL + "/disguised.jpg"}}, tok)
		assertIGErrorMatch(t, "disguised_png_rejected", r, pngFx)
	})

	carouselFx := loadIGFixture(t, "errors/carousel_21_children.json")
	t.Run("carousel 21 children rejected", func(t *testing.T) {
		children := make([]string, 0, 21)
		for i := 0; i < 21; i++ {
			cid := idOf(t, a.do("POST", "/"+acct+"/media", url.Values{
				"image_url":        {mediaSrv.URL + "/ok.jpg"},
				"is_carousel_item": {"true"},
			}, tok))
			children = append(children, cid)
		}
		r := a.do("POST", "/"+acct+"/media", url.Values{
			"media_type": {"CAROUSEL"},
			"children":   {strings.Join(children, ",")},
		}, tok)
		assertIGErrorMatch(t, "carousel_21_children", r, carouselFx)
	})
}

// T-16-02-11
// FR-112 AC1
func TestBehavior_IG_FaultsApply(t *testing.T) {
	endpoints := []string{
		"ig_media_create",
		"ig_container_status",
		"ig_media_publish",
		"ig_publishing_limit",
		"ig_me",
		"ig_media_list",
	}
	faults := []struct {
		name  string
		fault metafake.Fault
	}{
		{"Status5xx", metafake.Fault{Kind: metafake.Status5xx, Times: 1}},
		{"Timeout", metafake.Fault{Kind: metafake.Timeout, Times: 1}},
		{"RateLimit4", metafake.Fault{Kind: metafake.RateLimit, Code: 4, Times: 1}},
		{"TokenExpired", metafake.Fault{Kind: metafake.TokenExpired, Times: 1}},
		{"ContainerStuck", metafake.Fault{Kind: metafake.ContainerStuck, Times: 1}},
		{"ContainerError", metafake.Fault{Kind: metafake.ContainerError, Message: "MEDIA_TOO_LARGE", Times: 1}},
	}

	for _, ep := range endpoints {
		for _, fl := range faults {
			t.Run(ep+"/"+fl.name, func(t *testing.T) {
				f := metafake.New(t)
				f.Seed("ig-unified-one")
				a := igRTFacebook(t, f)
				acct, tok := metafake.IGUnifiedAccountID, metafake.IGUnifiedToken

				// Prepare a ready container when testing ig_container_status or ig_media_publish.
				var readyCID string
				if ep == "ig_container_status" || ep == "ig_media_publish" {
					readyCID = igCreateImage(t, a, acct, tok, "https://cdn.example.com/base.jpg", "prep")
					f.Clock().Advance(10 * time.Second)
				}

				fault := fl.fault
				fault.Endpoint = ep
				f.Faults().Add(fault)

				invoke := func(ctx context.Context) (reply, error) {
					switch ep {
					case "ig_media_create":
						return a.send(ctx, "POST", a.base+"/"+acct+"/media", url.Values{"image_url": {"https://cdn.example.com/a.jpg"}}, tok)
					case "ig_container_status":
						return a.send(ctx, "GET", a.base+"/"+readyCID, url.Values{"fields": {"id,status_code,status"}}, tok)
					case "ig_media_publish":
						return a.send(ctx, "POST", a.base+"/"+acct+"/media_publish", url.Values{"creation_id": {readyCID}}, tok)
					case "ig_publishing_limit":
						return a.send(ctx, "GET", a.base+"/"+acct+"/content_publishing_limit", url.Values{"fields": {"config,quota_usage"}}, tok)
					case "ig_me":
						return a.send(ctx, "GET", a.base+"/me", url.Values{"fields": {"id,username"}}, tok)
					case "ig_media_list":
						return a.send(ctx, "GET", a.base+"/"+acct+"/media", url.Values{"limit": {"10"}}, tok)
					default:
						t.Fatalf("unknown endpoint %s", ep)
						return reply{}, nil
					}
				}

				// 1st call: fault applies.
				ctx1 := context.Background()
				if fl.fault.Kind == metafake.Timeout {
					var cancel context.CancelFunc
					ctx1, cancel = context.WithTimeout(ctx1, 20*time.Millisecond)
					defer cancel()
				}
				r1, err1 := invoke(ctx1)
				switch fl.fault.Kind {
				case metafake.Timeout:
					if !errors.Is(err1, context.DeadlineExceeded) {
						t.Fatalf("1st call err = %v, want context.DeadlineExceeded", err1)
					}
				case metafake.Status5xx:
					if err1 != nil || r1.status < 500 {
						t.Fatalf("1st call = (HTTP %d, err=%v), want 5xx", r1.status, err1)
					}
				case metafake.RateLimit:
					if err1 != nil || r1.status != http.StatusBadRequest || errorField(t, r1, "code") != 4 {
						t.Fatalf("1st call = (HTTP %d, body=%s, err=%v), want 400 code 4", r1.status, r1.body, err1)
					}
				case metafake.TokenExpired:
					if err1 != nil || errorField(t, r1, "code") != 190 {
						t.Fatalf("1st call = (HTTP %d, body=%s, err=%v), want code 190", r1.status, r1.body, err1)
					}
					// Refresh token so the 2nd call succeeds.
					ref := a.send2(t, "GET", a.root+"/refresh_access_token", url.Values{"grant_type": {"ig_refresh_token"}, "access_token": {tok}})
					if ref.status != http.StatusOK {
						t.Fatalf("refresh_access_token: HTTP %d: %s", ref.status, ref.body)
					}
				case metafake.ContainerStuck:
					if err1 != nil {
						t.Fatalf("1st call err = %v", err1)
					}
					if ep == "ig_media_create" {
						stuckCID := idOf(t, r1)
						f.Clock().Advance(time.Hour)
						if st, _, _ := igContainerStatus(t, a, tok, stuckCID); st != "IN_PROGRESS" {
							t.Fatalf("stuck container status = %q, want IN_PROGRESS", st)
						}
					} else if ep == "ig_container_status" {
						if got := r1.json(t)["status_code"]; got != "IN_PROGRESS" {
							t.Fatalf("status_code = %v, want IN_PROGRESS", got)
						}
					} else if r1.status == http.StatusOK {
						t.Fatalf("expected non-200 on %s for ContainerStuck, got 200: %s", ep, r1.body)
					}
				case metafake.ContainerError:
					if err1 != nil {
						t.Fatalf("1st call err = %v", err1)
					}
					if ep == "ig_media_create" {
						errCID := idOf(t, r1)
						st, msg, _ := igContainerStatus(t, a, tok, errCID)
						if st != "ERROR" || msg != "MEDIA_TOO_LARGE" {
							t.Fatalf("error container = (%q, %q), want (ERROR, MEDIA_TOO_LARGE)", st, msg)
						}
					} else if ep == "ig_container_status" {
						m := r1.json(t)
						if m["status_code"] != "ERROR" || m["status"] != "MEDIA_TOO_LARGE" {
							t.Fatalf("container status error = %v, want ERROR/MEDIA_TOO_LARGE", m)
						}
					} else if r1.status == http.StatusOK {
						t.Fatalf("expected non-200 on %s for ContainerError, got 200: %s", ep, r1.body)
					}
				}

				// 2nd call: fault is spent, succeeds with HTTP 200.
				r2, err2 := invoke(context.Background())
				if err2 != nil || r2.status != http.StatusOK {
					t.Fatalf("2nd call after Times:1 fault = (HTTP %d, err=%v, body=%s), want HTTP 200", r2.status, err2, r2.body)
				}
			})
		}
	}
}

// T-16-02-12
// FR-110 AC1
func TestBehavior_IG_FixtureParityAndModes(t *testing.T) {
	// 1. Validate all IG fixtures carry required provenance and zero live-secret patterns.
	livePatterns := []*regexp.Regexp{
		regexp.MustCompile(`^TH[A-Za-z0-9]{20,}`),
		regexp.MustCompile(`^EAA[A-Za-z0-9]{20,}`),
		regexp.MustCompile(`^IG[A-Za-z0-9]{20,}`),
		regexp.MustCompile(`^[0-9a-fA-F]{32}$`),
	}
	var walkStrings func(any, func(string))
	walkStrings = func(v any, fn func(string)) {
		switch x := v.(type) {
		case string:
			fn(x)
		case []any:
			for _, e := range x {
				walkStrings(e, fn)
			}
		case map[string]any:
			for _, e := range x {
				walkStrings(e, fn)
			}
		}
	}
	igRoot := filepath.Join("..", "testdata", "fixtures", "instagram")
	fixtureCount := 0
	err := filepath.WalkDir(igRoot, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".json") {
			return walkErr
		}
		fixtureCount++
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		var raw map[string]any
		if err := json.Unmarshal(b, &raw); err != nil {
			t.Fatalf("parse %s: %v", p, err)
		}
		if raw["_origin"] != "synthesized" && raw["_origin"] != "live" && raw["_origin"] != "docs" && raw["_origin"] != "recorded" {
			t.Errorf("%s: invalid _origin = %v", p, raw["_origin"])
		}
		if red, _ := raw["_redacted"].(bool); !red {
			t.Errorf("%s: _redacted must be true", p)
		}
		walkStrings(raw, func(s string) {
			for _, re := range livePatterns {
				if re.MatchString(s) {
					t.Errorf("%s: value %q matches live-secret pattern", p, s)
				}
			}
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk IG fixtures: %v", err)
	}
	if fixtureCount < 25 {
		t.Fatalf("found only %d IG fixtures, want >= 25", fixtureCount)
	}

	// 2. RoundTripper vs Server mode parity across every IG endpoint + fixture key-set parity.
	jpegBytes, err := os.ReadFile(filepath.Join("..", "testdata", "fixtures", "media", "320x320.jpg"))
	if err != nil {
		t.Fatalf("read JPEG fixture: %v", err)
	}
	mediaSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(jpegBytes)
	}))
	t.Cleanup(mediaSrv.Close)

	fRT := metafake.New(t, metafake.WithMediaClient(mediaSrv.Client()))
	fSrv := metafake.New(t, metafake.WithMediaClient(mediaSrv.Client()))
	for _, f := range []*metafake.Fake{fRT, fSrv} {
		f.Seed("ig-unified-one")
		f.Seed("ig-fb-page-one")
	}
	aRT := igRTFacebook(t, fRT)
	aSrv := igSrvAPI(t, fSrv)

	compare := func(name, method, path string, q url.Values, tok, fxRel string) reply {
		t.Helper()
		rRT := aRT.do(method, path, q, tok)
		rSrv := aSrv.do(method, path, q, tok)
		if rRT.status != rSrv.status {
			t.Fatalf("%s: RT status %d != Server status %d", name, rRT.status, rSrv.status)
		}
		if !bytes.Equal(rRT.body, rSrv.body) {
			t.Errorf("%s: RT body != Server body:\nRT:  %s\nSrv: %s", name, rRT.body, rSrv.body)
		}
		if fxRel != "" {
			fx := loadIGFixture(t, fxRel)
			assertKeySetEqual(t, name, rRT.json(t), fx.Body)
		}
		return rRT
	}

	acct, tok := metafake.IGUnifiedAccountID, metafake.IGUnifiedToken
	compare("ig_me", "GET", "/me", url.Values{"fields": {"id,username"}}, tok, "me_professional.json")
	compare("ig_assigned_accounts", "GET", "/me/assigned_instagram_accounts", nil, tok, "unified/assigned_instagram_accounts.json")
	compare("ig_debug_token", "GET", "/debug_token", url.Values{"input_token": {tok}}, tok, "unified/debug_token_suat.json")
	compare("ig_fb_pages", "GET", "/me/accounts", nil, metafake.IGFBPageToken, "fb_login_page/me_accounts_pages.json")
	compare("ig_page_account", "GET", "/"+metafake.IGFBPageID, url.Values{"fields": {"instagram_business_account"}}, metafake.IGFBPageToken, "fb_login_page/page_instagram_business_account.json")

	rCreate := compare("ig_media_create", "POST", "/"+acct+"/media", url.Values{
		"image_url": {mediaSrv.URL + "/ok.jpg"}, "caption": {"parity"},
	}, tok, "container_create_image.json")
	cid := idOf(t, rCreate)

	compare("ig_container_status_in_progress", "GET", "/"+cid, url.Values{"fields": {"id,status_code,status"}}, tok, "container_status_in_progress.json")
	fRT.Clock().Advance(10 * time.Second)
	fSrv.Clock().Advance(10 * time.Second)
	compare("ig_container_status_finished", "GET", "/"+cid, url.Values{"fields": {"id,status_code,status"}}, tok, "container_status_finished.json")

	rPub := compare("ig_media_publish", "POST", "/"+acct+"/media_publish", url.Values{"creation_id": {cid}}, tok, "media_publish_ok.json")
	mid := idOf(t, rPub)

	compare("ig_container_status_published", "GET", "/"+cid, url.Values{"fields": {"id,status_code,status"}}, tok, "container_status_published.json")
	compare("ig_media_publish_repeat", "POST", "/"+acct+"/media_publish", url.Values{"creation_id": {cid}}, tok, "media_publish_repeat_same_creation_id.json")
	compare("ig_media_get", "GET", "/"+mid, url.Values{"fields": {"id,permalink,media_type,timestamp,caption"}}, tok, "media_get_permalink.json")
	compare("ig_media_list", "GET", "/"+acct+"/media", url.Values{"limit": {"10"}}, tok, "media_list_page2.json")
	compare("ig_publishing_limit", "GET", "/"+acct+"/content_publishing_limit", url.Values{"fields": {"config,quota_usage"}}, tok, "content_publishing_limit.json")
}

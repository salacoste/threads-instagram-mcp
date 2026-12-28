package quota_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

type igAdapterLimitSource struct {
	client instagram.Client
}

func (a igAdapterLimitSource) PublishingLimit(ctx context.Context, _ string) (domain.LimitSnapshot, error) {
	lim, err := a.client.PublishingLimit(ctx)
	if err != nil {
		return domain.LimitSnapshot{}, err
	}
	return domain.LimitSnapshot{
		QuotaUsage:    lim.Used,
		QuotaTotal:    lim.Total,
		QuotaDuration: int(lim.Window.Seconds()),
	}, nil
}

func newMetafakeIGClient(mf *metafake.Fake, clk clock.Clock) instagram.Client {
	prof, _ := instagram.ProfileFor(domain.AuthUnified)
	return instagram.NewClient(instagram.ClientConfig{
		Doer:     &http.Client{Transport: mf.RoundTripper()},
		Profile:  prof,
		Token:    metafake.IGUnifiedToken,
		IGUserID: metafake.IGUnifiedAccountID,
		Clock:    clk,
	})
}

func publishFakeIGPost(t *testing.T, mf *metafake.Fake, clk *testkit.Clock, form url.Values) string {
	t.Helper()
	rt := mf.RoundTripper()
	base := "https://graph.facebook.com/v22.0/" + metafake.IGUnifiedAccountID

	req, err := http.NewRequest(http.MethodPost, base+"/media", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatalf("new media request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+metafake.IGUnifiedToken)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatalf("create media: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var cr struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&cr); err != nil {
		t.Fatalf("decode create media (status %d): %v", resp.StatusCode, err)
	}
	if resp.StatusCode != http.StatusOK || cr.ID == "" {
		t.Fatalf("create media failed: status=%d id=%q", resp.StatusCode, cr.ID)
	}

	if clk != nil {
		clk.Advance(61 * time.Second)
	}
	mf.Clock().Advance(61 * time.Second)

	pubForm := url.Values{"creation_id": {cr.ID}}
	pubReq, err := http.NewRequest(http.MethodPost, base+"/media_publish", strings.NewReader(pubForm.Encode()))
	if err != nil {
		t.Fatalf("new publish request: %v", err)
	}
	pubReq.Header.Set("Authorization", "Bearer "+metafake.IGUnifiedToken)
	pubReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	pubResp, err := rt.RoundTrip(pubReq)
	if err != nil {
		t.Fatalf("publish media: %v", err)
	}
	defer func() { _ = pubResp.Body.Close() }()
	var pr struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(pubResp.Body).Decode(&pr); err != nil {
		t.Fatalf("decode publish media: %v", err)
	}
	if pubResp.StatusCode != http.StatusOK || pr.ID == "" {
		t.Fatalf("publish media failed: status=%d id=%q", pubResp.StatusCode, pr.ID)
	}
	return pr.ID
}

func createFakeIGContainer(t *testing.T, mf *metafake.Fake, form url.Values) string {
	t.Helper()
	rt := mf.RoundTripper()
	base := "https://graph.facebook.com/v22.0/" + metafake.IGUnifiedAccountID
	req, err := http.NewRequest(http.MethodPost, base+"/media", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatalf("new container request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+metafake.IGUnifiedToken)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatalf("create container: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var cr struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&cr); err != nil {
		t.Fatalf("decode container: %v", err)
	}
	if resp.StatusCode != http.StatusOK || cr.ID == "" {
		t.Fatalf("create container failed: status=%d id=%q", resp.StatusCode, cr.ID)
	}
	return cr.ID
}

// T-16-05-4
// FR-113 AC1
func TestFlow_IGGuard_QuotaExceeded(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	ids := testkit.SeqIDGen()
	mf := metafake.New(t)
	mf.Seed("ig-limit-50")

	// Seed 50 published posts in metafake so content_publishing_limit reports quota_usage=50.
	for i := 0; i < 50; i++ {
		publishFakeIGPost(t, mf, clk, url.Values{
			"image_url": {fmt.Sprintf("https://cdn.example.com/p%02d.jpg", i)},
			"caption":   {fmt.Sprintf("post %02d", i)},
		})
	}
	callsBefore := len(mf.Inspect().Calls())

	ledger := quota.NewLedger(db.DB, clk, ids, quota.DefaultLimits)
	guard := quota.NewGuard(db.DB, ledger, igAdapterLimitSource{client: newMetafakeIGClient(mf, clk)}, clk, quota.GuardConfig{})

	beforeRows := ledgerRowCount(t, db)
	_, err := guard.Reserve(ctx, metafake.IGUnifiedAccountID, quota.BucketIGPosts, "op_ig_51")
	e, ok := errs.As(err)
	if !ok {
		t.Fatalf("Reserve(51st) = %v, want *errs.Error", err)
	}
	if e.Code != errs.CodeQuotaExceeded || e.Retryable {
		t.Errorf("error = %+v, want CodeQuotaExceeded retryable=false", e)
	}
	if e.Details["bucket"] != string(quota.BucketIGPosts) {
		t.Errorf("details.bucket = %v, want ig_posts", e.Details["bucket"])
	}
	if e.Details["limit"] != 50 || e.Details["used"] != 50 || e.Details["reserved"] != 0 {
		t.Errorf("details = %+v, want limit=50 used=50 reserved=0", e.Details)
	}
	if e.Details["resets_at"] != nil {
		t.Errorf("details.resets_at = %v, want nil with no local commits", e.Details["resets_at"])
	}
	if afterRows := ledgerRowCount(t, db); afterRows != beforeRows {
		t.Errorf("quota_ledger rows changed from %d to %d on quota_exceeded", beforeRows, afterRows)
	}
	for _, c := range mf.Inspect().Calls()[callsBefore:] {
		if c.Endpoint == "ig_media_create" {
			t.Errorf("unexpected ig_media_create call on quota_exceeded: %+v", c)
		}
	}

	// Verify api_used + local_reserved >= limit blocks Reserve as well (48 API used + 2 local reserved = 50).
	const accCombo = "acc_combo"
	seedIGSnapshot(t, db, accCombo, clk.Now(), 50, 86400, 48)
	if _, err := ledger.Reserve(ctx, accCombo, quota.BucketIGPosts, "op_res_1"); err != nil {
		t.Fatalf("seed reserved 1: %v", err)
	}
	if _, err := ledger.Reserve(ctx, accCombo, quota.BucketIGPosts, "op_res_2"); err != nil {
		t.Fatalf("seed reserved 2: %v", err)
	}
	_, err = guard.Reserve(ctx, accCombo, quota.BucketIGPosts, "op_res_3")
	e2, ok := errs.As(err)
	if !ok || e2.Code != errs.CodeQuotaExceeded {
		t.Fatalf("Reserve(48+2>=50) = %v, want CodeQuotaExceeded", err)
	}
	if e2.Details["used"] != 48 || e2.Details["reserved"] != 2 || e2.Details["limit"] != 50 {
		t.Errorf("combo details = %+v, want used=48 reserved=2 limit=50", e2.Details)
	}
}

// T-16-05-5
// FR-113 AC1
func TestFlow_IGGuard_LimitEndpoint5xx_SnapshotFallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		clk := clock.Real{}
		db := testkit.NewDB(t, store.WithClock(clk))
		ids := testkit.SeqIDGen()
		mf := metafake.New(t)
		mf.Seed("ig-limit-50")

		// Seed 3 published posts in metafake -> quota_usage = 3.
		for i := 0; i < 3; i++ {
			publishFakeIGPost(t, mf, nil, url.Values{
				"image_url": {fmt.Sprintf("https://cdn.example.com/fb%d.jpg", i)},
			})
		}

		ledger := quota.NewLedger(db.DB, clk, ids, quota.DefaultLimits)
		guard := quota.NewGuard(db.DB, ledger, igAdapterLimitSource{client: newMetafakeIGClient(mf, clk)}, clk, quota.GuardConfig{})

		// Initial read populates snapshot at T0 with source="api".
		st, err := guard.IGQuota(ctx, metafake.IGUnifiedAccountID)
		if err != nil {
			t.Fatalf("initial IGQuota: %v", err)
		}
		if st.Source != "api" || st.Limit != 50 || st.Used != 3 || st.Remaining != 47 {
			t.Fatalf("initial IGQuota = %+v, want source=api limit=50 used=3 remaining=47", st)
		}

		// Advance 10 minutes (< 1h): 5xx x3 falls back to snapshot with source="snapshot".
		time.Sleep(10 * time.Minute)
		mf.Faults().Add(metafake.Fault{Kind: metafake.Status5xx, Endpoint: "ig_publishing_limit", Times: 3})
		st10, err := guard.IGQuota(ctx, metafake.IGUnifiedAccountID)
		if err != nil {
			t.Fatalf("IGQuota at 10m on 5xx: %v", err)
		}
		if st10.Source != "snapshot" || st10.Limit != 50 || st10.Used != 3 || st10.Remaining != 47 {
			t.Errorf("IGQuota at 10m = %+v, want source=snapshot limit=50 used=3 remaining=47", st10)
		}

		// Reserve at 10m (> 5m stale) also succeeds via <1h fallback snapshot when API returns 5xx.
		mf.Faults().Add(metafake.Fault{Kind: metafake.Status5xx, Endpoint: "ig_publishing_limit", Times: 3})
		if _, err := guard.Reserve(ctx, metafake.IGUnifiedAccountID, quota.BucketIGPosts, "op_fb_10m"); err != nil {
			t.Fatalf("Reserve at 10m fallback = %v, want nil", err)
		}

		// Advance to 61+ minutes (>= 1h): 5xx x3 rejects with unavailable (retryable: true).
		time.Sleep(51 * time.Minute)
		mf.Faults().Add(metafake.Fault{Kind: metafake.Status5xx, Endpoint: "ig_publishing_limit", Times: 3})
		_, err = guard.IGQuota(ctx, metafake.IGUnifiedAccountID)
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeUnavailable || !e.Retryable {
			t.Fatalf("IGQuota at 61m on 5xx = %v, want CodeUnavailable (retryable=true)", err)
		}

		mf.Faults().Add(metafake.Fault{Kind: metafake.Status5xx, Endpoint: "ig_publishing_limit", Times: 3})
		_, err = guard.Reserve(ctx, metafake.IGUnifiedAccountID, quota.BucketIGPosts, "op_fb_61m")
		eRes, ok := errs.As(err)
		if !ok || eRes.Code != errs.CodeUnavailable || !eRes.Retryable {
			t.Fatalf("Reserve at 61m on 5xx = %v, want CodeUnavailable (retryable=true)", err)
		}
	})
}

// T-16-05-6
// FR-113 AC1
func TestFlow_IGGuard_CarouselAndStoryCounting(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	ids := testkit.SeqIDGen()
	mf := metafake.New(t)
	mf.Seed("ig-limit-50")

	// Cross-check the live fixture rule from publishing_limit_after_carousel_and_story.json.
	rawFx, err := os.ReadFile(filepath.Join("..", "..", "testdata", "fixtures", "instagram", "publishing_limit_after_carousel_and_story.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var env struct {
		Body json.RawMessage `json:"body"`
	}
	if err := json.Unmarshal(rawFx, &env); err != nil {
		t.Fatalf("decode fixture envelope: %v", err)
	}
	fxLim, err := instagram.DecodePublishingLimit(env.Body)
	if err != nil {
		t.Fatalf("DecodePublishingLimit(after_carousel_and_story): %v", err)
	}
	if fxLim.Used != 2 || fxLim.Total != 50 {
		t.Fatalf("fixture limit = %+v, want Total=50 Used=2", fxLim)
	}

	ledger := quota.NewLedger(db.DB, clk, ids, quota.DefaultLimits)
	guard := quota.NewGuard(db.DB, ledger, igAdapterLimitSource{client: newMetafakeIGClient(mf, clk)}, clk, quota.GuardConfig{})

	// Initial quota: 0 used, 50 remaining.
	initSt, err := guard.IGQuota(ctx, metafake.IGUnifiedAccountID)
	if err != nil {
		t.Fatalf("initial IGQuota: %v", err)
	}
	if initSt.Used != 0 || initSt.Remaining != 50 {
		t.Fatalf("initial = %+v, want Used=0 Remaining=50", initSt)
	}

	// 1. Carousel with 10 children counts as 1 unit.
	resCarousel, err := guard.Reserve(ctx, metafake.IGUnifiedAccountID, quota.BucketIGPosts, "op_carousel_10")
	if err != nil {
		t.Fatalf("Reserve(carousel): %v", err)
	}
	firstCommitAt := clk.Now()
	children := make([]string, 0, 10)
	for i := 0; i < 10; i++ {
		childID := createFakeIGContainer(t, mf, url.Values{
			"image_url":        {fmt.Sprintf("https://cdn.example.com/c%02d.jpg", i)},
			"is_carousel_item": {"true"},
		})
		children = append(children, childID)
	}
	publishFakeIGPost(t, mf, clk, url.Values{
		"media_type": {"CAROUSEL"},
		"children":   {strings.Join(children, ",")},
		"caption":    {"10-child carousel"},
	})
	if err := ledger.Commit(ctx, resCarousel); err != nil {
		t.Fatalf("Commit(carousel): %v", err)
	}

	afterCarousel, err := guard.IGQuota(ctx, metafake.IGUnifiedAccountID)
	if err != nil {
		t.Fatalf("IGQuota after carousel: %v", err)
	}
	if afterCarousel.Used != 1 || afterCarousel.Reserved != 0 || afterCarousel.Remaining != 49 {
		t.Errorf("after carousel = %+v, want Used=1 Reserved=0 Remaining=49", afterCarousel)
	}

	// 2. Story counts as 1 unit (matching publishing_limit_after_carousel_and_story.json = 2 total).
	resStory, err := guard.Reserve(ctx, metafake.IGUnifiedAccountID, quota.BucketIGPosts, "op_story")
	if err != nil {
		t.Fatalf("Reserve(story): %v", err)
	}
	publishFakeIGPost(t, mf, clk, url.Values{
		"media_type": {"STORIES"},
		"image_url":  {"https://cdn.example.com/story.jpg"},
	})
	if err := ledger.Commit(ctx, resStory); err != nil {
		t.Fatalf("Commit(story): %v", err)
	}

	afterStory, err := guard.IGQuota(ctx, metafake.IGUnifiedAccountID)
	if err != nil {
		t.Fatalf("IGQuota after story: %v", err)
	}
	if afterStory.Used != fxLim.Used || afterStory.Reserved != 0 || afterStory.Remaining != fxLim.Total-fxLim.Used {
		t.Errorf("after story = %+v, want Used=%d Reserved=0 Remaining=%d", afterStory, fxLim.Used, fxLim.Total-fxLim.Used)
	}
	wantReset := firstCommitAt.Add(fxLim.Window).UTC()
	if !afterStory.ResetsAt.Equal(wantReset) {
		t.Errorf("ResetsAt = %v, want %v", afterStory.ResetsAt, wantReset)
	}
}

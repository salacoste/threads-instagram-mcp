package publish_test

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
	"github.com/salacoste/threads-instagram-mcp/internal/publish"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

// T-07-03-1
// FR-040 AC3
func TestFlow_HappyPath_None(t *testing.T) {
	cases := []struct {
		name   string
		intent domain.PostIntent
	}{
		{
			name: "image",
			intent: domain.PostIntent{
				Text:      "photo post",
				MediaKind: domain.MediaKindImage,
				Media: []domain.MediaRef{
					{URL: "https://media.example.invalid/pic.jpg", Kind: domain.MediaKindImage, AltText: "sunset"},
				},
			},
		},
		{
			name: "video",
			intent: domain.PostIntent{
				Text:      "video post",
				MediaKind: domain.MediaKindVideo,
				Media: []domain.MediaRef{
					{URL: "https://media.example.invalid/clip.mp4", Kind: domain.MediaKindVideo},
				},
			},
		},
		{
			name: "carousel3",
			intent: domain.PostIntent{
				Text:      "carousel of 3",
				MediaKind: domain.MediaKindCarousel,
				Media: []domain.MediaRef{
					{URL: "https://media.example.invalid/1.jpg", Kind: domain.MediaKindImage},
					{URL: "https://media.example.invalid/2.jpg", Kind: domain.MediaKindImage},
					{URL: "https://media.example.invalid/3.mp4", Kind: domain.MediaKindVideo},
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newTestEnv(t, envOpts{})
				_, approval := prepareAndApprove(t, e, tc.intent)

				op, err := e.exec.Execute(context.Background(), approval)
				if err != nil {
					t.Fatalf("Execute(%s): %v", tc.name, err)
				}
				if op.Phase != domain.PUBLISHED {
					t.Fatalf("phase = %s, want PUBLISHED", op.Phase)
				}
				if op.MediaID == "" || op.Permalink == "" {
					t.Errorf("expected non-empty media_id (%q) and permalink (%q)", op.MediaID, op.Permalink)
				}

				posts := e.mf.Inspect().Posts(metafake.OneAccountID)
				if len(posts) != 1 || posts[0].ID != op.MediaID {
					t.Fatalf("inspect.Posts = %+v, want 1 post with ID %q", posts, op.MediaID)
				}

				usage, err := e.ledger.Usage(context.Background(), e.acct.ID, domain.BucketPosts)
				if err != nil {
					t.Fatalf("ledger.Usage: %v", err)
				}
				if usage.Used != 1 {
					t.Errorf("posts ledger used = %d, want 1 committed", usage.Used)
				}

				// Verify ledger row state is committed (not still reserved).
				var state string
				if err := e.db.SQL().QueryRow(`SELECT state FROM quota_ledger WHERE op_id = ?`, op.ID).Scan(&state); err != nil {
					t.Fatalf("query quota_ledger state: %v", err)
				}
				if state != "committed" {
					t.Errorf("quota_ledger.state = %q, want committed", state)
				}
			})
		})
	}
}

type fakeMediaResolver struct {
	items     map[string]media.StagedMedia
	published map[string]time.Time
}

func (f *fakeMediaResolver) Get(_ context.Context, principalID, id string) (media.StagedMedia, error) {
	item, ok := f.items[id]
	if !ok || item.PrincipalID != principalID {
		return media.StagedMedia{}, errs.New(errs.CodeNotFound, "staged media not found")
	}
	return item, nil
}

func (f *fakeMediaResolver) MarkPublished(_ context.Context, id string, at time.Time) error {
	if f.published == nil {
		f.published = map[string]time.Time{}
	}
	f.published[id] = at
	return nil
}

// T-07-03-1b
// FR-050 AC2
func TestFlow_HappyPath_StagedMediaResolvedAndMarkedPublished(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		resolver := &fakeMediaResolver{
			items: map[string]media.StagedMedia{
				"sm_001": {
					ID:          "sm_001",
					PrincipalID: testPrincipal,
					URL:         "https://media.example.invalid/staged.jpg",
					ContentType: "image/jpeg",
					State:       media.StateStaged,
				},
			},
		}
		e := newTestEnv(t, envOpts{media: resolver})
		_, approval := prepareAndApprove(t, e, domain.PostIntent{
			Text:      "from staged",
			MediaKind: domain.MediaKindImage,
			Media:     []domain.MediaRef{{StagedID: "sm_001"}},
		})

		op, err := e.exec.Execute(context.Background(), approval)
		if err != nil {
			t.Fatalf("Execute staged media: %v", err)
		}
		if op.Phase != domain.PUBLISHED {
			t.Fatalf("phase = %s, want PUBLISHED", op.Phase)
		}
		if _, ok := resolver.published["sm_001"]; !ok {
			t.Errorf("expected MarkPublished to be called for sm_001")
		}
	})
}

// T-07-03-2
// FR-041 AC1
func TestFlow_CarouselChildrenFirst_None(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{})
		var createTypes []string
		e.mf.Faults().Add(metafake.Fault{
			Endpoint: "threads_create",
			OnRequest: func(req metafake.Request) {
				mt := req.Form.Get("media_type")
				if req.Form.Get("is_carousel_item") == "true" {
					mt = "CHILD:" + mt
				}
				createTypes = append(createTypes, mt)
			},
		})

		_, approval := prepareAndApprove(t, e, domain.PostIntent{
			Text:      "carousel order check",
			MediaKind: domain.MediaKindCarousel,
			Media: []domain.MediaRef{
				{URL: "https://media.example.invalid/c1.jpg", Kind: domain.MediaKindImage},
				{URL: "https://media.example.invalid/c2.jpg", Kind: domain.MediaKindImage},
				{URL: "https://media.example.invalid/c3.jpg", Kind: domain.MediaKindImage},
			},
		})

		op, err := e.exec.Execute(context.Background(), approval)
		if err != nil {
			t.Fatalf("Execute carousel: %v", err)
		}
		if op.Phase != domain.PUBLISHED {
			t.Fatalf("phase = %s, want PUBLISHED", op.Phase)
		}

		// Expect 3 child creates before the parent CAROUSEL create.
		if len(createTypes) != 4 ||
			createTypes[0] != "CHILD:IMAGE" ||
			createTypes[1] != "CHILD:IMAGE" ||
			createTypes[2] != "CHILD:IMAGE" ||
			createTypes[3] != "CAROUSEL" {
			t.Fatalf("create order = %v, want [CHILD:IMAGE CHILD:IMAGE CHILD:IMAGE CAROUSEL]", createTypes)
		}

		calls := e.mf.Inspect().Calls()
		// Find indices of 3rd child create, parent create, and publish; assert status polls sit in between.
		var createIdxs []int
		publishIdx := -1
		for i, c := range calls {
			if c.Outcome == "error:9007" {
				t.Fatalf("unexpected 9007 container-not-ready error at call %d: %+v", i, c)
			}
			if c.Endpoint == "threads_create" {
				createIdxs = append(createIdxs, i)
			}
			if c.Endpoint == "threads_publish" {
				publishIdx = i
			}
		}
		if len(createIdxs) != 4 || publishIdx < 0 {
			t.Fatalf("expected 4 creates and 1 publish, got creates=%v publish=%d", createIdxs, publishIdx)
		}

		childPolls := 0
		for i := createIdxs[2] + 1; i < createIdxs[3]; i++ {
			if calls[i].Endpoint == "container_status" {
				childPolls++
			}
		}
		if childPolls < 3 {
			t.Errorf("expected at least 3 child container_status polls before parent create, got %d", childPolls)
		}

		parentPolls := 0
		for i := createIdxs[3] + 1; i < publishIdx; i++ {
			if calls[i].Endpoint == "container_status" {
				parentPolls++
			}
		}
		if parentPolls < 1 {
			t.Errorf("expected parent container_status poll before publish, got %d", parentPolls)
		}
	})
}

// T-07-03-3
// FR-041 AC2
func TestFlow_ContainerTimeout_ContainerStuck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{})
		e.mf.Faults().Add(metafake.Fault{
			Kind:     metafake.ContainerStuck,
			Endpoint: "threads_create",
			Times:    1,
		})

		_, approval := prepareAndApprove(t, e, domain.PostIntent{
			Text: "will stick in progress",
		})

		start := e.clk.Now()
		op, err := e.exec.Execute(context.Background(), approval)
		elapsed := e.clk.Now().Sub(start)

		if err == nil {
			t.Fatalf("expected error on stuck container, got nil")
		}
		if op.Phase != domain.FAILED {
			t.Fatalf("phase = %s, want FAILED", op.Phase)
		}
		if elapsed < 5*time.Minute {
			t.Errorf("elapsed virtual time = %v, want >= 5m", elapsed)
		}
		oe, ok := publish.ParseOpError(op)
		if !ok || oe.Code != "container_timeout" {
			t.Fatalf("error_json = %q (parsed %+v), want code=container_timeout", op.ErrorJSON, oe)
		}
		if n := countCalls(e.mf.Inspect().Calls(), "threads_publish"); n != 0 {
			t.Errorf("Publish calls = %d, want 0", n)
		}
		usage, _ := e.ledger.Usage(context.Background(), e.acct.ID, domain.BucketPosts)
		if usage.Used != 0 {
			t.Errorf("posts usage after timeout = %d, want 0 (released)", usage.Used)
		}
	})
}

// T-07-03-4
// FR-041 AC2
func TestFlow_ContainerFailed_ContainerError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{})
		longMsg := "bad media: " + strings.Repeat("x", 350)
		e.mf.Faults().Add(metafake.Fault{
			Kind:     metafake.ContainerError,
			Endpoint: "threads_create",
			Times:    1,
			Message:  longMsg,
		})

		_, approval := prepareAndApprove(t, e, domain.PostIntent{
			Text:      "broken media",
			MediaKind: domain.MediaKindImage,
			Media:     []domain.MediaRef{{URL: "https://media.example.invalid/bad.jpg", Kind: domain.MediaKindImage}},
		})

		op, err := e.exec.Execute(context.Background(), approval)
		if err == nil {
			t.Fatalf("expected error on container ERROR, got nil")
		}
		if op.Phase != domain.FAILED {
			t.Fatalf("phase = %s, want FAILED", op.Phase)
		}
		oe, ok := publish.ParseOpError(op)
		if !ok || oe.Upstream == nil {
			t.Fatalf("expected upstream error in error_json, got %q", op.ErrorJSON)
		}
		if !strings.HasPrefix(oe.Upstream.Message, "[untrusted] ") {
			t.Errorf("upstream.message = %q, want [untrusted] prefix", oe.Upstream.Message)
		}
		afterPrefix := strings.TrimPrefix(oe.Upstream.Message, "[untrusted] ")
		if n := utf8.RuneCountInString(afterPrefix); n > 300 {
			t.Errorf("upstream.message after prefix has %d runes, want <= 300", n)
		}
		usage, _ := e.ledger.Usage(context.Background(), e.acct.ID, domain.BucketPosts)
		if usage.Used != 0 {
			t.Errorf("posts usage after container error = %d, want 0 (released)", usage.Used)
		}
	})
}

// T-07-03-5
// FR-042 AC1
func TestFlow_PublishingPersistedBeforeCall_Timeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{})
		approved, approval := prepareAndApprove(t, e, domain.PostIntent{Text: "check I3"})

		var phaseAtPublish atomic.Value
		e.mf.Faults().Add(metafake.Fault{
			Kind:     metafake.Timeout,
			Endpoint: "threads_publish",
			Times:    1,
			OnRequest: func(_ metafake.Request) {
				cur, err := e.db.Operations().Get(context.Background(), approved.ID)
				if err != nil {
					t.Errorf("Operations.Get during OnRequest: %v", err)
					return
				}
				phaseAtPublish.Store(cur.Phase)
			},
		})

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		op, err := e.exec.Execute(ctx, approval)
		if err != nil {
			t.Fatalf("Execute on publish timeout returned error: %v", err)
		}
		got, _ := phaseAtPublish.Load().(domain.Phase)
		if got != domain.PUBLISHING {
			t.Fatalf("phase persisted in DB when Meta received Publish = %q, want PUBLISHING (I3)", got)
		}
		if op.Phase != domain.OUTCOME_UNKNOWN {
			t.Fatalf("final phase after timeout = %s, want OUTCOME_UNKNOWN", op.Phase)
		}
	})
}

// T-07-03-6
// FR-041 AC2
func TestFlow_CreateRejected_Status400(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		status, body := readThreadFixture(t, "container_create_400")
		var createCalls atomic.Int32
		e := newTestEnv(t, envOpts{
			rtWrap: func(base http.RoundTripper) http.RoundTripper {
				return roundTripFunc(func(req *http.Request) (*http.Response, error) {
					if req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/threads") {
						createCalls.Add(1)
						return jsonHTTPResponse(req, status, body), nil
					}
					return base.RoundTrip(req)
				})
			},
		})

		_, approval := prepareAndApprove(t, e, domain.PostIntent{Text: "rejected 400"})
		op, err := e.exec.Execute(context.Background(), approval)
		if err == nil {
			t.Fatalf("expected error on 400 create, got nil")
		}
		if op.Phase != domain.FAILED {
			t.Fatalf("phase = %s, want FAILED", op.Phase)
		}
		if n := createCalls.Load(); n != 1 {
			t.Errorf("CreateContainer calls = %d, want 1", n)
		}
		usage, _ := e.ledger.Usage(context.Background(), e.acct.ID, domain.BucketPosts)
		if usage.Used != 0 {
			t.Errorf("posts usage after 400 create = %d, want 0 (released)", usage.Used)
		}
	})
}

// T-07-03-7
// FR-041 AC2, NFR-REL-3
func TestFlow_RetryPolicy_Status5xx(t *testing.T) {
	t.Run("create-5xx x1", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newTestEnv(t, envOpts{})
			e.mf.Faults().Add(metafake.Fault{
				Kind:     metafake.Status5xx,
				Endpoint: "threads_create",
				Times:    1,
			})
			_, approval := prepareAndApprove(t, e, domain.PostIntent{Text: "5xx on create"})

			op, err := e.exec.Execute(context.Background(), approval)
			if err == nil {
				t.Fatalf("expected error on create 5xx, got nil")
			}
			if op.Phase != domain.FAILED {
				t.Fatalf("phase = %s, want FAILED", op.Phase)
			}
			if n := countCalls(e.mf.Inspect().Calls(), "threads_create"); n != 1 {
				t.Errorf("CreateContainer calls = %d, want exactly 1 (never retried)", n)
			}
			oe, ok := publish.ParseOpError(op)
			if !ok || !oe.Retryable {
				t.Errorf("error_json = %q (parsed %+v), want retryable=true", op.ErrorJSON, oe)
			}
			usage, _ := e.ledger.Usage(context.Background(), e.acct.ID, domain.BucketPosts)
			if usage.Used != 0 {
				t.Errorf("posts usage after create 5xx = %d, want 0 (released)", usage.Used)
			}
		})
	})

	t.Run("status-5xx x2", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newTestEnv(t, envOpts{})
			e.mf.Faults().Add(metafake.Fault{
				Kind:     metafake.Status5xx,
				Endpoint: "container_status",
				Times:    2,
			})
			_, approval := prepareAndApprove(t, e, domain.PostIntent{Text: "5xx on status"})

			op, err := e.exec.Execute(context.Background(), approval)
			if err != nil {
				t.Fatalf("Execute with status 5xx x2: %v", err)
			}
			if op.Phase != domain.PUBLISHED {
				t.Fatalf("phase = %s, want PUBLISHED", op.Phase)
			}
		})
	})
}

// T-07-03-8
// FR-035 AC1
func TestFlow_DigestMismatch_None(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{})
		approved, approval := prepareAndApprove(t, e, domain.PostIntent{Text: "digest A"})

		// Mutate stored payload_digest to simulate digest B vs approval for digest A.
		if _, err := e.db.SQL().Exec(`UPDATE operations SET payload_digest = ? WHERE id = ?`, "deadbeef_digest_b", approved.ID); err != nil {
			t.Fatalf("update digest: %v", err)
		}

		_, err := e.exec.Execute(context.Background(), approval)
		de, ok := errs.As(err)
		if !ok || de.Code != errs.CodeConfirmationMismatch {
			t.Fatalf("Execute err = %v, want confirmation_mismatch", err)
		}
		if n := len(e.mf.Inspect().Calls()); n != 0 {
			t.Errorf("Meta calls = %d, want 0 on digest mismatch", n)
		}

		// Also verify wrong principal produces confirmation_mismatch with 0 Meta calls.
		op2, approval2 := prepareAndApprove(t, e, domain.PostIntent{Text: "principal check"})
		if _, err := e.db.SQL().Exec(`UPDATE operations SET principal_id = ? WHERE id = ?`, "pr_other", op2.ID); err != nil {
			t.Fatalf("update principal: %v", err)
		}
		_, err2 := e.exec.Execute(context.Background(), approval2)
		de2, ok2 := errs.As(err2)
		if !ok2 || de2.Code != errs.CodeConfirmationMismatch {
			t.Fatalf("Execute wrong principal err = %v, want confirmation_mismatch", err2)
		}
		if n := len(e.mf.Inspect().Calls()); n != 0 {
			t.Errorf("Meta calls = %d, want 0 on principal mismatch", n)
		}

		// Also verify Guard.ObserveUpstream marks bucket exhausted when Meta returns rate limit (I4).
		e.mf.Faults().Add(metafake.Fault{
			Kind:     metafake.RateLimit,
			Endpoint: "threads_create",
			Times:    1,
			Code:     4,
		})
		_, approval3 := prepareAndApprove(t, e, domain.PostIntent{Text: "rate limited"})
		op3, err3 := e.exec.Execute(context.Background(), approval3)
		if err3 == nil || op3.Phase != domain.FAILED {
			t.Fatalf("rate-limited execute: phase=%s err=%v, want FAILED", op3.Phase, err3)
		}
		snap, hasSnap, snapErr := e.guard.Snapshot(context.Background(), e.acct.ID, domain.BucketPosts)
		if snapErr != nil || !hasSnap || snap.ExhaustedUntil.IsZero() {
			t.Errorf("expected Guard.ObserveUpstream to persist exhausted snapshot, got hasSnap=%v snap=%+v err=%v", hasSnap, snap, snapErr)
		}
	})
}

// STORY-24-02: Safe container-create retry on transient subcode 2207032 (5s backoff, max 3 attempts).
func TestFlow_ContainerCreate_2207032_RetriesUpTo3AndSucceeds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var createAttempts atomic.Int32
		body2207032 := []byte(`{"error":{"message":"Transient container error","type":"OAuthException","code":9007,"error_subcode":2207032,"fbtrace_id":"T_2207032"}}`)
		e := newTestEnv(t, envOpts{
			rtWrap: func(base http.RoundTripper) http.RoundTripper {
				return roundTripFunc(func(req *http.Request) (*http.Response, error) {
					if req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/threads") {
						if createAttempts.Add(1) <= 2 {
							return jsonHTTPResponse(req, http.StatusBadRequest, body2207032), nil
						}
					}
					return base.RoundTrip(req)
				})
			},
		})

		_, approval := prepareAndApprove(t, e, domain.PostIntent{Text: "retry container 2207032"})
		op, err := e.exec.Execute(context.Background(), approval)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if op.Phase != domain.PUBLISHED {
			t.Fatalf("phase = %s, want PUBLISHED", op.Phase)
		}
		if got := createAttempts.Load(); got != 3 {
			t.Errorf("create attempts = %d, want 3", got)
		}
		if n := countCalls(e.mf.Inspect().Calls(), "threads_publish"); n != 1 {
			t.Errorf("threads_publish calls = %d, want 1", n)
		}
	})
}

// STORY-24-02: Post-publish permalink lookup failure succeeds as PUBLISHED with empty permalink and warning.
func TestFlow_PermalinkLookupFailure_SucceedsAsPublishedWithWarning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{
			rtWrap: func(base http.RoundTripper) http.RoundTripper {
				return roundTripFunc(func(req *http.Request) (*http.Response, error) {
					if req.Method == http.MethodGet && strings.Contains(req.URL.Query().Get("fields"), "permalink") {
						return jsonHTTPResponse(req, http.StatusInternalServerError, []byte(`{"error":{"message":"Internal error","code":2}}`)), nil
					}
					return base.RoundTrip(req)
				})
			},
		})

		_, approval := prepareAndApprove(t, e, domain.PostIntent{Text: "permalink 500 fallback"})
		op, err := e.exec.Execute(context.Background(), approval)
		if err != nil {
			t.Fatalf("Execute: unexpected error on permalink failure: %v", err)
		}
		if op.Phase != domain.PUBLISHED {
			t.Fatalf("phase = %s, want PUBLISHED", op.Phase)
		}
		if op.MediaID == "" {
			t.Errorf("expected non-empty MediaID")
		}
		if op.Permalink != "" {
			t.Errorf("Permalink = %q, want empty string on lookup failure", op.Permalink)
		}

		// Verify PUBLISHED transition event recorded the non-fatal warning reason.
		var detailJSON string
		if err := e.db.SQL().QueryRow(`SELECT detail_json FROM operation_events WHERE op_id = ? AND to_phase = 'PUBLISHED' ORDER BY id DESC LIMIT 1`, op.ID).Scan(&detailJSON); err != nil {
			t.Fatalf("query operation_events: %v", err)
		}
		assertContains(t, detailJSON, "permalink_fetch_failed")
	})
}

// STORY-21-03: Carousel emits is_ai_generated, crossreshare_to_ig*, and allowlisted_country_codes
// exclusively on the parent CAROUSEL container, never on carousel child containers.
func TestFlow_CarouselAILabelAndWave7BFlags_ParentOnly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{})
		type recordedCreate struct {
			isItem     bool
			mediaType  string
			aiGen      string
			aiMade     string
			crossIG    string
			crossDark  string
			countries  string
		}
		var creates []recordedCreate
		e.mf.Faults().Add(metafake.Fault{
			Endpoint: "threads_create",
			OnRequest: func(req metafake.Request) {
				creates = append(creates, recordedCreate{
					isItem:    req.Form.Get("is_carousel_item") == "true",
					mediaType: req.Form.Get("media_type"),
					aiGen:     req.Form.Get("is_ai_generated"),
					aiMade:    req.Form.Get("is_made_with_ai"),
					crossIG:   req.Form.Get("crossreshare_to_ig"),
					crossDark: req.Form.Get("crossreshare_to_ig_dark_mode"),
					countries: req.Form.Get("allowlisted_country_codes"),
				})
			},
		})

		_, approval := prepareAndApprove(t, e, domain.PostIntent{
			Text:                     "carousel with AI + crossreshare + geo",
			MediaKind:                domain.MediaKindCarousel,
			IsMadeWithAI:             true,
			CrossreshareToIG:         true,
			CrossreshareToIGDarkMode: true,
			AllowlistedCountryCodes:  []string{"US", "CA"},
			Media: []domain.MediaRef{
				{URL: "https://media.example.invalid/a.jpg", Kind: domain.MediaKindImage},
				{URL: "https://media.example.invalid/b.jpg", Kind: domain.MediaKindImage},
			},
		})

		op, err := e.exec.Execute(context.Background(), approval)
		if err != nil {
			t.Fatalf("Execute carousel: %v", err)
		}
		if op.Phase != domain.PUBLISHED {
			t.Fatalf("phase = %s, want PUBLISHED", op.Phase)
		}
		if len(creates) != 3 {
			t.Fatalf("expected 3 threads_create calls (2 children + 1 parent), got %d", len(creates))
		}

		for i := 0; i < 2; i++ {
			c := creates[i]
			if !c.isItem {
				t.Errorf("create[%d]: expected is_carousel_item=true", i)
			}
			if c.aiGen != "" || c.aiMade != "" {
				t.Errorf("create[%d] child must not emit AI label, got is_ai_generated=%q is_made_with_ai=%q", i, c.aiGen, c.aiMade)
			}
			if c.crossIG != "" || c.crossDark != "" || c.countries != "" {
				t.Errorf("create[%d] child must not emit crossreshare/geo flags, got %+v", i, c)
			}
		}

		parent := creates[2]
		if parent.isItem || parent.mediaType != "CAROUSEL" {
			t.Errorf("parent create = %+v, want CAROUSEL non-item", parent)
		}
		if parent.aiGen != "true" {
			t.Errorf("parent is_ai_generated = %q, want true", parent.aiGen)
		}
		if parent.crossIG != "true" || parent.crossDark != "true" {
			t.Errorf("parent crossreshare flags = %q/%q, want true/true", parent.crossIG, parent.crossDark)
		}
		if parent.countries != `["US","CA"]` {
			t.Errorf("parent allowlisted_country_codes = %q, want [\"US\",\"CA\"]", parent.countries)
		}
	})
}

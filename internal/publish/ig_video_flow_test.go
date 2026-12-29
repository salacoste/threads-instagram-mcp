package publish_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/publish"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

// T-16-07-3
// FR-112 AC1
func TestFlow_IGPublishReel_HappyPath(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newIGTestEnv(t, igEnvOpts{seed: "ig-unified-one"})

		var createForm url.Values
		e.mf.Faults().Add(metafake.Fault{
			Endpoint: "ig_media_create",
			OnRequest: func(req metafake.Request) {
				createForm = req.Form
			},
		})

		shareTrue := true
		_, approval := prepareAndApproveIG(t, e, domain.IGPostIntent{
			IGKind:      domain.IGKindReel,
			Caption:     "sunset reel",
			ShareToFeed: &shareTrue,
			Cover:       &domain.MediaRef{URL: "https://media.example.invalid/cover.jpg", Kind: domain.MediaKindImage},
			Items:       []domain.MediaRef{{URL: "https://media.example.invalid/reel.mp4", Kind: domain.MediaKindVideo}},
		})

		start := time.Now()
		op, err := e.exec.Execute(context.Background(), approval)
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("Execute(reel): %v", err)
		}
		if op.Phase != domain.PUBLISHED {
			t.Fatalf("phase = %s, want PUBLISHED", op.Phase)
		}
		if op.MediaID == "" || !strings.Contains(op.Permalink, "/reel/") {
			t.Errorf("unexpected media_id (%q) / permalink (%q)", op.MediaID, op.Permalink)
		}
		// Seeded video processing is 60s virtual time; video polling starts at 5s and doubles.
		if elapsed < 60*time.Second {
			t.Errorf("elapsed virtual time = %v, want >= 60s", elapsed)
		}

		calls := e.mf.Inspect().Calls()
		if createForm == nil {
			t.Fatalf("no ig_media_create call recorded")
		}
		if got := createForm.Get("media_type"); got != "REELS" {
			t.Errorf("media_type = %q, want REELS", got)
		}
		if got := createForm.Get("share_to_feed"); got != "true" {
			t.Errorf("share_to_feed = %q, want true", got)
		}
		if got := createForm.Get("video_url"); got != "https://media.example.invalid/reel.mp4" {
			t.Errorf("video_url = %q, want reel.mp4", got)
		}
		if got := createForm.Get("cover_url"); got != "https://media.example.invalid/cover.jpg" {
			t.Errorf("cover_url = %q, want cover.jpg", got)
		}
		if got := createForm.Get("caption"); got != "sunset reel" {
			t.Errorf("caption = %q, want sunset reel", got)
		}

		if n := countCalls(calls, "ig_container_status"); n < 2 {
			t.Errorf("ig_container_status calls = %d, want >= 2 (IN_PROGRESS then FINISHED)", n)
		}
		if n := countCalls(calls, "ig_media_publish"); n != 1 {
			t.Errorf("ig_media_publish calls = %d, want 1", n)
		}

		mediaList := e.mf.Inspect().IGMedia(metafake.IGUnifiedAccountID)
		if len(mediaList) != 1 || mediaList[0].ID != op.MediaID || mediaList[0].MediaProductType != "REELS" {
			t.Fatalf("Inspect().IGMedia = %+v, want 1 REELS item with ID %q", mediaList, op.MediaID)
		}
		if st := queryQuotaState(t, e.db, op.ID); st != "committed" {
			t.Errorf("ig_posts quota state = %q, want committed", st)
		}
	})
}

// T-16-07-4
// FR-112 AC1
func TestFlow_IGPublishVideo_MapsToReelsShareToFeed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newIGTestEnv(t, igEnvOpts{seed: "ig-unified-one"})

		var createForm url.Values
		e.mf.Faults().Add(metafake.Fault{
			Endpoint: "ig_media_create",
			OnRequest: func(req metafake.Request) {
				createForm = req.Form
			},
		})

		// Even if ShareToFeed is false/nil in intent, kind=video always maps to REELS + share_to_feed=true.
		shareFalse := false
		_, approval := prepareAndApproveIG(t, e, domain.IGPostIntent{
			IGKind:      domain.IGKindVideo,
			Caption:     "feed video clip",
			ShareToFeed: &shareFalse,
			Items:       []domain.MediaRef{{URL: "https://media.example.invalid/feed_clip.mp4", Kind: domain.MediaKindVideo}},
		})

		op, err := e.exec.Execute(context.Background(), approval)
		if err != nil {
			t.Fatalf("Execute(video): %v", err)
		}
		if op.Phase != domain.PUBLISHED {
			t.Fatalf("phase = %s, want PUBLISHED", op.Phase)
		}

		if createForm == nil {
			t.Fatalf("no ig_media_create call recorded")
		}
		if got := createForm.Get("media_type"); got != "REELS" {
			t.Errorf("media_type = %q, want REELS", got)
		}
		if got := createForm.Get("share_to_feed"); got != "true" {
			t.Errorf("share_to_feed = %q, want true", got)
		}
		if got := createForm.Get("video_url"); got != "https://media.example.invalid/feed_clip.mp4" {
			t.Errorf("video_url = %q, want feed_clip.mp4", got)
		}
		if got := createForm.Get("caption"); got != "feed video clip" {
			t.Errorf("caption = %q, want feed video clip", got)
		}
		if st := queryQuotaState(t, e.db, op.ID); st != "committed" {
			t.Errorf("ig_posts quota state = %q, want committed", st)
		}
	})
}

// T-16-07-5
// FR-112 AC1
func TestFlow_IGPublishStory_ImageAndVideo(t *testing.T) {
	t.Run("image", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newIGTestEnv(t, igEnvOpts{seed: "ig-unified-one"})

			var createForm url.Values
			e.mf.Faults().Add(metafake.Fault{
				Endpoint: "ig_media_create",
				OnRequest: func(req metafake.Request) {
					createForm = req.Form
				},
			})

			_, approval := prepareAndApproveIG(t, e, domain.IGPostIntent{
				IGKind: domain.IGKindStory,
				Items:  []domain.MediaRef{{URL: "https://media.example.invalid/story.jpg", Kind: domain.MediaKindImage}},
			})

			op, err := e.exec.Execute(context.Background(), approval)
			if err != nil {
				t.Fatalf("Execute(story image): %v", err)
			}
			if op.Phase != domain.PUBLISHED {
				t.Fatalf("phase = %s, want PUBLISHED", op.Phase)
			}
			if !strings.Contains(op.Permalink, "/stories/") {
				t.Errorf("permalink = %q, want /stories/", op.Permalink)
			}

			if createForm == nil {
				t.Fatalf("no ig_media_create call recorded")
			}
			if got := createForm.Get("media_type"); got != "STORIES" {
				t.Errorf("media_type = %q, want STORIES", got)
			}
			if got := createForm.Get("image_url"); got != "https://media.example.invalid/story.jpg" {
				t.Errorf("image_url = %q, want story.jpg", got)
			}
			if got := createForm.Get("video_url"); got != "" {
				t.Errorf("video_url = %q, want empty", got)
			}
			if got := createForm.Get("caption"); got != "" {
				t.Errorf("caption = %q, want empty", got)
			}
		})
	})

	t.Run("video", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newIGTestEnv(t, igEnvOpts{seed: "ig-unified-one"})

			var createForm url.Values
			e.mf.Faults().Add(metafake.Fault{
				Endpoint: "ig_media_create",
				OnRequest: func(req metafake.Request) {
					createForm = req.Form
				},
			})

			_, approval := prepareAndApproveIG(t, e, domain.IGPostIntent{
				IGKind: domain.IGKindStory,
				Items:  []domain.MediaRef{{URL: "https://media.example.invalid/story.mp4", Kind: domain.MediaKindVideo}},
			})

			start := time.Now()
			op, err := e.exec.Execute(context.Background(), approval)
			elapsed := time.Since(start)
			if err != nil {
				t.Fatalf("Execute(story video): %v", err)
			}
			if op.Phase != domain.PUBLISHED {
				t.Fatalf("phase = %s, want PUBLISHED", op.Phase)
			}
			if elapsed < 60*time.Second {
				t.Errorf("elapsed = %v, want >= 60s for video story", elapsed)
			}
			if !strings.Contains(op.Permalink, "/stories/") {
				t.Errorf("permalink = %q, want /stories/", op.Permalink)
			}

			if createForm == nil {
				t.Fatalf("no ig_media_create call recorded")
			}
			if got := createForm.Get("media_type"); got != "STORIES" {
				t.Errorf("media_type = %q, want STORIES", got)
			}
			if got := createForm.Get("video_url"); got != "https://media.example.invalid/story.mp4" {
				t.Errorf("video_url = %q, want story.mp4", got)
			}
			if got := createForm.Get("image_url"); got != "" {
				t.Errorf("image_url = %q, want empty", got)
			}
			if got := createForm.Get("caption"); got != "" {
				t.Errorf("caption = %q, want empty", got)
			}
		})
	})
}

// T-16-07-6
// FR-112 AC1
func TestFlow_IGPublishCarousel_MixedVideoChildren(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newIGTestEnv(t, igEnvOpts{seed: "ig-unified-one"})

		type childReq struct {
			mediaType string
			imageURL  string
			videoURL  string
		}
		var (
			childReqs      []childReq
			parentChildren []string
		)
		e.mf.Faults().Add(metafake.Fault{
			Endpoint: "ig_media_create",
			OnRequest: func(req metafake.Request) {
				if req.Form.Get("is_carousel_item") == "true" {
					childReqs = append(childReqs, childReq{
						mediaType: req.Form.Get("media_type"),
						imageURL:  req.Form.Get("image_url"),
						videoURL:  req.Form.Get("video_url"),
					})
				} else if req.Form.Get("media_type") == "CAROUSEL" {
					parentChildren = strings.Split(req.Form.Get("children"), ",")
				}
			},
		})

		items := []domain.MediaRef{
			{URL: "https://media.example.invalid/c0.jpg", Kind: domain.MediaKindImage},
			{URL: "https://media.example.invalid/c1.mp4", Kind: domain.MediaKindVideo},
			{URL: "https://media.example.invalid/c2.jpg", Kind: domain.MediaKindImage},
			{URL: "https://media.example.invalid/c3.mp4", Kind: domain.MediaKindVideo},
			{URL: "https://media.example.invalid/c4.jpg", Kind: domain.MediaKindImage},
		}

		_, approval := prepareAndApproveIG(t, e, domain.IGPostIntent{
			IGKind:  domain.IGKindCarousel,
			Caption: "3 photos and 2 videos",
			Items:   items,
		})

		op, err := e.exec.Execute(context.Background(), approval)
		if err != nil {
			t.Fatalf("Execute(mixed carousel): %v", err)
		}
		if op.Phase != domain.PUBLISHED {
			t.Fatalf("phase = %s, want PUBLISHED", op.Phase)
		}

		wantChildren := []childReq{
			{mediaType: "IMAGE", imageURL: "https://media.example.invalid/c0.jpg"},
			{mediaType: "VIDEO", videoURL: "https://media.example.invalid/c1.mp4"},
			{mediaType: "IMAGE", imageURL: "https://media.example.invalid/c2.jpg"},
			{mediaType: "VIDEO", videoURL: "https://media.example.invalid/c3.mp4"},
			{mediaType: "IMAGE", imageURL: "https://media.example.invalid/c4.jpg"},
		}
		if !slices.Equal(childReqs, wantChildren) {
			t.Errorf("child requests mismatch:\ngot:  %+v\nwant: %+v", childReqs, wantChildren)
		}

		rec, err := publish.ParseContainerRecord(op)
		if err != nil {
			t.Fatalf("ParseContainerRecord: %v", err)
		}
		if len(rec.ChildIDs) != 5 || !slices.Equal(parentChildren, rec.ChildIDs) {
			t.Errorf("parent children %v != persisted childIDs %v", parentChildren, rec.ChildIDs)
		}

		calls := e.mf.Inspect().Calls()
		if n := countCalls(calls, "ig_media_create"); n != 6 {
			t.Errorf("ig_media_create calls = %d, want 6 (5 children + 1 parent)", n)
		}
		if n := countCalls(calls, "ig_media_publish"); n != 1 {
			t.Errorf("ig_media_publish calls = %d, want 1", n)
		}
		if st := queryQuotaState(t, e.db, op.ID); st != "committed" {
			t.Errorf("ig_posts quota state = %q, want committed", st)
		}
	})
}

// T-16-07-7
// FR-112 AC2
func TestFlow_IGPublishReel_DropAfterCommit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newIGTestEnv(t, igEnvOpts{seed: "ig-unified-one"})
		e.mf.Faults().Add(metafake.Fault{
			Kind:     metafake.DropAfterCommit,
			Endpoint: "ig_media_publish",
			Times:    1,
		})

		_, approval := prepareAndApproveIG(t, e, domain.IGPostIntent{
			IGKind:  domain.IGKindReel,
			Caption: "drop after commit reel",
			Items:   []domain.MediaRef{{URL: "https://media.example.invalid/drop_reel.mp4", Kind: domain.MediaKindVideo}},
		})

		op, err := e.exec.Execute(context.Background(), approval)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if op.Phase != domain.OUTCOME_UNKNOWN {
			t.Fatalf("phase after execute = %s, want OUTCOME_UNKNOWN", op.Phase)
		}
		if st := queryQuotaState(t, e.db, op.ID); st != "reserved" {
			t.Errorf("quota state while OUTCOME_UNKNOWN = %q, want reserved", st)
		}

		reconciled, err := e.rec.ReconcileOne(context.Background(), op.ID)
		if err != nil {
			t.Fatalf("ReconcileOne: %v", err)
		}
		if reconciled.Phase != domain.PUBLISHED {
			t.Fatalf("reconciled phase = %s, want PUBLISHED", reconciled.Phase)
		}

		mediaList := e.mf.Inspect().IGMedia(metafake.IGUnifiedAccountID)
		if len(mediaList) != 1 {
			t.Fatalf("IGMedia count = %d, want 1", len(mediaList))
		}
		if reconciled.MediaID != mediaList[0].ID {
			t.Errorf("reconciled.MediaID = %q, want %q", reconciled.MediaID, mediaList[0].ID)
		}
		if reconciled.Permalink != mediaList[0].Permalink {
			t.Errorf("reconciled.Permalink = %q, want %q", reconciled.Permalink, mediaList[0].Permalink)
		}
		if n := countCalls(e.mf.Inspect().Calls(), "ig_media_publish"); n != 1 {
			t.Errorf("ig_media_publish calls = %d, want 1", n)
		}
		if st := queryQuotaState(t, e.db, op.ID); st != "committed" {
			t.Errorf("quota state after reconcile = %q, want committed", st)
		}
	})
}

// T-16-07-8
// FR-112 AC1
func TestFlow_IGPublishReel_ContainerStuckBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newIGTestEnv(t, igEnvOpts{seed: "ig-unified-one"})
		e.mf.Faults().Add(metafake.Fault{
			Kind:     metafake.ContainerStuck,
			Endpoint: "ig_container_status",
			Times:    0,
		})

		approved, approval := prepareAndApproveIG(t, e, domain.IGPostIntent{
			IGKind:  domain.IGKindReel,
			Caption: "stuck reel",
			Items:   []domain.MediaRef{{URL: "https://media.example.invalid/stuck_reel.mp4", Kind: domain.MediaKindVideo}},
		})

		type execResult struct {
			op  domain.Operation
			err error
		}
		done := make(chan execResult, 1)
		go func() {
			op, err := e.exec.Execute(context.Background(), approval)
			done <- execResult{op: op, err: err}
		}()

		// Advance 14m59s: operation must still be CONTAINER_CREATED (not timed out yet).
		time.Sleep(14*time.Minute + 59*time.Second)
		synctest.Wait()

		mid, err := e.db.Operations().Get(context.Background(), approved.ID)
		if err != nil {
			t.Fatalf("Operations().Get at 14m59s: %v", err)
		}
		if mid.Phase != domain.CONTAINER_CREATED {
			t.Fatalf("phase at 14m59s = %s, want CONTAINER_CREATED", mid.Phase)
		}

		// Advance 2s more (15m01s total): 15-minute video polling budget expires -> FAILED upstream_error.
		time.Sleep(2 * time.Second)
		synctest.Wait()

		res := <-done
		if res.err == nil {
			t.Fatalf("expected upstream_error after 15m budget")
		}
		if res.op.Phase != domain.FAILED {
			t.Fatalf("phase at 15m01s = %s, want FAILED", res.op.Phase)
		}
		de, ok := errs.As(res.err)
		if !ok || de.Code != errs.CodeUpstreamError {
			t.Fatalf("err = %v, want *errs.Error(upstream_error)", res.err)
		}
		if n := countCalls(e.mf.Inspect().Calls(), "ig_media_publish"); n != 0 {
			t.Errorf("ig_media_publish calls = %d, want 0", n)
		}
		if st := queryQuotaState(t, e.db, res.op.ID); st != "released" {
			t.Errorf("quota state = %q, want released", st)
		}
	})
}

func TestFlow_IGPublishReel_TrialParamsAndThumbOffset(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newIGTestEnv(t, igEnvOpts{seed: "ig-unified-one"})

		var createForm url.Values
		e.mf.Faults().Add(metafake.Fault{
			Endpoint: "ig_media_create",
			OnRequest: func(req metafake.Request) {
				createForm = req.Form
			},
		})

		shareTrue := true
		offset := 1500
		_, approval := prepareAndApproveIG(t, e, domain.IGPostIntent{
			IGKind:        domain.IGKindReel,
			Caption:       "trial reel with thumb offset",
			ShareToFeed:   &shareTrue,
			Items:         []domain.MediaRef{{URL: "https://media.example.invalid/trial.mp4", Kind: domain.MediaKindVideo}},
			TrialParams:   &domain.IGTrialParams{GraduationStrategy: "SS_PERFORMANCE"},
			ThumbOffset:   &offset,
			Collaborators: []string{"alice"},
			LocationID:    "777",
			IsAIGenerated: true,
		})

		op, err := e.exec.Execute(context.Background(), approval)
		if err != nil {
			t.Fatalf("Execute(trial reel): %v", err)
		}
		if op.Phase != domain.PUBLISHED {
			t.Fatalf("phase = %s, want PUBLISHED", op.Phase)
		}
		if createForm == nil {
			t.Fatalf("no ig_media_create call recorded")
		}
		if got := createForm.Get("trial_params"); got != `{"graduation_strategy":"SS_PERFORMANCE"}` {
			t.Errorf("trial_params = %q, want {\"graduation_strategy\":\"SS_PERFORMANCE\"}", got)
		}
		if got := createForm.Get("thumb_offset"); got != "1500" {
			t.Errorf("thumb_offset = %q, want 1500", got)
		}
		if got := createForm.Get("cover_url"); got != "" {
			t.Errorf("cover_url = %q, want empty", got)
		}
		if got := createForm.Get("collaborators"); got != `["alice"]` {
			t.Errorf("collaborators = %q, want [\"alice\"]", got)
		}
		if got := createForm.Get("location_id"); got != "777" {
			t.Errorf("location_id = %q, want 777", got)
		}
		if got := createForm.Get("is_ai_generated"); got != "true" {
			t.Errorf("is_ai_generated = %q, want true", got)
		}
	})
}

func testMP4Bytes() []byte {
	return []byte{
		0x00, 0x00, 0x00, 0x18,
		'f', 't', 'y', 'p',
		'i', 's', 'o', 'm',
		0x00, 0x00, 0x02, 0x00,
		'i', 's', 'o', 'm',
		'm', 'p', '4', '1',
		0xDE, 0xAD, 0xBE, 0xEF,
	}
}

// TestFlow_IGPublishReel_DirectLocalRupload verifies STORY-29-04:
// in local/daemon mode (RemoteMode == false), a local MP4 Reel without an external
// HTTPS/S3 video_url creates a container with upload_type=resumable, streams bytes
// directly to the rupload endpoint, polls IN_PROGRESS -> FINISHED, and publishes.
func TestFlow_IGPublishReel_DirectLocalRupload(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var createForm url.Values
		e := newIGTestEnv(t, igEnvOpts{
			seed: "ig-unified-one",
			rtWrap: func(next http.RoundTripper) http.RoundTripper {
				return roundTripperFunc(func(req *http.Request) (*http.Response, error) {
					// Capture the exact wire form sent by CreateResumableContainer; until Gate 8B
					// adds upload_type=resumable support to metafake, forward a placeholder video_url
					// to metafake only after verifying upload_type=resumable and empty video_url.
					if req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/media") {
						bodyBytes, _ := io.ReadAll(req.Body)
						_ = req.Body.Close()
						parsed, _ := url.ParseQuery(string(bodyBytes))
						createForm = parsed
						if parsed.Get("upload_type") == "resumable" && parsed.Get("video_url") == "" {
							fwd := url.Values{}
							for k, v := range parsed {
								fwd[k] = append([]string(nil), v...)
							}
							fwd.Set("video_url", "https://media.example.invalid/resumable-placeholder.mp4")
							encoded := fwd.Encode()
							req = req.Clone(req.Context())
							req.Body = io.NopCloser(strings.NewReader(encoded))
							req.ContentLength = int64(len(encoded))
						} else {
							req = req.Clone(req.Context())
							req.Body = io.NopCloser(bytes.NewReader(bodyBytes))
							req.ContentLength = int64(len(bodyBytes))
						}
					}
					return next.RoundTrip(req)
				})
			},
		})

		mp4Payload := testMP4Bytes()
		localPath := filepath.Join(t.TempDir(), "local_reel.mp4")
		if err := os.WriteFile(localPath, mp4Payload, 0o600); err != nil {
			t.Fatalf("write local mp4: %v", err)
		}

		var (
			ruploadHits        atomic.Int32
			gotRuploadPath     string
			gotRuploadAuth     string
			gotRuploadOffset   string
			gotRuploadFileSize string
			gotRuploadCT       string
			gotRuploadBody     []byte
		)
		ruploadClient := &http.Client{
			Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
				ruploadHits.Add(1)
				gotRuploadPath = r.URL.Path
				gotRuploadAuth = r.Header.Get("Authorization")
				gotRuploadOffset = r.Header.Get("offset")
				gotRuploadFileSize = r.Header.Get("file_size")
				gotRuploadCT = r.Header.Get("Content-Type")
				b, _ := io.ReadAll(r.Body)
				gotRuploadBody = b
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"success":true}`)),
					Request:    r,
				}, nil
			}),
		}

		e.exec.WithRemoteMode(false).WithRuploadClient(instagram.NewRuploadClient(
			instagram.WithRuploadBaseURL("https://rupload.example.invalid"),
			instagram.WithRuploadHTTPClient(ruploadClient),
		))

		_, approval := prepareAndApproveIG(t, e, domain.IGPostIntent{
			IGKind:  domain.IGKindReel,
			Caption: "direct local rupload reel",
			Items:   []domain.MediaRef{{URL: localPath, Kind: domain.MediaKindVideo}},
		})

		op, err := e.exec.Execute(context.Background(), approval)
		if err != nil {
			t.Fatalf("Execute(local rupload reel): %v", err)
		}
		if op.Phase != domain.PUBLISHED {
			t.Fatalf("phase = %s, want PUBLISHED (error=%s)", op.Phase, op.ErrorJSON)
		}
		if createForm == nil {
			t.Fatalf("no ig_media_create call recorded")
		}
		if got := createForm.Get("upload_type"); got != "resumable" {
			t.Errorf("upload_type = %q, want resumable", got)
		}
		if got := createForm.Get("video_url"); got != "" {
			t.Errorf("video_url = %q, want empty for resumable upload", got)
		}
		if got := createForm.Get("media_type"); got != "REELS" {
			t.Errorf("media_type = %q, want REELS", got)
		}
		if ruploadHits.Load() != 1 {
			t.Fatalf("rupload hits = %d, want 1", ruploadHits.Load())
		}
		if !strings.HasPrefix(gotRuploadPath, "/ig-api-upload/") {
			t.Errorf("rupload path = %q, want /ig-api-upload/...", gotRuploadPath)
		}
		if !strings.HasPrefix(gotRuploadAuth, "OAuth ") {
			t.Errorf("rupload Authorization = %q, want OAuth ...", gotRuploadAuth)
		}
		if gotRuploadOffset != "0" {
			t.Errorf("rupload offset = %q, want 0", gotRuploadOffset)
		}
		if gotRuploadFileSize != "28" {
			t.Errorf("rupload file_size = %q, want 28", gotRuploadFileSize)
		}
		if gotRuploadCT != "application/octet-stream" {
			t.Errorf("rupload Content-Type = %q, want application/octet-stream", gotRuploadCT)
		}
		if !bytes.Equal(gotRuploadBody, mp4Payload) {
			t.Errorf("rupload body mismatch: got %x, want %x", gotRuploadBody, mp4Payload)
		}
		if n := countCalls(e.mf.Inspect().Calls(), "ig_media_publish"); n != 1 {
			t.Errorf("ig_media_publish calls = %d, want 1", n)
		}
		if st := queryQuotaState(t, e.db, op.ID); st != "committed" {
			t.Errorf("ig_posts quota state = %q, want committed", st)
		}
	})
}

// TestFlow_IGPublishReel_RemoteModeHardBlock verifies NFR-29-2:
// when RemoteMode == true (--mode=remote), attempting to upload a local file path
// fails immediately with errs.CodeInvalidArgument and makes 0 Meta or rupload calls.
func TestFlow_IGPublishReel_RemoteModeHardBlock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newIGTestEnv(t, igEnvOpts{seed: "ig-unified-one"})

		var ruploadHits atomic.Int32
		ruploadClient := &http.Client{
			Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
				ruploadHits.Add(1)
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"success":true}`)),
					Request:    r,
				}, nil
			}),
		}

		e.exec.WithRemoteMode(true).WithRuploadClient(instagram.NewRuploadClient(
			instagram.WithRuploadBaseURL("https://rupload.example.invalid"),
			instagram.WithRuploadHTTPClient(ruploadClient),
		))

		localPath := filepath.Join(t.TempDir(), "blocked_reel.mp4")
		if err := os.WriteFile(localPath, testMP4Bytes(), 0o600); err != nil {
			t.Fatalf("write local mp4: %v", err)
		}

		_, approval := prepareAndApproveIG(t, e, domain.IGPostIntent{
			IGKind:  domain.IGKindReel,
			Caption: "must be blocked in remote mode",
			Items:   []domain.MediaRef{{URL: localPath, Kind: domain.MediaKindVideo}},
		})

		callsBefore := len(e.mf.Inspect().Calls())
		op, err := e.exec.Execute(context.Background(), approval)
		if err == nil {
			t.Fatalf("expected errs.CodeInvalidArgument in remote mode, got nil")
		}
		de, ok := errs.As(err)
		if !ok || de.Code != errs.CodeInvalidArgument {
			t.Fatalf("err = %v, want *errs.Error(invalid_argument)", err)
		}
		if op.Phase != domain.FAILED {
			t.Fatalf("phase = %s, want FAILED", op.Phase)
		}
		if metaCalls := len(e.mf.Inspect().Calls()) - callsBefore; metaCalls != 0 {
			t.Errorf("Meta API calls in remote mode = %d, want 0", metaCalls)
		}
		if ruploadHits.Load() != 0 {
			t.Errorf("rupload hits in remote mode = %d, want 0", ruploadHits.Load())
		}
	})
}

package webui_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/analytics"
	"github.com/salacoste/threads-instagram-mcp/internal/webui"
)

func TestWebUI_Drafts_SecretRejectionPromoteAndReadOnly(t *testing.T) {
	h := newStudioHarness(t, harnessOpts{mode: "daemon"})
	cookie, csrf := h.daemonLogin()

	// 1. Secret-key payload MUST be rejected with 400.
	badSecret := h.doJSON(http.MethodPost, "http://127.0.0.1:8765/api/v1/drafts", map[string]any{
		"platform": "threads",
		"title":    "Bad draft",
		"payload":  map[string]any{"text": "hi", "access_token": "EAAGsecret123456"},
	}, cookie, csrf, "")
	if badSecret.Code != http.StatusBadRequest {
		t.Fatalf("secret payload status = %d body=%s, want 400", badSecret.Code, badSecret.Body.String())
	}

	// 2. Create a valid Threads draft.
	createRec := h.doJSON(http.MethodPost, "http://127.0.0.1:8765/api/v1/drafts", map[string]any{
		"platform": "threads",
		"account":  "acc_threads",
		"status":   "ready",
		"title":    "Ship Day",
		"payload":  map[string]any{"text": "Embedded Web Studio is live!"},
		"tags":     []string{"launch"},
	}, cookie, csrf, "")
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create draft status = %d body=%s", createRec.Code, createRec.Body.String())
	}
	var created struct {
		Draft struct {
			ID string `json:"id"`
		} `json:"draft"`
		Lint struct {
			OK bool `json:"ok"`
		} `json:"lint"`
	}
	_ = json.Unmarshal(createRec.Body.Bytes(), &created)
	if created.Draft.ID == "" || !created.Lint.OK {
		t.Fatalf("unexpected create draft response: %+v", created)
	}

	// 3. Lint endpoint works.
	lintRec := h.doJSON(http.MethodPost, "http://127.0.0.1:8765/api/v1/drafts/"+created.Draft.ID+"/lint", map[string]any{
		"payload": map[string]any{"text": "TODO replace this placeholder"},
	}, cookie, csrf, "")
	if lintRec.Code != http.StatusOK {
		t.Fatalf("lint status = %d", lintRec.Code)
	}
	var lintOut struct {
		Warnings []struct {
			Code string `json:"code"`
		} `json:"warnings"`
	}
	_ = json.Unmarshal(lintRec.Body.Bytes(), &lintOut)
	if len(lintOut.Warnings) == 0 || lintOut.Warnings[0].Code != "placeholder_detected" {
		t.Fatalf("expected placeholder_detected warning, got %+v", lintOut)
	}

	// 4. Promote creates a PREPARED op and NEVER publishes directly!
	promoRec := h.doJSON(http.MethodPost, "http://127.0.0.1:8765/api/v1/drafts/"+created.Draft.ID+"/promote", map[string]any{}, cookie, csrf, "")
	if promoRec.Code != http.StatusCreated {
		t.Fatalf("promote status = %d body=%s, want 201", promoRec.Code, promoRec.Body.String())
	}
	var promoOut struct {
		OpID          string `json:"op_id"`
		Phase         string `json:"phase"`
		PayloadDigest string `json:"payload_digest"`
	}
	_ = json.Unmarshal(promoRec.Body.Bytes(), &promoOut)
	if promoOut.OpID == "" || promoOut.Phase != "PREPARED" || promoOut.PayloadDigest == "" {
		t.Fatalf("promote must create PREPARED op only, got %+v", promoOut)
	}

	// 5. --readonly mode rejects mutating draft/promote/snapshot endpoints with 403.
	hRO := newStudioHarness(t, harnessOpts{mode: "daemon", readOnly: true})
	roCookie, roCSRF := hRO.daemonLogin()
	roCreate := hRO.doJSON(http.MethodPost, "http://127.0.0.1:8765/api/v1/drafts", map[string]any{
		"platform": "threads",
		"payload":  map[string]any{"text": "blocked"},
	}, roCookie, roCSRF, "")
	if roCreate.Code != http.StatusForbidden {
		t.Fatalf("readonly create draft status = %d, want 403", roCreate.Code)
	}
	roSnap := hRO.doJSON(http.MethodPost, "http://127.0.0.1:8765/api/v1/analytics/snapshot", map[string]any{}, roCookie, roCSRF, "")
	if roSnap.Code != http.StatusForbidden {
		t.Fatalf("readonly analytics snapshot status = %d, want 403", roSnap.Code)
	}
}

func TestWebUI_Analytics_GrowthBestTimeSnapshotAndPDFMediaKit(t *testing.T) {
	fakePDF := []byte("%PDF-1.4\n%fake-media-kit-test\n%%EOF\n")
	h := newStudioHarness(t, harnessOpts{
		mode: "daemon",
		pdfRenderer: webui.PDFMediaKitRendererFunc(func(_ context.Context, kit analytics.MediaKit) ([]byte, error) {
			if kit.TotalFollowers != 1250 {
				t.Errorf("PDFRenderer kit.TotalFollowers = %d, want 1250", kit.TotalFollowers)
			}
			return fakePDF, nil
		}),
	})
	cookie, csrf := h.daemonLogin()
	ctx := context.Background()

	h.seedAccount("local", "acc_ig_1", analytics.PlatformInstagram, "creator_demo")

	// Insert two snapshots across periods.
	if err := h.analyticsSt.Insert(ctx, analytics.Snapshot{
		PrincipalID:    "local",
		AccountID:      "acc_ig_1",
		Platform:       analytics.PlatformInstagram,
		CapturedAt:     h.clk.Now().Add(-35 * 24 * time.Hour),
		FollowersCount: 1000,
		MediaCount:     20,
		PeriodMetrics:  map[string]int{"reach": 5000, "total_interactions": 300},
	}); err != nil {
		t.Fatalf("insert prev snapshot: %v", err)
	}
	if err := h.analyticsSt.Insert(ctx, analytics.Snapshot{
		PrincipalID:    "local",
		AccountID:      "acc_ig_1",
		Platform:       analytics.PlatformInstagram,
		CapturedAt:     h.clk.Now().Add(-2 * time.Hour),
		FollowersCount: 1250,
		MediaCount:     25,
		PeriodMetrics:  map[string]int{"reach": 8000, "total_interactions": 520},
		MediaMetrics: []analytics.MediaMetric{
			{
				ID:           "m_1",
				Platform:     analytics.PlatformInstagram,
				MediaType:    "REELS",
				Caption:      "Top Reel",
				Permalink:    "https://www.instagram.com/reel/abc/",
				Timestamp:    h.clk.Now().Add(-24 * time.Hour),
				Reach:        4000,
				Likes:        300,
				Comments:     40,
			},
		},
	}); err != nil {
		t.Fatalf("insert cur snapshot: %v", err)
	}

	// 1. Growth report.
	gRec := h.doJSON(http.MethodGet, "http://127.0.0.1:8765/api/v1/analytics/growth?days=30", nil, cookie, "", "")
	if gRec.Code != http.StatusOK {
		t.Fatalf("GET growth status = %d body=%s", gRec.Code, gRec.Body.String())
	}
	var gOut struct {
		Report analytics.GrowthReport `json:"report"`
	}
	_ = json.Unmarshal(gRec.Body.Bytes(), &gOut)
	if gOut.Report.FollowersDelta != 250 {
		t.Fatalf("followers_delta = %d, want 250", gOut.Report.FollowersDelta)
	}

	// 2. Best time + 7x24 heatmap.
	btRec := h.doJSON(http.MethodGet, "http://127.0.0.1:8765/api/v1/analytics/best-time?timezone=UTC", nil, cookie, "", "")
	if btRec.Code != http.StatusOK {
		t.Fatalf("GET best-time status = %d body=%s", btRec.Code, btRec.Body.String())
	}
	var btOut struct {
		Report  analytics.BestTimeReport `json:"report"`
		Heatmap [7][24]float64           `json:"heatmap"`
	}
	if err := json.Unmarshal(btRec.Body.Bytes(), &btOut); err != nil {
		t.Fatalf("unmarshal best-time: %v", err)
	}
	if btOut.Report.TotalPostsAnalyzed != 1 {
		t.Fatalf("total_posts_analyzed = %d, want 1", btOut.Report.TotalPostsAnalyzed)
	}

	// 3. PDF Media Kit download streams application/pdf via PDFMediaKitRenderer.
	pdfRec := h.doJSON(http.MethodGet, "http://127.0.0.1:8765/api/v1/analytics/media-kit?format=pdf&creator_name=Demo", nil, cookie, "", "")
	if pdfRec.Code != http.StatusOK {
		t.Fatalf("GET media-kit?format=pdf status = %d body=%s", pdfRec.Code, pdfRec.Body.String())
	}
	if ct := pdfRec.Header().Get("Content-Type"); ct != "application/pdf" {
		t.Fatalf("PDF Content-Type = %q, want application/pdf", ct)
	}
	if !bytes.Equal(pdfRec.Body.Bytes(), fakePDF) {
		t.Fatalf("PDF bytes mismatch")
	}

	// 4. Snapshot enqueue.
	snapRec := h.doJSON(http.MethodPost, "http://127.0.0.1:8765/api/v1/analytics/snapshot", map[string]any{}, cookie, csrf, "")
	if snapRec.Code != http.StatusAccepted {
		t.Fatalf("POST snapshot status = %d body=%s, want 202", snapRec.Code, snapRec.Body.String())
	}
}

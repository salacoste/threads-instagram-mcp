package media

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/netguard"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

func tlsCertPool(srv *httptest.Server) *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	return pool
}

// T-06-05-1
// FR-054 AC1
func TestProber_AnswerTable(t *testing.T) {
	testkit.NoNetwork(t)

	releaseStall := make(chan struct{})

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.Header().Set("Content-Type", "image/jpeg")
			w.Header().Set("Content-Length", "1000")
			w.WriteHeader(http.StatusOK)
		case "/redirect":
			http.Redirect(w, r, "/ok", http.StatusMovedPermanently)
		case "/403":
			w.WriteHeader(http.StatusForbidden)
		case "/wrong_type":
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Content-Length", "1000")
			w.WriteHeader(http.StatusOK)
		case "/too_large":
			w.Header().Set("Content-Type", "image/jpeg")
			w.Header().Set("Content-Length", strconv.Itoa(9<<20))
			w.WriteHeader(http.StatusOK)
		case "/timeout":
			<-releaseStall
		}
	}))
	defer srv.Close()
	defer func() {
		// Unblock and drain active handlers before Close, even if cancellation
		// has not propagated to the server.
		close(releaseStall)
		if err := srv.Config.Shutdown(context.Background()); err != nil {
			t.Errorf("shut down probe server: %v", err)
		}
	}()

	clk := testkit.FixedClock(testkit.T0)
	prober := NewProber(srv.Client().Transport, clk, WithProbeTimeout(80*time.Millisecond))

	cases := []struct {
		name       string
		path       string
		wantOK     bool
		wantReason string
		wantStatus int
	}{
		{"ok", "/ok", true, "ok", 200},
		{"redirect", "/redirect", false, "redirect", 301},
		{"403", "/403", false, "status", 403},
		{"wrong_type", "/wrong_type", false, "content_type", 200},
		{"too_large", "/too_large", false, "size", 200},
		{"timeout", "/timeout", false, "timeout", 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := prober.ProbeExpect(context.Background(), srv.URL+tc.path, Expect{
				ContentType: "image/jpeg",
				Bytes:       1000,
				Target:      TargetThreadsImage,
			})
			if res.OK != tc.wantOK || res.Reason != tc.wantReason {
				t.Fatalf("Probe(%s) = %+v (err=%v), want ok=%v reason=%s", tc.name, res, err, tc.wantOK, tc.wantReason)
			}
			if tc.wantStatus != 0 && res.Status != tc.wantStatus {
				t.Errorf("status = %d, want %d", res.Status, tc.wantStatus)
			}
			if tc.wantOK {
				if err != nil {
					t.Errorf("expected nil error on ok probe, got %v", err)
				}
			} else {
				de, ok := errs.As(err)
				if !ok || de.Code != errs.CodeMediaUnreachable {
					t.Errorf("err = %v, want *errs.Error with CodeMediaUnreachable", err)
				}
			}
		})
	}
}

// T-06-05-2
// FR-054 AC1
func TestProber_HeadNotAllowedFallsBackToRangeGet(t *testing.T) {
	testkit.NoNetwork(t)

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if r.Method == http.MethodGet && r.Header.Get("Range") == "bytes=0-0" {
			w.Header().Set("Content-Type", "image/jpeg")
			w.Header().Set("Content-Range", "bytes 0-0/1000")
			w.Header().Set("Content-Length", "1")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte{0xFF})
			return
		}
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()

	clk := testkit.FixedClock(testkit.T0)
	prober := NewProber(srv.Client().Transport, clk)
	res, err := prober.ProbeExpect(context.Background(), srv.URL+"/obj.jpg", Expect{
		ContentType: "image/jpeg",
		Bytes:       1000,
		Target:      TargetThreadsImage,
	})
	if err != nil || !res.OK || res.Bytes != 1000 {
		t.Fatalf("Probe fallback = (%+v, %v), want ok with Bytes=1000", res, err)
	}
}

// T-06-05-3
// FR-054 AC1
func TestProbeStaged_PersistsProbeStatus(t *testing.T) {
	testkit.NoNetwork(t)

	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	ids := testkit.SeqIDGen()
	mem := NewMemHost("https://mem.media.test", clk)
	prober := NewProber(mem.RoundTripper(), clk)
	stager := NewStager(db.DB, mem, prober, nil, clk, ids)

	fixture := filepath.Join("..", "..", "testdata", "fixtures", "media", "ok_640x480.jpg")
	staged, err := stager.StageFile(context.Background(), "pr_1", fixture, "")
	if err != nil {
		t.Fatalf("StageFile: %v", err)
	}

	clk.Advance(2 * time.Minute)
	res, err := stager.ProbeStaged(context.Background(), staged.ID)
	if err != nil || !res.OK {
		t.Fatalf("ProbeStaged = (%+v, %v)", res, err)
	}

	var raw string
	if err := db.SQL().QueryRowContext(context.Background(),
		`SELECT probe_status FROM staged_media WHERE id = ?`, staged.ID).Scan(&raw); err != nil {
		t.Fatalf("query probe_status: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("probe_status not valid JSON: %v (%s)", err, raw)
	}
	for _, field := range []string{"reason", "status", "at", "via"} {
		if _, ok := doc[field]; !ok {
			t.Errorf("probe_status missing %q: %s", field, raw)
		}
	}
	if doc["reason"] != "ok" || doc["via"] != "direct" {
		t.Errorf("unexpected probe_status: %s", raw)
	}
}

// T-06-05-4
// FR-054 AC1
func TestProber_DoesNotConsumeSelfDownloads(t *testing.T) {
	testkit.NoNetwork(t)

	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	srv := httptest.NewTLSServer(nil)
	defer srv.Close()

	host, err := NewSelfHost(db.DB, clk, srv.URL, SelfHostOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewSelfHost: %v", err)
	}
	srv.Config.Handler = host.Handler()

	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "fixtures", "media", "ok_640x480.jpg"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	u, err := host.Put(context.Background(), "", "image/jpeg", raw, time.Hour)
	if err != nil {
		t.Fatalf("Put: %v", err)
	}

	prober := NewProber(srv.Client().Transport, clk)
	for i := 0; i < 5; i++ {
		res, err := prober.Probe(context.Background(), u, "image/jpeg")
		if err != nil || !res.OK {
			t.Fatalf("Probe[%d] = (%+v, %v), want ok", i, res, err)
		}
	}

	var left int
	if err := db.SQL().QueryRowContext(context.Background(),
		`SELECT downloads_left FROM staged_media WHERE url = ?`, u).Scan(&left); err != nil {
		t.Fatalf("query downloads_left: %v", err)
	}
	if left != 3 {
		t.Fatalf("downloads_left after 5 probes = %d, want 3", left)
	}
}

// T-06-05-8
// FR-054 AC1
func TestProber_ProbeVia(t *testing.T) {
	testkit.NoNetwork(t)

	var recordedTarget string
	viaSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recordedTarget = r.URL.Query().Get("url")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(ProbeResult{
			OK:          true,
			Status:      200,
			ContentType: "image/jpeg",
			Bytes:       1234,
			Reason:      "ok",
		})
	}))
	defer viaSrv.Close()

	clk := testkit.FixedClock(testkit.T0)
	guardClient := netguard.NewClient(
		netguard.WithAllowCIDRs("127.0.0.1/32", "::1/128"),
		netguard.WithRootCAs(tlsCertPool(viaSrv)),
	)
	prober := NewProber(nil, clk, WithProbeVia(viaSrv.URL+"/probe", guardClient))

	mediaURL := "https://cdn.example.test/m/2026/abc.jpg"
	res, err := prober.Probe(context.Background(), mediaURL, "image/jpeg")
	if err != nil || !res.OK {
		t.Fatalf("ProbeVia = (%+v, %v), want ok", res, err)
	}
	if recordedTarget != mediaURL {
		t.Errorf("probe-via received url=%q, want %q", recordedTarget, mediaURL)
	}
	if res.Via != viaSrv.URL+"/probe" {
		t.Errorf("res.Via = %q, want %q", res.Via, viaSrv.URL+"/probe")
	}
}

// T-06-05-5
// FR-054 AC3
func TestDoctorCheck_OKAndPresignedFailRecommendation(t *testing.T) {
	testkit.NoNetwork(t)

	t.Run("s3_presigned_403_recommends_public_and_redacts_query", func(t *testing.T) {
		stub := newS3Stub()
		defer stub.Close()
		stub.forbidGet = true

		clk := testkit.FixedClock(testkit.T0)
		host := newTestS3Host(t, stub, clk, S3URLModePresigned, time.Hour, nil)
		prober := NewProber(stub.server.Client().Transport, clk)

		report := DoctorCheck(context.Background(), host, prober)
		if report.OK {
			t.Fatalf("expected DoctorCheck failure on 403 GET")
		}
		if !report.StageOK || !report.CleanupOK {
			t.Fatalf("expected stage and cleanup to succeed: %+v", report)
		}
		if report.Probe.Status != 403 || report.Probe.Reason != "status" {
			t.Errorf("probe = %+v, want status=403 reason=status", report.Probe)
		}
		if !strings.Contains(report.Recommendation, "--media-url=public") {
			t.Errorf("recommendation = %q, want --media-url=public", report.Recommendation)
		}
		// Ensure presigned query string never leaks into report.URL or Lines() (I5).
		joined := report.URL + "\n" + strings.Join(report.Lines(), "\n")
		if strings.Contains(joined, "X-Amz-Signature") || strings.Contains(joined, "X-Amz-Credential") {
			t.Fatalf("presigned query leaked into doctor output:\n%s", joined)
		}
		// Ensure the temporary doctor object was deleted.
		if len(stub.objects) != 0 {
			t.Fatalf("doctor left %d objects behind in S3 stub", len(stub.objects))
		}
	})

	t.Run("s3_ok_clears_recommendation", func(t *testing.T) {
		stub := newS3Stub()
		defer stub.Close()

		clk := testkit.FixedClock(testkit.T0)
		host := newTestS3Host(t, stub, clk, S3URLModePresigned, time.Hour, nil)
		prober := NewProber(stub.server.Client().Transport, clk)

		report := DoctorCheck(context.Background(), host, prober)
		if !report.OK || !report.CleanupOK {
			t.Fatalf("DoctorCheck = %+v, want OK and CleanupOK", report)
		}
		if report.Recommendation != "" {
			t.Errorf("recommendation = %q, want empty", report.Recommendation)
		}
		if len(stub.objects) != 0 {
			t.Fatalf("doctor left %d objects behind", len(stub.objects))
		}
	})
}

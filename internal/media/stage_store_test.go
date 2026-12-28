package media

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/netguard"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-06-02-8
// FR-050 AC1
func TestStage_InvalidMediaNeverUploaded(t *testing.T) {
	testkit.NoNetwork(t)

	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	ids := testkit.SeqIDGen()
	mem := NewMemHost("https://mem.media.test", clk)
	prober := NewProber(mem.RoundTripper(), clk)
	stager := NewStager(db.DB, mem, prober, nil, clk, ids)

	gifPath := filepath.Join("..", "..", "testdata", "fixtures", "media", "anim.gif")
	_, err := stager.StageFile(context.Background(), "pr_1", gifPath, "")
	de, ok := errs.As(err)
	if !ok || de.Code != errs.CodeMediaInvalid {
		t.Fatalf("StageFile(anim.gif) = %v, want media_invalid", err)
	}
	if len(mem.Objects()) != 0 {
		t.Fatalf("MemHost has %d objects after invalid media, want 0", len(mem.Objects()))
	}
}

// T-06-02-9
// FR-050 AC1
func TestStage_PersistsRowForPrincipal(t *testing.T) {
	testkit.NoNetwork(t)

	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	ids := testkit.SeqIDGen()
	mem := NewMemHost("https://mem.media.test", clk)
	prober := NewProber(mem.RoundTripper(), clk)
	stager := NewStager(db.DB, mem, prober, nil, clk, ids)

	jpgBytes, err := os.ReadFile(filepath.Join("..", "..", "testdata", "fixtures", "media", "ok_640x480.jpg"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	wantSum := sha256.Sum256(jpgBytes)
	wantHex := hex.EncodeToString(wantSum[:])

	staged, err := stager.StageBase64(context.Background(), "pr_alpha", base64.StdEncoding.EncodeToString(jpgBytes), "")
	if err != nil {
		t.Fatalf("StageBase64: %v", err)
	}
	if !strings.HasPrefix(staged.ID, "sm_") {
		t.Errorf("id = %q, want sm_ prefix", staged.ID)
	}
	if staged.ContentType != "image/jpeg" || staged.Bytes != int64(len(jpgBytes)) || staged.SHA256 != wantHex {
		t.Errorf("staged = %+v", staged)
	}
	if !staged.ExpiresAt.Equal(testkit.T0.Add(time.Hour)) {
		t.Errorf("expires_at = %v, want %v", staged.ExpiresAt, testkit.T0.Add(time.Hour))
	}
	if staged.Probe == nil || !staged.Probe.OK {
		t.Errorf("probe = %+v, want OK", staged.Probe)
	}

	got, err := stager.Get(context.Background(), "pr_alpha", staged.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Host != "mem" || got.Key != staged.Key || got.URL != staged.URL || got.SHA256 != wantHex {
		t.Fatalf("persisted row mismatch: %+v", got)
	}
}

// T-06-02-7
// FR-050 AC1
func TestStage_URLGuardedAndRemoteFileBlocked(t *testing.T) {
	testkit.NoNetwork(t)

	mp4Bytes, err := os.ReadFile(filepath.Join("..", "..", "testdata", "fixtures", "media", "ok_h264_5s.mp4"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// Deliberately send a wrong header to prove Stager uses Inspect, not server Content-Type.
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(mp4Bytes)
	}))
	defer srv.Close()

	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	ids := testkit.SeqIDGen()
	mem := NewMemHost("https://mem.media.test", clk)
	prober := NewProber(mem.RoundTripper(), clk)

	guardClient := netguard.NewClient(
		netguard.WithAllowCIDRs("127.0.0.1/32", "::1/128"),
		netguard.WithRootCAs(tlsCertPool(srv)),
	)
	stager := NewStager(db.DB, mem, prober, guardClient, clk, ids, WithLocalFilesAllowed(false))

	// Local files blocked in remote mode (STORY-06-02 AC6).
	_, err = stager.StageFile(context.Background(), "pr_1", "/tmp/some.jpg", "")
	de, ok := errs.As(err)
	if !ok || de.Code != errs.CodeInvalidArgument || de.Details["field"] != "path" {
		t.Fatalf("StageFile in remote mode = %v, want invalid_argument{field=path}", err)
	}

	// Allowlisted TLS URL succeeds with inspected video/mp4 Content-Type.
	staged, err := stager.StageURL(context.Background(), "pr_1", srv.URL+"/clip.bin", "")
	if err != nil {
		t.Fatalf("StageURL: %v", err)
	}
	if staged.ContentType != "video/mp4" {
		t.Errorf("ContentType = %q, want video/mp4", staged.ContentType)
	}

	// Private IP URL blocked by netguard with CodeURLBlocked.
	_, err = stager.StageURL(context.Background(), "pr_1", "https://10.0.0.5/secret.jpg", "")
	de, ok = errs.As(err)
	if !ok || de.Code != errs.CodeURLBlocked {
		t.Fatalf("StageURL(10.0.0.5) = %v, want url_blocked", err)
	}
}

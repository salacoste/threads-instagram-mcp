package media

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

func newTestS3Host(t *testing.T, stub *s3Stub, clk *testkit.Clock, urlMode string, ttl time.Duration, logger *slog.Logger) *S3Host {
	t.Helper()
	h, err := NewS3Host(S3Config{
		Endpoint:     stub.URL(),
		Bucket:       "test-bucket",
		Region:       "us-east-1",
		AccessKey:    "AKIAIOSFODNN7EXAMPLE",
		SecretKey:    "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
		URLMode:      urlMode,
		PathStyle:    S3PathStyleOn,
		PresignTTL:   ttl,
		InsecureHTTP: true,
		HTTPClient:   stub.server.Client(),
		Clock:        clk,
		Logger:       logger,
	})
	if err != nil {
		t.Fatalf("NewS3Host: %v", err)
	}
	return h
}

// T-06-03-1
// FR-052 AC1
func TestS3Host_PutKeyAndContentType(t *testing.T) {
	testkit.NoNetwork(t)

	stub := newS3Stub()
	defer stub.Close()
	clk := testkit.FixedClock(testkit.T0)
	host := newTestS3Host(t, stub, clk, S3URLModePresigned, time.Hour, nil)

	key, err := GenerateS3Key(clk.Now(), "jpg")
	if err != nil {
		t.Fatalf("GenerateS3Key: %v", err)
	}
	re := regexp.MustCompile(`^m/2026/[A-Z2-7]{26}\.jpg$`)
	if !re.MatchString(key) {
		t.Fatalf("key = %q, want match %s", key, re.String())
	}

	payload := []byte("fake-jpeg-bytes")
	stagedURL, err := host.Put(context.Background(), key, "image/jpeg", payload, time.Hour)
	if err != nil {
		t.Fatalf("Put: %v", err)
	}

	reqs := stub.Requests()
	if len(reqs) != 1 {
		t.Fatalf("got %d requests, want 1", len(reqs))
	}
	if reqs[0].Method != http.MethodPut {
		t.Errorf("method = %s, want PUT", reqs[0].Method)
	}
	if reqs[0].Path != "/test-bucket/"+key {
		t.Errorf("path = %q, want %q", reqs[0].Path, "/test-bucket/"+key)
	}
	if reqs[0].ContentType != "image/jpeg" {
		t.Errorf("Content-Type = %q, want image/jpeg", reqs[0].ContentType)
	}
	if !strings.HasPrefix(reqs[0].AuthHeader, "AWS4-HMAC-SHA256 ") {
		t.Errorf("Authorization = %q, want AWS4-HMAC-SHA256 signature", reqs[0].AuthHeader)
	}

	// GET the presigned URL against stub and verify exact bytes.
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, stagedURL, nil)
	resp, err := stub.server.Client().Do(req)
	if err != nil {
		t.Fatalf("GET presigned: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	gotBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(gotBytes, payload) {
		t.Fatalf("GET presigned = (%d, %q), want (200, %q)", resp.StatusCode, gotBytes, payload)
	}
}

// T-06-03-2
// FR-052 AC1
func TestS3Host_KeysUnique128Bit(t *testing.T) {
	testkit.NoNetwork(t)

	clk := testkit.FixedClock(testkit.T0)
	seen := make(map[string]struct{}, 1000)
	for i := 0; i < 1000; i++ {
		key, err := GenerateS3Key(clk.Now(), "jpg")
		if err != nil {
			t.Fatalf("GenerateS3Key[%d]: %v", i, err)
		}
		if _, dup := seen[key]; dup {
			t.Fatalf("duplicate key generated: %s", key)
		}
		seen[key] = struct{}{}

		// Strip "m/2026/" and ".jpg" and verify base32 decodes to exactly 16 bytes (128 bits).
		trimmed := strings.TrimSuffix(strings.TrimPrefix(key, "m/2026/"), ".jpg")
		decoded, err := base32NoPad.DecodeString(trimmed)
		if err != nil {
			t.Fatalf("base32 decode %q: %v", trimmed, err)
		}
		if len(decoded) != 16 {
			t.Fatalf("decoded key len = %d, want 16", len(decoded))
		}
	}
}

// T-06-03-3
// FR-052 AC1
func TestS3Host_PresignedURLTTL(t *testing.T) {
	testkit.NoNetwork(t)

	stub := newS3Stub()
	defer stub.Close()
	clk := testkit.FixedClock(testkit.T0)

	// ttl=30m rejected at NewS3Host with invalid_argument{field=presign_ttl}.
	_, err := NewS3Host(S3Config{
		Endpoint:   stub.URL(),
		Bucket:     "test-bucket",
		PresignTTL: 30 * time.Minute,
		HTTPClient: stub.server.Client(),
		Clock:      clk,
	})
	de, ok := errs.As(err)
	if !ok || de.Code != errs.CodeInvalidArgument || de.Details["field"] != "presign_ttl" {
		t.Fatalf("NewS3Host(30m) = %v, want invalid_argument{field=presign_ttl}", err)
	}

	// ttl=1h succeeds and sets X-Amz-Algorithm, X-Amz-Signature, X-Amz-Expires=3600.
	host := newTestS3Host(t, stub, clk, S3URLModePresigned, time.Hour, nil)
	stagedURL, err := host.Put(context.Background(), "", "image/jpeg", []byte("abc"), time.Hour)
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	u, err := url.Parse(stagedURL)
	if err != nil {
		t.Fatalf("url.Parse: %v", err)
	}
	q := u.Query()
	if q.Get("X-Amz-Algorithm") != "AWS4-HMAC-SHA256" {
		t.Errorf("X-Amz-Algorithm = %q", q.Get("X-Amz-Algorithm"))
	}
	if q.Get("X-Amz-Signature") == "" {
		t.Errorf("X-Amz-Signature is empty")
	}
	if q.Get("X-Amz-Expires") != "3600" {
		t.Errorf("X-Amz-Expires = %q, want 3600", q.Get("X-Amz-Expires"))
	}
}

// T-06-03-4
// FR-052 AC2
func TestS3Host_PublicModePolicyAndLifecycle(t *testing.T) {
	testkit.NoNetwork(t)

	stub := newS3Stub()
	defer stub.Close()
	clk := testkit.FixedClock(testkit.T0)
	host := newTestS3Host(t, stub, clk, S3URLModePublic, time.Hour, nil)

	if err := host.EnsureBucket(context.Background()); err != nil {
		t.Fatalf("EnsureBucket (1st): %v", err)
	}
	firstCount := len(stub.Requests())
	if firstCount != 4 { // GET policy, PUT policy, GET lifecycle, PUT lifecycle
		t.Fatalf("1st EnsureBucket sent %d requests, want 4", firstCount)
	}

	// Verify policy JSON strictly scopes to arn:aws:s3:::test-bucket/m/*.
	var pol struct {
		Statement []struct {
			Effect    string `json:"Effect"`
			Principal string `json:"Principal"`
			Action    string `json:"Action"`
			Resource  string `json:"Resource"`
		} `json:"Statement"`
	}
	if err := json.Unmarshal(stub.policy, &pol); err != nil {
		t.Fatalf("unmarshal policy: %v", err)
	}
	if len(pol.Statement) != 1 || pol.Statement[0].Principal != "*" ||
		pol.Statement[0].Action != "s3:GetObject" ||
		pol.Statement[0].Resource != "arn:aws:s3:::test-bucket/m/*" {
		t.Fatalf("unexpected policy: %+v", pol)
	}

	// Verify lifecycle XML has 1 enabled rule for m/ expiring in 1 day.
	var lc s3LifecycleConfiguration
	if err := xml.Unmarshal(stub.lifecycle, &lc); err != nil {
		t.Fatalf("unmarshal lifecycle XML: %v", err)
	}
	if len(lc.Rules) != 1 || lc.Rules[0].Status != "Enabled" ||
		lc.Rules[0].Filter.Prefix != "m/" || lc.Rules[0].Expiration.Days != 1 {
		t.Fatalf("unexpected lifecycle XML: %+v", lc)
	}

	// Verify LifecycleRuleJSON helper also produces valid 1-day expiry JSON.
	ruleJSON, err := LifecycleRuleJSON()
	if err != nil || !strings.Contains(string(ruleJSON), `"Days": 1`) || !strings.Contains(string(ruleJSON), `"Prefix": "m/"`) {
		t.Fatalf("LifecycleRuleJSON = (%s, %v)", ruleJSON, err)
	}

	// Second EnsureBucket makes zero PUTs (idempotent: reads first).
	if err := host.EnsureBucket(context.Background()); err != nil {
		t.Fatalf("EnsureBucket (2nd): %v", err)
	}
	for _, r := range stub.Requests()[firstCount:] {
		if r.Method != http.MethodGet {
			t.Errorf("2nd EnsureBucket sent mutating %s %s?%s", r.Method, r.Path, r.RawQuery)
		}
	}
}

// T-06-03-5
// FR-052 AC2
func TestS3Host_PublicModeUnsignedURL(t *testing.T) {
	testkit.NoNetwork(t)

	stub := newS3Stub()
	defer stub.Close()
	clk := testkit.FixedClock(testkit.T0)
	host := newTestS3Host(t, stub, clk, S3URLModePublic, time.Hour, nil)

	stagedURL, err := host.Put(context.Background(), "", "image/png", []byte("png-data"), 0)
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	u, err := url.Parse(stagedURL)
	if err != nil {
		t.Fatalf("url.Parse: %v", err)
	}
	if u.RawQuery != "" {
		t.Fatalf("public URL has query %q, want empty", u.RawQuery)
	}
	if host.DefaultTTL() != 24*time.Hour {
		t.Fatalf("public DefaultTTL = %v, want 24h", host.DefaultTTL())
	}
}

// T-06-03-7
// FR-052 AC1
func TestS3Host_ReleaseIdempotent(t *testing.T) {
	testkit.NoNetwork(t)

	stub := newS3Stub()
	defer stub.Close()
	clk := testkit.FixedClock(testkit.T0)
	host := newTestS3Host(t, stub, clk, S3URLModePresigned, time.Hour, nil)

	key := "m/2026/AAAAAAAAAAAAAAAAAAAAAAAAAA.jpg"
	if _, err := host.Put(context.Background(), key, "image/jpeg", []byte("x"), time.Hour); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := host.Delete(context.Background(), key); err != nil {
		t.Fatalf("Delete existing: %v", err)
	}
	// Deleting missing key returns nil (idempotent).
	if err := host.Delete(context.Background(), key); err != nil {
		t.Fatalf("Delete missing: %v, want nil", err)
	}
}

// T-06-03-9
// FR-052 AC1
func TestS3Host_ErrorsRedactCredentials(t *testing.T) {
	testkit.NoNetwork(t)

	stub := newS3Stub()
	defer stub.Close()
	stub.forbidAll = true

	markers := testkit.MarkerSecrets()
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))
	clk := testkit.FixedClock(testkit.T0)

	host, err := NewS3Host(S3Config{
		Endpoint:     stub.URL(),
		Bucket:       "test-bucket",
		AccessKey:    markers.AppSecret,
		SecretKey:    markers.HMACKey,
		URLMode:      S3URLModePresigned,
		PathStyle:    S3PathStyleOn,
		InsecureHTTP: true,
		HTTPClient:   stub.server.Client(),
		Clock:        clk,
		Logger:       logger,
	})
	if err != nil {
		t.Fatalf("NewS3Host: %v", err)
	}

	_, err = host.Put(context.Background(), "", "image/jpeg", []byte("x"), time.Hour)
	if err == nil {
		t.Fatalf("expected error from 403 stub")
	}

	combined := err.Error() + "\n" + errs.Wire(err).Text + "\n" + logBuf.String()
	testkit.ScanForMarkers(t, "s3 error+logs", []byte(combined))
}

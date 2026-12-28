package media

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

const (
	// DefaultProbeTimeout is the default HTTP timeout for media reachability probes.
	DefaultProbeTimeout = 15 * time.Second

	// RecommendationUsePublicS3 is the F25 guidance when presigned S3 URLs fail reachability checks.
	RecommendationUsePublicS3 = "set --media-url=public (F25: presigned URL was not fetchable)"
)

var errProbeRedirect = errors.New("media: probe redirect blocked")

// Expect specifies the expected response attributes for a reachability probe.
type Expect struct {
	ContentType string
	Bytes       int64
	Target      Target
}

// ProbeResult is the structured result of probing a hosted media URL.
type ProbeResult struct {
	OK          bool      `json:"ok"`
	Status      int       `json:"status"`
	ContentType string    `json:"content_type,omitempty"`
	Bytes       int64     `json:"bytes,omitempty"`
	Reason      string    `json:"reason"` // ok, redirect, status, content_type, size, timeout, tls, dns
	At          time.Time `json:"at"`
	Via         string    `json:"via"` // "direct" or probe-via base URL (query stripped)
}

// ProberOption configures a Prober.
type ProberOption func(*Prober)

// WithProbeTimeout sets the timeout for each probe attempt.
func WithProbeTimeout(d time.Duration) ProberOption {
	return func(p *Prober) {
		if d > 0 {
			p.timeout = d
		}
	}
}

// WithProbeVia configures an external vantage-point probe endpoint.
// client should be a netguard-guarded *http.Client because the owner supplies probeViaURL.
func WithProbeVia(probeViaURL string, client *http.Client) ProberOption {
	return func(p *Prober) {
		p.probeViaURL = strings.TrimSpace(probeViaURL)
		p.probeViaClient = client
	}
}

// Prober checks that hosted media URLs are fetchable with 200 OK, no redirects,
// expected Content-Type, and compliant size (STORY-06-05, FR-054).
type Prober struct {
	client         *http.Client
	clk            clock.Clock
	timeout        time.Duration
	probeViaURL    string
	probeViaClient *http.Client
}

// NewProber constructs a Prober using the provided RoundTripper (never http.DefaultClient).
func NewProber(rt http.RoundTripper, clk clock.Clock, opts ...ProberOption) *Prober {
	if clk == nil {
		clk = clock.Real{}
	}
	if rt == nil {
		rt = &http.Transport{
			TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
		}
	}
	p := &Prober{
		clk:     clk,
		timeout: DefaultProbeTimeout,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	p.client = &http.Client{
		Transport: rt,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errProbeRedirect
		},
	}
	return p
}

// Probe verifies rawURL is directly fetchable (200 OK, no redirects) with expectedContentType.
func (p *Prober) Probe(ctx context.Context, rawURL, expectedContentType string) (ProbeResult, error) {
	return p.ProbeExpect(ctx, rawURL, Expect{ContentType: expectedContentType})
}

// ProbeExpect verifies rawURL against want. On failure it returns both the
// populated ProbeResult (OK=false, Reason=...) and an *errs.Error with CodeMediaUnreachable.
func (p *Prober) ProbeExpect(ctx context.Context, rawURL string, want Expect) (ProbeResult, error) {
	now := p.clk.Now().UTC()

	if p.probeViaURL != "" {
		return p.probeVia(ctx, rawURL, now)
	}

	probeCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()

	res, err := p.probeDirect(probeCtx, rawURL, want, now)
	if err != nil {
		return res, err
	}
	return res, nil
}

func (p *Prober) probeDirect(ctx context.Context, rawURL string, want Expect, now time.Time) (ProbeResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, rawURL, nil)
	if err != nil {
		res := ProbeResult{OK: false, Reason: "status", At: now, Via: "direct"}
		return res, probeError(res, "invalid probe URL")
	}

	resp, err := p.client.Do(req)
	if err != nil {
		if errors.Is(err, errProbeRedirect) {
			status := 0
			if resp != nil {
				status = resp.StatusCode
				_ = resp.Body.Close()
			}
			res := ProbeResult{OK: false, Status: status, Reason: "redirect", At: now, Via: "direct"}
			return res, probeError(res, "media URL redirected")
		}
		if resp != nil {
			_ = resp.Body.Close()
		}
		reason := classifyProbeNetErr(ctx, err)
		res := ProbeResult{OK: false, Reason: reason, At: now, Via: "direct"}
		return res, probeError(res, fmt.Sprintf("probe request failed (%s)", reason))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		res := ProbeResult{OK: false, Status: resp.StatusCode, Reason: "redirect", At: now, Via: "direct"}
		return res, probeError(res, fmt.Sprintf("media URL returned redirect status %d", resp.StatusCode))
	}

	// Fallback to a 1-byte Range GET when HEAD is unsupported (405 / 501; STORY-06-05 AC2).
	if resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotImplemented {
		return p.probeRangeGet(ctx, rawURL, want, now)
	}

	return evaluateProbeResponse(resp, want, now, false)
}

func (p *Prober) probeRangeGet(ctx context.Context, rawURL string, want Expect, now time.Time) (ProbeResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		res := ProbeResult{OK: false, Reason: "status", At: now, Via: "direct"}
		return res, probeError(res, "invalid probe URL")
	}
	req.Header.Set("Range", "bytes=0-0")

	resp, err := p.client.Do(req)
	if err != nil {
		if errors.Is(err, errProbeRedirect) {
			status := 0
			if resp != nil {
				status = resp.StatusCode
				_ = resp.Body.Close()
			}
			res := ProbeResult{OK: false, Status: status, Reason: "redirect", At: now, Via: "direct"}
			return res, probeError(res, "media URL redirected")
		}
		if resp != nil {
			_ = resp.Body.Close()
		}
		reason := classifyProbeNetErr(ctx, err)
		res := ProbeResult{OK: false, Reason: reason, At: now, Via: "direct"}
		return res, probeError(res, fmt.Sprintf("probe range GET failed (%s)", reason))
	}
	defer func() { _ = resp.Body.Close() }()
	// Discard at most 1 byte so we never download the whole object (STORY-06-05 notes).
	_, _ = io.CopyN(io.Discard, resp.Body, 1)

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		res := ProbeResult{OK: false, Status: resp.StatusCode, Reason: "redirect", At: now, Via: "direct"}
		return res, probeError(res, fmt.Sprintf("media URL returned redirect status %d", resp.StatusCode))
	}

	return evaluateProbeResponse(resp, want, now, true)
}

func evaluateProbeResponse(resp *http.Response, want Expect, now time.Time, allowPartial bool) (ProbeResult, error) {
	statusOK := resp.StatusCode == http.StatusOK || (allowPartial && resp.StatusCode == http.StatusPartialContent)
	ctRaw := resp.Header.Get("Content-Type")
	gotCT := normalizeMediaType(ctRaw)
	gotBytes := parseProbeBytes(resp, allowPartial)

	res := ProbeResult{
		Status:      resp.StatusCode,
		ContentType: gotCT,
		Bytes:       gotBytes,
		At:          now,
		Via:         "direct",
	}

	if !statusOK {
		res.Reason = "status"
		return res, probeError(res, fmt.Sprintf("media URL returned HTTP %d", resp.StatusCode))
	}

	if want.ContentType != "" {
		wantCT := normalizeMediaType(want.ContentType)
		if gotCT == "" || gotCT != wantCT {
			res.Reason = "content_type"
			return res, probeError(res, fmt.Sprintf("media URL returned Content-Type %q, want %q", gotCT, wantCT))
		}
	}

	if gotBytes > 0 {
		if want.Target != "" {
			if spec, ok := Constraints[want.Target]; ok && spec.MaxBytes > 0 && gotBytes > spec.MaxBytes {
				res.Reason = "size"
				return res, probeError(res, fmt.Sprintf("media URL Content-Length %d exceeds limit %d", gotBytes, spec.MaxBytes))
			}
		} else if want.Bytes > 0 && gotBytes > want.Bytes {
			res.Reason = "size"
			return res, probeError(res, fmt.Sprintf("media URL Content-Length %d exceeds expected %d", gotBytes, want.Bytes))
		}
	}

	res.OK = true
	res.Reason = "ok"
	return res, nil
}

func parseProbeBytes(resp *http.Response, allowPartial bool) int64 {
	if allowPartial && resp.StatusCode == http.StatusPartialContent {
		if total, ok := parseContentRangeTotal(resp.Header.Get("Content-Range")); ok {
			return total
		}
	}
	if resp.ContentLength > 0 {
		return resp.ContentLength
	}
	if raw := strings.TrimSpace(resp.Header.Get("Content-Length")); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

// parseContentRangeTotal parses "bytes 0-0/1000" -> 1000.
func parseContentRangeTotal(hdr string) (int64, bool) {
	_, totalStr, ok := strings.Cut(hdr, "/")
	if !ok {
		return 0, false
	}
	totalStr = strings.TrimSpace(totalStr)
	if totalStr == "" || totalStr == "*" {
		return 0, false
	}
	n, err := strconv.ParseInt(totalStr, 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

func (p *Prober) probeVia(ctx context.Context, rawURL string, now time.Time) (ProbeResult, error) {
	viaDisplay := stripQuery(p.probeViaURL)
	base, err := url.Parse(p.probeViaURL)
	if err != nil {
		res := ProbeResult{OK: false, Reason: "status", At: now, Via: viaDisplay}
		return res, probeError(res, "invalid probe-via URL")
	}
	q := base.Query()
	q.Set("url", rawURL)
	base.RawQuery = q.Encode()

	client := p.probeViaClient
	if client == nil {
		client = p.client
	}

	probeCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, base.String(), nil)
	if err != nil {
		res := ProbeResult{OK: false, Reason: "status", At: now, Via: viaDisplay}
		return res, probeError(res, "building probe-via request failed")
	}
	resp, err := client.Do(req)
	if err != nil {
		if resp != nil {
			_ = resp.Body.Close()
		}
		reason := classifyProbeNetErr(probeCtx, err)
		res := ProbeResult{OK: false, Reason: reason, At: now, Via: viaDisplay}
		if _, ok := errs.As(err); ok {
			return res, err
		}
		return res, probeError(res, fmt.Sprintf("probe-via request failed (%s)", reason))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		res := ProbeResult{OK: false, Status: resp.StatusCode, Reason: "status", At: now, Via: viaDisplay}
		return res, probeError(res, fmt.Sprintf("probe-via returned HTTP %d", resp.StatusCode))
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		res := ProbeResult{OK: false, Reason: "status", At: now, Via: viaDisplay}
		return res, probeError(res, "reading probe-via response failed")
	}

	var res ProbeResult
	if err := json.Unmarshal(body, &res); err != nil {
		res = ProbeResult{OK: false, Reason: "status", At: now, Via: viaDisplay}
		return res, probeError(res, "decoding probe-via response failed")
	}
	if res.At.IsZero() {
		res.At = now
	}
	res.Via = viaDisplay
	if res.OK && res.Reason == "" {
		res.Reason = "ok"
	}
	if !res.OK {
		if res.Reason == "" {
			res.Reason = "status"
		}
		return res, probeError(res, fmt.Sprintf("probe-via reported failure (%s)", res.Reason))
	}
	return res, nil
}

func normalizeMediaType(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	mt, _, err := mime.ParseMediaType(raw)
	if err != nil {
		return strings.ToLower(strings.TrimSpace(strings.Split(raw, ";")[0]))
	}
	return strings.ToLower(mt)
}

func classifyProbeNetErr(ctx context.Context, err error) string {
	// The guarded transport translates timeouts into structured media errors.
	if de, ok := errs.As(err); ok && de.Code == errs.CodeMediaUnreachable && de.Details["reason"] == "timeout" {
		return "timeout"
	}
	if errors.Is(err, context.DeadlineExceeded) || (ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded)) {
		return "timeout"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout"
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return "dns"
	}
	var certErr x509.CertificateInvalidError
	var hostErr x509.HostnameError
	var unknownAuthErr x509.UnknownAuthorityError
	var recHdrErr tls.RecordHeaderError
	if errors.As(err, &certErr) || errors.As(err, &hostErr) || errors.As(err, &unknownAuthErr) || errors.As(err, &recHdrErr) {
		return "tls"
	}
	return "status"
}

func probeError(res ProbeResult, msg string) *errs.Error {
	details := errs.WithDetails{"reason": res.Reason}
	if res.Status > 0 {
		details["status"] = res.Status
	}
	return errs.New(errs.CodeMediaUnreachable, msg, details)
}

// Recommendation computes the F25 remediation hint for server_diagnostics and doctor.
func Recommendation(hostName, urlMode string, lastProbe *ProbeResult) string {
	if hostName == "s3" && urlMode == S3URLModePresigned && lastProbe != nil && !lastProbe.OK {
		return RecommendationUsePublicS3
	}
	return ""
}

// DoctorReport is the result of DoctorCheck.
type DoctorReport struct {
	OK             bool        `json:"ok"`
	Host           string      `json:"host"`
	URLMode        string      `json:"url_mode,omitempty"`
	URL            string      `json:"url,omitempty"` // query string stripped (I5)
	StageOK        bool        `json:"stage_ok"`
	StageError     string      `json:"stage_error,omitempty"`
	Probe          ProbeResult `json:"probe"`
	CleanupOK      bool        `json:"cleanup_ok"`
	Recommendation string      `json:"recommendation,omitempty"`
}

// Lines renders the deterministic doctor --check=media output lines (STORY-06-05 AC6)
// without ever printing presigned query strings (I5).
func (r DoctorReport) Lines() []string {
	var lines []string
	if r.StageOK {
		lines = append(lines, fmt.Sprintf("media.stage OK host=%s url=%s", r.Host, r.URL))
	} else {
		lines = append(lines, fmt.Sprintf("media.stage FAIL host=%s error=%s", r.Host, r.StageError))
	}
	if r.Probe.OK {
		lines = append(lines, fmt.Sprintf("media.probe OK status=%d content_type=%s", r.Probe.Status, r.Probe.ContentType))
	} else {
		lines = append(lines, fmt.Sprintf("media.probe FAIL reason=%s status=%d", r.Probe.Reason, r.Probe.Status))
	}
	if r.Recommendation != "" {
		lines = append(lines, fmt.Sprintf("media.recommendation %s", r.Recommendation))
	}
	return lines
}

var (
	doctorJPEGOnce  sync.Once
	doctorJPEGBytes []byte
)

func builtinDoctorJPEG() []byte {
	doctorJPEGOnce.Do(func() {
		img := image.NewRGBA(image.Rect(0, 0, 320, 320))
		c := color.RGBA{R: 32, G: 96, B: 160, A: 255}
		for y := 0; y < 320; y++ {
			for x := 0; x < 320; x++ {
				img.SetRGBA(x, y, c)
			}
		}
		var buf bytes.Buffer
		_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 70})
		doctorJPEGBytes = buf.Bytes()
	})
	return doctorJPEGBytes
}

// DoctorCheck stages a built-in valid 320x320 JPEG on host, probes it with prober,
// deletes the staged object, and reports ok or failure + F25 recommendation.
func DoctorCheck(ctx context.Context, host MediaHost, prober *Prober) DoctorReport {
	report := DoctorReport{}
	if host == nil {
		report.StageError = "media host is nil"
		return report
	}
	report.Host = host.Name()
	var urlMode string
	if info, ok := host.(hostPolicyInfo); ok {
		urlMode = info.URLMode()
	}
	report.URLMode = urlMode

	if prober == nil {
		report.StageError = "prober is nil"
		return report
	}

	jpegData := builtinDoctorJPEG()
	now := prober.clk.Now().UTC()
	var (
		key string
		err error
	)
	if host.Name() == "self" {
		key, err = GenerateHexKey("jpg")
	} else {
		key, err = GenerateS3Key(now, "jpg")
	}
	if err != nil {
		report.StageError = err.Error()
		return report
	}

	stagedURL, err := host.Put(ctx, key, "image/jpeg", jpegData, time.Hour)
	if err != nil {
		report.StageError = err.Error()
		return report
	}
	report.StageOK = true
	report.URL = stripQuery(stagedURL)

	probeRes, _ := prober.ProbeExpect(ctx, stagedURL, Expect{
		ContentType: "image/jpeg",
		Bytes:       int64(len(jpegData)),
		Target:      TargetThreadsImage,
	})
	if delErr := host.Delete(ctx, key); delErr == nil {
		report.CleanupOK = true
	}
	report.Probe = probeRes
	report.OK = probeRes.OK
	report.Recommendation = Recommendation(report.Host, report.URLMode, &probeRes)
	return report
}

func stripQuery(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

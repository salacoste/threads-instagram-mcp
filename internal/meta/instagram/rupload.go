package instagram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/graph"
)

const (
	// HostRupload is the allowlisted Meta resumable upload host (R3, STORY-29-04).
	HostRupload = "rupload.facebook.com"

	// DefaultRuploadStallTimeout is the default read/write stall timeout for rupload
	// transfers (NFR-29-1).
	DefaultRuploadStallTimeout = 120 * time.Second

	maxRuploadErrorBodyBytes = 8 * 1024
)

// ErrRuploadRedirectBlocked is returned by the rupload HTTP client's CheckRedirect
// hook so Authorization: OAuth <token> can never leak across redirects (NFR-29-1).
var ErrRuploadRedirectBlocked = errors.New("rupload: redirects are disabled")

// ResumablePublisher is implemented by *HTTPClient to support direct local video
// uploads via rupload.facebook.com without an external HTTPS/S3 video_url (STORY-29-04).
type ResumablePublisher interface {
	CreateResumableContainer(ctx context.Context, s ContainerSpec) (string, error)
	UploadResumableVideoForContainer(ctx context.Context, containerID string, body io.Reader, fileSize int64) error
	UploadResumableVideoWithClient(ctx context.Context, rc *RuploadClient, containerID string, body io.Reader, fileSize int64) error
}

var _ ResumablePublisher = (*HTTPClient)(nil)

// RuploadEndpoint returns the canonical Meta resumable upload URL for containerID
// on https://rupload.facebook.com/ig-api-upload/{apiVersion}/{containerID}.
func RuploadEndpoint(apiVersion, containerID string) string {
	return ruploadEndpointWithBase("https://"+HostRupload, apiVersion, containerID)
}

func ruploadEndpointWithBase(baseURL, apiVersion, containerID string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = "https://" + HostRupload
	}
	ver := strings.Trim(strings.TrimSpace(apiVersion), "/")
	if ver == "" {
		ver = DefaultAPIVersion
	}
	cid := url.PathEscape(strings.TrimSpace(containerID))
	return fmt.Sprintf("%s/ig-api-upload/%s/%s", base, ver, cid)
}

// RuploadOption configures a RuploadClient.
type RuploadOption func(*RuploadClient)

// WithRuploadBaseURL overrides the rupload base URL (for httptest.Server tests).
func WithRuploadBaseURL(baseURL string) RuploadOption {
	return func(c *RuploadClient) {
		c.RuploadBaseURL = strings.TrimSpace(baseURL)
	}
}

// WithRuploadAPIVersion overrides the Graph API version path segment (defaults to DefaultAPIVersion).
func WithRuploadAPIVersion(version string) RuploadOption {
	return func(c *RuploadClient) {
		c.APIVersion = strings.TrimSpace(version)
	}
}

// WithRuploadStallTimeout overrides the read/write stall timeout (defaults to 120s).
func WithRuploadStallTimeout(d time.Duration) RuploadOption {
	return func(c *RuploadClient) {
		if d > 0 {
			c.StallTimeout = d
		}
	}
}

// WithRuploadHTTPClient sets the underlying HTTP client whose transport is cloned
// with redirects strictly disabled.
func WithRuploadHTTPClient(hc *http.Client) RuploadOption {
	return func(c *RuploadClient) {
		c.HTTPClient = hc
	}
}

// RuploadClient streams local video bytes directly to Meta's rupload.facebook.com
// resumable upload endpoint with strict redirect refusal and stall timeouts (NFR-29-1).
type RuploadClient struct {
	RuploadBaseURL string
	APIVersion     string
	StallTimeout   time.Duration
	HTTPClient     *http.Client
}

// NewRuploadClient constructs a RuploadClient with safe defaults.
func NewRuploadClient(opts ...RuploadOption) *RuploadClient {
	c := &RuploadClient{
		APIVersion:   DefaultAPIVersion,
		StallTimeout: DefaultRuploadStallTimeout,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

// UploadResumableVideo streams fileSize bytes from body to
// POST {ruploadBase}/ig-api-upload/{apiVersion}/{containerID}.
//
// Security invariants (NFR-29-1):
//   - HTTP redirects are strictly disabled via CheckRedirect so Authorization: OAuth <token>
//     can never leak to a third-party redirect target.
//   - A read/write stall timeout (default 120s) aborts stalled uploads or hung responses.
//   - Raw token values are never included in returned errors.
func (c *RuploadClient) UploadResumableVideo(ctx context.Context, token, containerID string, body io.Reader, fileSize int64) error {
	if c == nil {
		return errs.New(errs.CodeInternal, "rupload client is not initialized")
	}
	tok := strings.TrimSpace(token)
	if tok == "" {
		return errs.InvalidArgument("token", "access token is required for resumable upload")
	}
	cid := strings.TrimSpace(containerID)
	if cid == "" {
		return errs.InvalidArgument("container_id", "container_id is required for resumable upload")
	}
	if body == nil {
		return errs.InvalidArgument("body", "video body reader is required for resumable upload")
	}
	if fileSize <= 0 {
		return errs.InvalidArgument("file_size", "file_size must be greater than zero")
	}

	stallTimeout := c.StallTimeout
	if stallTimeout <= 0 {
		stallTimeout = DefaultRuploadStallTimeout
	}

	endpoint := ruploadEndpointWithBase(c.RuploadBaseURL, c.APIVersion, cid)

	reqCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	sr := newStallWatchPipe(reqCtx, body, stallTimeout, func() {
		cancel(context.DeadlineExceeded)
	})
	defer sr.stop()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, sr.reader)
	if err != nil {
		return errs.New(errs.CodeInternal, "rupload: build request: "+redactToken(err.Error(), tok))
	}
	req.ContentLength = fileSize
	req.Header.Set("Authorization", "OAuth "+tok)
	req.Header.Set("offset", "0")
	req.Header.Set("file_size", strconv.FormatInt(fileSize, 10))
	req.Header.Set("Content-Type", "application/octet-stream")

	hc := cloneRuploadHTTPClient(c.HTTPClient)
	resp, err := hc.Do(req)
	if err != nil {
		if errors.Is(err, ErrRuploadRedirectBlocked) {
			return errs.New(
				errs.CodeUpstreamError,
				"rupload: redirects are disabled",
				errs.WithDetails{"reason": "redirect_blocked"},
			)
		}
		if errors.Is(context.Cause(reqCtx), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
			return errs.New(
				errs.CodeUpstreamError,
				"rupload: upload stalled and timed out",
				errs.WithDetails{"reason": "stall_timeout"},
			)
		}
		return errs.New(
			errs.CodeUpstreamError,
			"rupload: request failed: "+redactToken(err.Error(), tok),
		)
	}
	defer func() { _ = resp.Body.Close() }()

	// Reset stall timer for response body read.
	sr.reset()
	respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, maxRuploadErrorBodyBytes))
	if readErr != nil {
		if errors.Is(context.Cause(reqCtx), context.DeadlineExceeded) || errors.Is(readErr, context.DeadlineExceeded) {
			return errs.New(
				errs.CodeUpstreamError,
				"rupload: response read stalled and timed out",
				errs.WithDetails{"reason": "stall_timeout"},
			)
		}
		return errs.New(
			errs.CodeUpstreamError,
			"rupload: reading response: "+redactToken(readErr.Error(), tok),
		)
	}

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}

	return mapRuploadHTTPError(resp.StatusCode, respBody, tok)
}

// CreateResumableContainer sends POST /{v}/{ig-user-id}/media with upload_type=resumable
// (omitting video_url) and returns the created container ID (STORY-29-04).
func (c *HTTPClient) CreateResumableContainer(ctx context.Context, s ContainerSpec) (string, error) {
	form := url.Values{}
	if mt := strings.TrimSpace(s.MediaType); mt != "" {
		form.Set("media_type", mt)
	}
	form.Set("upload_type", "resumable")
	if s.Caption != "" {
		form.Set("caption", s.Caption)
	}
	if s.AltText != "" {
		form.Set("alt_text", s.AltText)
	}
	if u := strings.TrimSpace(s.CoverURL); u != "" {
		form.Set("cover_url", u)
	}
	if s.IsCarouselItem {
		form.Set("is_carousel_item", "true")
	}
	if s.ShareToFeed != nil {
		form.Set("share_to_feed", strconv.FormatBool(*s.ShareToFeed))
	}
	if s.TrialParams != nil {
		b, err := json.Marshal(s.TrialParams)
		if err != nil {
			return "", fmt.Errorf("instagram: marshal trial_params: %w", err)
		}
		form.Set("trial_params", string(b))
	}
	if len(s.Collaborators) > 0 {
		b, err := json.Marshal(s.Collaborators)
		if err != nil {
			return "", fmt.Errorf("instagram: marshal collaborators: %w", err)
		}
		form.Set("collaborators", string(b))
	}
	if len(s.UserTags) > 0 {
		b, err := json.Marshal(s.UserTags)
		if err != nil {
			return "", fmt.Errorf("instagram: marshal user_tags: %w", err)
		}
		form.Set("user_tags", string(b))
	}
	if loc := strings.TrimSpace(s.LocationID); loc != "" {
		form.Set("location_id", loc)
	}
	if s.ThumbOffset != nil {
		form.Set("thumb_offset", strconv.Itoa(*s.ThumbOffset))
	}
	if s.IsAIGenerated {
		form.Set("is_ai_generated", "true")
	}
	if s.IsPaidPartnership {
		form.Set("is_paid_partnership", "true")
	}
	if len(s.BrandedContentSponsorIDs) > 0 {
		b, err := json.Marshal(s.BrandedContentSponsorIDs)
		if err != nil {
			return "", fmt.Errorf("instagram: marshal branded_content_sponsor_ids: %w", err)
		}
		form.Set("branded_content_sponsor_ids", string(b))
	}

	var resp struct {
		ID string `json:"id"`
	}
	if err := c.graph.Post(ctx, c.userSegment()+"/media", c.token, nil, form, &resp); err != nil {
		return "", mapIGPersonalError(err)
	}
	id := strings.TrimSpace(resp.ID)
	if id == "" {
		return "", errs.New(errs.CodeUpstreamError, "instagram resumable container create response missing id")
	}
	return id, nil
}

// UploadResumableVideo streams local video bytes to rupload.facebook.com using this
// client's configured Graph API version and HTTP transport (with redirects disabled).
func (c *HTTPClient) UploadResumableVideo(ctx context.Context, token, containerID string, body io.Reader, fileSize int64) error {
	rc := NewRuploadClient(
		WithRuploadAPIVersion(c.graph.Version),
		WithRuploadHTTPClient(httpClientFromDoer(c.graph.Doer)),
	)
	return rc.UploadResumableVideo(ctx, token, containerID, body, fileSize)
}

// UploadResumableVideoForContainer streams local video bytes using the client's bound token.
func (c *HTTPClient) UploadResumableVideoForContainer(ctx context.Context, containerID string, body io.Reader, fileSize int64) error {
	return c.UploadResumableVideo(ctx, c.token, containerID, body, fileSize)
}

// UploadResumableVideoWithClient streams local video bytes using an explicit RuploadClient
// (for example, a test client pointing at an httptest.Server) with this client's bound token.
func (c *HTTPClient) UploadResumableVideoWithClient(ctx context.Context, rc *RuploadClient, containerID string, body io.Reader, fileSize int64) error {
	if rc == nil {
		return c.UploadResumableVideoForContainer(ctx, containerID, body, fileSize)
	}
	return rc.UploadResumableVideo(ctx, c.token, containerID, body, fileSize)
}

func cloneRuploadHTTPClient(base *http.Client) *http.Client {
	var clone http.Client
	if base != nil {
		clone = *base
	}
	// Never use a total request timeout that would abort healthy large uploads;
	// stall timeouts are enforced per-progress via stallWatchReader.
	clone.Timeout = 0
	// CRITICAL (NFR-29-1): refuse all redirects so Authorization: OAuth <token> cannot leak.
	clone.CheckRedirect = func(*http.Request, []*http.Request) error {
		return ErrRuploadRedirectBlocked
	}
	return &clone
}

type doerRoundTripper struct {
	doer graph.Doer
}

func (d doerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return d.doer.Do(req)
}

func httpClientFromDoer(d graph.Doer) *http.Client {
	if d == nil {
		return nil
	}
	if hc, ok := d.(*http.Client); ok {
		return hc
	}
	return &http.Client{Transport: doerRoundTripper{doer: d}}
}

type stallWatchPipe struct {
	reader  *io.PipeReader
	writer  *io.PipeWriter
	timeout time.Duration
	onStall func()

	mu      sync.Mutex
	timer   *time.Timer
	stopped bool
}

func newStallWatchPipe(ctx context.Context, src io.Reader, timeout time.Duration, onStall func()) *stallWatchPipe {
	pr, pw := io.Pipe()
	sw := &stallWatchPipe{
		reader:  pr,
		writer:  pw,
		timeout: timeout,
		onStall: onStall,
	}
	sw.timer = time.AfterFunc(timeout, func() {
		sw.mu.Lock()
		stopped := sw.stopped
		sw.mu.Unlock()
		if stopped {
			return
		}
		_ = pw.CloseWithError(context.DeadlineExceeded)
		if sw.onStall != nil {
			sw.onStall()
		}
	})

	go func() {
		<-ctx.Done()
		_ = pw.CloseWithError(context.Cause(ctx))
	}()

	go func() {
		buf := make([]byte, 32*1024)
		for {
			n, rerr := src.Read(buf)
			if n > 0 {
				sw.reset()
				if _, werr := pw.Write(buf[:n]); werr != nil {
					return
				}
				sw.reset()
			}
			if rerr != nil {
				if errors.Is(rerr, io.EOF) {
					sw.reset()
					_ = pw.Close()
				} else {
					_ = pw.CloseWithError(rerr)
				}
				return
			}
		}
	}()

	return sw
}

func (s *stallWatchPipe) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped || s.timer == nil {
		return
	}
	s.timer.Reset(s.timeout)
}

func (s *stallWatchPipe) stop() {
	s.mu.Lock()
	s.stopped = true
	if s.timer != nil {
		s.timer.Stop()
	}
	s.mu.Unlock()
	_ = s.writer.Close()
	_ = s.reader.Close()
}

func redactToken(s, token string) string {
	if token == "" || s == "" {
		return s
	}
	return strings.ReplaceAll(s, token, "[REDACTED]")
}

func mapRuploadHTTPError(status int, body []byte, token string) error {
	var parsed struct {
		Error *struct {
			Message   string `json:"message"`
			Code      int    `json:"code"`
			Subcode   int    `json:"error_subcode"`
			FBTraceID string `json:"fbtrace_id"`
		} `json:"error,omitempty"`
		DebugInfo *struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"debug_info,omitempty"`
	}
	_ = json.Unmarshal(body, &parsed)

	msg := fmt.Sprintf("rupload returned HTTP %d", status)
	var opts []errs.Option
	opts = append(opts, errs.WithDetails{"http_status": status})

	if parsed.Error != nil && strings.TrimSpace(parsed.Error.Message) != "" {
		cleanMsg := redactToken(strings.TrimSpace(parsed.Error.Message), token)
		msg = fmt.Sprintf("rupload returned HTTP %d: %s", status, cleanMsg)
		opts = append(opts, errs.WithUpstream(errs.UpstreamError{
			Code:      parsed.Error.Code,
			Subcode:   parsed.Error.Subcode,
			FBTraceID: redactToken(parsed.Error.FBTraceID, token),
			Message:   cleanMsg,
		}))
		if parsed.Error.Code == 190 {
			return errs.New(errs.CodeReauthRequired, msg, opts...)
		}
	} else if parsed.DebugInfo != nil && strings.TrimSpace(parsed.DebugInfo.Message) != "" {
		cleanMsg := redactToken(strings.TrimSpace(parsed.DebugInfo.Message), token)
		msg = fmt.Sprintf("rupload returned HTTP %d: %s", status, cleanMsg)
	} else if raw := strings.TrimSpace(string(body)); raw != "" {
		cleanRaw := redactToken(raw, token)
		if len(cleanRaw) > 256 {
			cleanRaw = cleanRaw[:256]
		}
		msg = fmt.Sprintf("rupload returned HTTP %d: %s", status, cleanRaw)
	}

	switch {
	case status == http.StatusUnauthorized:
		return errs.New(errs.CodeReauthRequired, msg, opts...)
	case status == http.StatusTooManyRequests:
		return errs.New(errs.CodeRateLimited, msg, opts...)
	case status >= 500:
		return errs.New(errs.CodeUpstreamError, msg, opts...)
	default:
		return errs.New(errs.CodeUpstreamError, msg, opts...)
	}
}

package graph_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/graph"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

func newTestClient(mf *metafake.Fake, version string) *graph.Client {
	return &graph.Client{
		Doer:    &http.Client{Transport: mf.RoundTripper()},
		Version: version,
		Clock:   clock.Real{},
	}
}

type recordingDoer struct {
	inner graph.Doer
	reqs  []*http.Request
}

func (d *recordingDoer) Do(req *http.Request) (*http.Response, error) {
	d.reqs = append(d.reqs, req.Clone(req.Context()))
	return d.inner.Do(req)
}

// T-04-01-1
// NFR-COMP-5
func TestFlow_GraphVersionPin_ConfiguredPath(t *testing.T) {
	cases := []struct {
		name       string
		version    string
		wantPrefix string
	}{
		{name: "default", version: "", wantPrefix: "/v1.0/"},
		{name: "v9.9", version: "v9.9", wantPrefix: "/v9.9/"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mf := metafake.New(t)
			mf.Seed("one-account")
			c := newTestClient(mf, tc.version)

			var out map[string]any
			if err := c.Get(context.Background(), "me", metafake.OneAccountToken, nil, &out); err != nil {
				t.Fatalf("Get(me) error: %v", err)
			}
			calls := mf.Inspect().Calls()
			if len(calls) != 1 {
				t.Fatalf("calls = %d, want 1", len(calls))
			}
			if !strings.HasPrefix(calls[0].Path, tc.wantPrefix) {
				t.Errorf("Path = %q, want prefix %q", calls[0].Path, tc.wantPrefix)
			}
		})
	}
}

// T-04-01-2
// NFR-SEC-4
func TestFlow_GraphAuth_BearerHeaderNoQueryToken(t *testing.T) {
	const markerToken = "MARKER_TOKEN_1"

	mf := metafake.New(t)
	mf.SeedAccount(metafake.Account{
		ID:     metafake.OneAccountID,
		Handle: metafake.OneAccountHandle,
		Token:  markerToken,
		Scopes: []string{"threads_basic", "threads_content_publish"},
	})
	rec := &recordingDoer{inner: &http.Client{Transport: mf.RoundTripper()}}
	c := &graph.Client{
		Doer:  rec,
		Clock: clock.Real{},
	}

	// One GET (me) with an accidental access_token query param that must be stripped.
	q := url.Values{"fields": {"id,username"}, "access_token": {markerToken}}
	var me map[string]any
	if err := c.Get(context.Background(), "me", markerToken, q, &me); err != nil {
		t.Fatalf("Get(me) error: %v", err)
	}

	// One POST (CreateContainer).
	form := url.Values{"media_type": {"TEXT"}, "text": {"hello"}}
	var created map[string]any
	if err := c.Post(context.Background(), metafake.OneAccountID+"/threads", markerToken, nil, form, &created); err != nil {
		t.Fatalf("Post(threads) error: %v", err)
	}

	if len(rec.reqs) != 2 {
		t.Fatalf("recorded raw requests = %d, want 2", len(rec.reqs))
	}
	for i, req := range rec.reqs {
		if got := req.Header.Get("Authorization"); got != "Bearer "+markerToken {
			t.Errorf("req[%d] Authorization = %q, want %q", i, got, "Bearer "+markerToken)
		}
		rawURL := req.URL.String()
		if strings.Contains(rawURL, "access_token") {
			t.Errorf("req[%d] URL contains access_token: %q", i, rawURL)
		}
		if strings.Contains(rawURL, markerToken) {
			t.Errorf("req[%d] URL leaks token: %q", i, rawURL)
		}
	}

	wantTag := "Bearer " + metafake.TokenTag(markerToken)
	calls := mf.Inspect().Calls()
	if len(calls) != 2 {
		t.Fatalf("metafake calls = %d, want 2", len(calls))
	}
	for i, call := range calls {
		if got := call.Header.Get("Authorization"); got != wantTag {
			t.Errorf("call[%d] Authorization = %q, want %q", i, got, wantTag)
		}
		if call.Query.Has("access_token") {
			t.Errorf("call[%d] query contains access_token: %v", i, call.Query)
		}
	}
}

// T-04-01-3
// NFR-QUO-3, NFR-REL-3
func TestFlow_GraphRead_Status5xx_SucceedsOnThirdAttempt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mf := metafake.New(t)
		mf.Seed("one-account")
		mf.Faults().Add(metafake.Fault{Kind: metafake.Status5xx, Endpoint: "me", Times: 2})
		c := newTestClient(mf, "")

		var out map[string]any
		if err := c.Get(context.Background(), "me", metafake.OneAccountToken, nil, &out); err != nil {
			t.Fatalf("Get(me) expected success on 3rd attempt, got: %v", err)
		}
		calls := mf.Inspect().Calls()
		if len(calls) != 3 {
			t.Fatalf("calls = %d, want 3", len(calls))
		}
		d1 := calls[1].At.Sub(calls[0].At)
		d2 := calls[2].At.Sub(calls[1].At)
		if d1 != 1*time.Second {
			t.Errorf("backoff[0] = %v, want 1s", d1)
		}
		if d2 != 2*time.Second {
			t.Errorf("backoff[1] = %v, want 2s", d2)
		}
	})
}

// T-04-01-4
// NFR-QUO-3, NFR-REL-3
func TestFlow_GraphRead_Status5xx_GivesUpAfterThree(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mf := metafake.New(t)
		mf.Seed("one-account")
		mf.Faults().Add(metafake.Fault{Kind: metafake.Status5xx, Endpoint: "me", Times: 3})
		c := newTestClient(mf, "")

		var out map[string]any
		err := c.Get(context.Background(), "me", metafake.OneAccountToken, nil, &out)
		if err == nil {
			t.Fatal("Get(me) succeeded, want error")
		}
		e, ok := errs.As(err)
		if !ok {
			t.Fatalf("err = %T, want *errs.Error", err)
		}
		if e.Code != errs.CodeUnavailable {
			t.Errorf("Code = %q, want %q", e.Code, errs.CodeUnavailable)
		}
		if !e.Retryable {
			t.Errorf("Retryable = false, want true")
		}
		if got := len(mf.Inspect().Calls()); got != 3 {
			t.Errorf("calls = %d, want 3", got)
		}
	})
}

// T-04-01-5
// NFR-QUO-3
func TestFlow_GraphRead_RateLimit_RetryableWithHint(t *testing.T) {
	for _, code := range []int{4, 17, 32, 613} {
		t.Run("code_"+strconv.Itoa(code), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				mf := metafake.New(t)
				mf.Seed("one-account")
				mf.Faults().Add(metafake.Fault{Kind: metafake.RateLimit, Endpoint: "me", Code: code, Times: 5})
				c := newTestClient(mf, "")

				var out map[string]any
				err := c.Get(context.Background(), "me", metafake.OneAccountToken, nil, &out)
				if err == nil {
					t.Fatalf("code %d: expected error, got nil", code)
				}
				e, ok := errs.As(err)
				if !ok {
					t.Fatalf("code %d: err = %T, want *errs.Error", code, err)
				}
				if e.Code != errs.CodeRateLimited {
					t.Errorf("code %d: Code = %q, want %q", code, e.Code, errs.CodeRateLimited)
				}
				if e.Category != errs.CategoryQuota {
					t.Errorf("code %d: Category = %q, want %q", code, e.Category, errs.CategoryQuota)
				}
				if !e.Retryable {
					t.Errorf("code %d: Retryable = false, want true", code)
				}
				if strings.TrimSpace(e.Hint) == "" {
					t.Errorf("code %d: Hint is empty", code)
				}
				retryAfter, _ := e.Details["retry_after_s"].(int)
				if retryAfter <= 0 {
					t.Errorf("code %d: details.retry_after_s = %v, want > 0", code, e.Details["retry_after_s"])
				}
				if calls := len(mf.Inspect().Calls()); calls == 0 || calls > 3 {
					t.Errorf("code %d: calls = %d, want 1..3", code, calls)
				}
			})
		})
	}
}

// T-04-01-6
// NFR-REL-3
func TestFlow_GraphWrite_FaultNoRetry(t *testing.T) {
	cases := []struct {
		name     string
		endpoint string
		fault    metafake.FaultKind
		run      func(t *testing.T, mf *metafake.Fake, c *graph.Client) error
	}{
		{
			name:     "threads_create_5xx",
			endpoint: "threads_create",
			fault:    metafake.Status5xx,
			run: func(t *testing.T, mf *metafake.Fake, c *graph.Client) error {
				form := url.Values{"media_type": {"TEXT"}, "text": {"hello"}}
				return c.Post(context.Background(), metafake.OneAccountID+"/threads", metafake.OneAccountToken, nil, form, nil)
			},
		},
		{
			name:     "threads_publish_5xx",
			endpoint: "threads_publish",
			fault:    metafake.Status5xx,
			run: func(t *testing.T, mf *metafake.Fake, c *graph.Client) error {
				form := url.Values{"creation_id": {"17900000000000001"}}
				return c.Post(context.Background(), metafake.OneAccountID+"/threads_publish", metafake.OneAccountToken, nil, form, nil)
			},
		},
		{
			name:     "threads_publish_timeout",
			endpoint: "threads_publish",
			fault:    metafake.Timeout,
			run: func(t *testing.T, mf *metafake.Fake, c *graph.Client) error {
				ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
				defer cancel()
				form := url.Values{"creation_id": {"17900000000000001"}}
				return c.Post(ctx, metafake.OneAccountID+"/threads_publish", metafake.OneAccountToken, nil, form, nil)
			},
		},
		{
			name:     "delete_5xx",
			endpoint: "delete",
			fault:    metafake.Status5xx,
			run: func(t *testing.T, mf *metafake.Fake, c *graph.Client) error {
				return c.Delete(context.Background(), "18000000000000001", metafake.OneAccountToken, nil, nil)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				mf := metafake.New(t)
				mf.Seed("one-account")
				mf.Faults().Add(metafake.Fault{Kind: tc.fault, Endpoint: tc.endpoint, Times: 1})
				c := newTestClient(mf, "")

				err := tc.run(t, mf, c)
				if err == nil {
					t.Fatalf("%s: expected error, got nil", tc.name)
				}
				count := 0
				for _, call := range mf.Inspect().Calls() {
					if call.Endpoint == tc.endpoint {
						count++
					}
				}
				if count != 1 {
					t.Errorf("%s: recorded %d calls to %q, want 1", tc.name, count, tc.endpoint)
				}
			})
		})
	}
}

// T-04-01-7
// NFR-REL-3
func TestFlow_GraphContainerStatus_RetriedAsRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mf := metafake.New(t)
		mf.Seed("one-account")
		c := newTestClient(mf, "")

		var created struct {
			ID string `json:"id"`
		}
		form := url.Values{"media_type": {"TEXT"}, "text": {"hello"}}
		if err := c.Post(context.Background(), metafake.OneAccountID+"/threads", metafake.OneAccountToken, nil, form, &created); err != nil {
			t.Fatalf("create container: %v", err)
		}

		mf.Faults().Add(metafake.Fault{Kind: metafake.Status5xx, Endpoint: "container_status", Times: 2})
		var status struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		}
		if err := c.Get(context.Background(), created.ID, metafake.OneAccountToken, url.Values{"fields": {"id,status"}}, &status); err != nil {
			t.Fatalf("container status expected success on 3rd attempt, got: %v", err)
		}
		if status.ID != created.ID {
			t.Errorf("status.ID = %q, want %q", status.ID, created.ID)
		}
		statusCalls := 0
		for _, call := range mf.Inspect().Calls() {
			if call.Endpoint == "container_status" {
				statusCalls++
			}
		}
		if statusCalls != 3 {
			t.Errorf("container_status calls = %d, want 3", statusCalls)
		}
	})
}

type funcDoer func(req *http.Request) (*http.Response, error)

func (f funcDoer) Do(req *http.Request) (*http.Response, error) { return f(req) }

func expectedProof(secret, token string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(token))
	return hex.EncodeToString(mac.Sum(nil))
}

// STORY-24-01: appsecret_proof HMAC-SHA256 signing across GET/POST/DELETE and redaction.
func TestFlow_GraphAppSecretProof_AttachedAndRedacted(t *testing.T) {
	const (
		secret = "test_meta_app_secret_987654321"
		token  = "test_bearer_token_abcdef"
	)
	wantProof := expectedProof(secret, token)

	t.Run("static_app_secret_all_methods", func(t *testing.T) {
		var seen []*http.Request
		c := &graph.Client{
			Doer: funcDoer(func(req *http.Request) (*http.Response, error) {
				seen = append(seen, req.Clone(req.Context()))
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(bytes.NewBufferString(`{"ok":true}`)),
				}, nil
			}),
			AppSecret: secret,
			Clock:     clock.Real{},
		}

		var out map[string]any
		if err := c.Get(context.Background(), "me", token, url.Values{"fields": {"id"}}, &out); err != nil {
			t.Fatalf("Get: %v", err)
		}
		if err := c.Post(context.Background(), "123/media", token, nil, url.Values{"media_type": {"IMAGE"}}, &out); err != nil {
			t.Fatalf("Post: %v", err)
		}
		if err := c.Delete(context.Background(), "456", token, nil, &out); err != nil {
			t.Fatalf("Delete: %v", err)
		}

		if len(seen) != 3 {
			t.Fatalf("seen = %d, want 3", len(seen))
		}
		for i, req := range seen {
			got := req.URL.Query().Get("appsecret_proof")
			if got != wantProof {
				t.Errorf("req[%d] (%s) appsecret_proof = %q, want %q", i, req.Method, got, wantProof)
			}
		}
	})

	t.Run("dynamic_app_secret_func", func(t *testing.T) {
		var gotProof string
		c := &graph.Client{
			Doer: funcDoer(func(req *http.Request) (*http.Response, error) {
				gotProof = req.URL.Query().Get("appsecret_proof")
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(bytes.NewBufferString(`{"ok":true}`)),
				}, nil
			}),
			AppSecretFunc: func() string { return secret },
			Clock:         clock.Real{},
		}
		if err := c.Get(context.Background(), "me", token, nil, nil); err != nil {
			t.Fatalf("Get: %v", err)
		}
		if gotProof != wantProof {
			t.Errorf("appsecret_proof = %q, want %q", gotProof, wantProof)
		}
	})

	t.Run("omitted_without_secret_or_token", func(t *testing.T) {
		var gotQuery url.Values
		doer := funcDoer(func(req *http.Request) (*http.Response, error) {
			gotQuery = req.URL.Query()
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(bytes.NewBufferString(`{"ok":true}`)),
			}, nil
		})

		cNoSecret := &graph.Client{Doer: doer, Clock: clock.Real{}}
		if err := cNoSecret.Get(context.Background(), "me", token, nil, nil); err != nil {
			t.Fatalf("Get no secret: %v", err)
		}
		if gotQuery.Has("appsecret_proof") {
			t.Errorf("expected no appsecret_proof without secret, got %v", gotQuery)
		}

		cNoToken := &graph.Client{Doer: doer, AppSecret: secret, Clock: clock.Real{}}
		if err := cNoToken.Get(context.Background(), "me", "", nil, nil); err != nil {
			t.Fatalf("Get no token: %v", err)
		}
		if gotQuery.Has("appsecret_proof") {
			t.Errorf("expected no appsecret_proof without token, got %v", gotQuery)
		}
	})

	t.Run("transport_error_redacts_proof_and_secret", func(t *testing.T) {
		c := &graph.Client{
			Doer: funcDoer(func(req *http.Request) (*http.Response, error) {
				return nil, &url.Error{Op: "Get", URL: req.URL.String(), Err: errors.New("dial tcp: refused")}
			}),
			AppSecret: secret,
			Policy:    &graph.RetryPolicy{AllowedMethods: []string{http.MethodGet}, MaxAttempts: 1},
			Clock:     clock.Real{},
		}
		err := c.Get(context.Background(), "me", token, nil, nil)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		msg := err.Error()
		if strings.Contains(msg, wantProof) {
			t.Errorf("error leaked appsecret_proof: %s", msg)
		}
		if strings.Contains(msg, secret) {
			t.Errorf("error leaked app_secret: %s", msg)
		}
	})
}

// STORY-24-02: Safe container-create retry for transient subcode 2207032 (5s backoff, max 3 attempts).
func TestFlow_GraphContainerCreate_Subcode2207032_SafeRetry(t *testing.T) {
	body2207032 := `{"error":{"message":"Failed to create container transiently","type":"OAuthException","code":9007,"error_subcode":2207032,"fbtrace_id":"T_2207032"}}`

	for _, endpoint := range []string{"17841400000000001/media", "17841400000000001/threads"} {
		t.Run("retry_succeeds_on_3rd_"+endpoint, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var calls atomic.Int32
				var timestamps []time.Time
				c := &graph.Client{
					Doer: funcDoer(func(req *http.Request) (*http.Response, error) {
						n := calls.Add(1)
						timestamps = append(timestamps, time.Now())
						if n < 3 {
							return &http.Response{
								StatusCode: http.StatusBadRequest,
								Header:     http.Header{"Content-Type": {"application/json"}},
								Body:       io.NopCloser(bytes.NewBufferString(body2207032)),
							}, nil
						}
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": {"application/json"}},
							Body:       io.NopCloser(bytes.NewBufferString(`{"id":"cid_ok_3"}`)),
						}, nil
					}),
					Clock: clock.Real{},
				}

				var out struct {
					ID string `json:"id"`
				}
				if err := c.Post(context.Background(), endpoint, "tok", nil, url.Values{"media_type": {"IMAGE"}}, &out); err != nil {
					t.Fatalf("Post(%s) expected success on 3rd attempt, got: %v", endpoint, err)
				}
				if out.ID != "cid_ok_3" {
					t.Errorf("ID = %q, want cid_ok_3", out.ID)
				}
				if got := calls.Load(); got != 3 {
					t.Fatalf("calls = %d, want 3", got)
				}
				if d1 := timestamps[1].Sub(timestamps[0]); d1 != 5*time.Second {
					t.Errorf("backoff[0] = %v, want 5s", d1)
				}
				if d2 := timestamps[2].Sub(timestamps[1]); d2 != 5*time.Second {
					t.Errorf("backoff[1] = %v, want 5s", d2)
				}
			})
		})
	}

	for _, endpoint := range []string{"17841400000000001/media_publish", "17841400000000001/threads_publish"} {
		t.Run("never_retries_publish_"+endpoint, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var calls atomic.Int32
				c := &graph.Client{
					Doer: funcDoer(func(req *http.Request) (*http.Response, error) {
						calls.Add(1)
						return &http.Response{
							StatusCode: http.StatusBadRequest,
							Header:     http.Header{"Content-Type": {"application/json"}},
							Body:       io.NopCloser(bytes.NewBufferString(body2207032)),
						}, nil
					}),
					Clock: clock.Real{},
				}

				err := c.Post(context.Background(), endpoint, "tok", nil, url.Values{"creation_id": {"cid_1"}}, nil)
				if err == nil {
					t.Fatalf("Post(%s) expected error, got nil", endpoint)
				}
				de, ok := errs.As(err)
				if !ok || de.Code != errs.CodeUnavailable {
					t.Fatalf("err = %v, want errs.CodeUnavailable", err)
				}
				if got := calls.Load(); got != 1 {
					t.Errorf("Post(%s) calls = %d, want 1 (NEVER retry publish)", endpoint, got)
				}
			})
		})
	}
}

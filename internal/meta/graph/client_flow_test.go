package graph_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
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

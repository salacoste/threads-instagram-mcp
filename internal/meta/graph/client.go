// Package graph implements the Meta Graph HTTP client, version pinning,
// data-driven retry policy, and error classification table (STORY-04-01).
package graph

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

const (
	// DefaultBaseURL is the allowlisted Threads Graph API base URL (R3).
	DefaultBaseURL = "https://graph.threads.net"
	// DefaultVersion is the pinned default Threads Graph API version (NFR-COMP-5).
	DefaultVersion = "v1.0"

	maxResponseBodyBytes = 10 << 20 // 10 MiB safety cap
)

// Doer executes an HTTP request. Production code injects an *http.Client;
// tests inject a metafake RoundTripper wrapped in an *http.Client.
type Doer interface {
	Do(req *http.Request) (*http.Response, error)
}

// Client is the single Meta Graph API transport.
type Client struct {
	Doer    Doer
	BaseURL string
	Version string
	Clock   clock.Clock
	Policy  *RetryPolicy
}

func (c *Client) baseURL() string {
	if c != nil && strings.TrimSpace(c.BaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	}
	return DefaultBaseURL
}

func (c *Client) version() string {
	if c != nil && strings.TrimSpace(c.Version) != "" {
		return strings.Trim(strings.TrimSpace(c.Version), "/")
	}
	return DefaultVersion
}

func (c *Client) clk() clock.Clock {
	if c != nil && c.Clock != nil {
		return c.Clock
	}
	return clock.Real{}
}

func (c *Client) policy() RetryPolicy {
	if c != nil && c.Policy != nil {
		return *c.Policy
	}
	return DefaultRetryPolicy
}

// Get sends a GET request to /{version}/{endpoint} and decodes a 2xx JSON body into out.
func (c *Client) Get(ctx context.Context, endpoint, token string, query url.Values, out any) error {
	return c.Do(ctx, http.MethodGet, endpoint, token, query, nil, out)
}

// Post sends a POST request to /{version}/{endpoint} with optional query and form body.
// Non-GET requests are never retried by Client.
func (c *Client) Post(ctx context.Context, endpoint, token string, query, form url.Values, out any) error {
	return c.Do(ctx, http.MethodPost, endpoint, token, query, form, out)
}

// PostJSON sends a POST request to /{version}/{endpoint} with a JSON request body.
// Non-GET requests are never retried by Client.
func (c *Client) PostJSON(ctx context.Context, endpoint, token string, query url.Values, payload any, out any) error {
	if c == nil || c.Doer == nil {
		return errs.New(errs.CodeInternal, "graph client Doer is nil")
	}
	var bodyBytes []byte
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return errs.New(errs.CodeInternal, fmt.Sprintf("marshal graph json body: %v", err))
		}
		bodyBytes = b
	}
	return c.doBody(ctx, http.MethodPost, endpoint, token, query, "application/json", bodyBytes, out)
}

// Delete sends a DELETE request to /{version}/{endpoint}.
// Non-GET requests are never retried by Client.
func (c *Client) Delete(ctx context.Context, endpoint, token string, query url.Values, out any) error {
	return c.Do(ctx, http.MethodDelete, endpoint, token, query, nil, out)
}

// Do executes a Meta Graph API request with version pinning, Bearer header auth,
// data-driven retry policy for GET calls, and table-driven error classification.
func (c *Client) Do(ctx context.Context, method, endpoint, token string, query, form url.Values, out any) error {
	var (
		contentType string
		bodyBytes   []byte
	)
	if len(form) > 0 {
		contentType = "application/x-www-form-urlencoded"
		bodyBytes = []byte(form.Encode())
	}
	return c.doBody(ctx, method, endpoint, token, query, contentType, bodyBytes, out)
}

func (c *Client) doBody(ctx context.Context, method, endpoint, token string, query url.Values, contentType string, bodyBytes []byte, out any) error {
	if c == nil || c.Doer == nil {
		return errs.New(errs.CodeInternal, "graph client Doer is nil")
	}

	rawURL := c.buildURL(endpoint, query)
	pol := c.policy()
	attempts := pol.attemptsFor(method)
	clk := c.clk()

	var lastErr *errs.Error
	for attempt := 0; attempt < attempts; attempt++ {
		var bodyReader io.Reader
		if len(bodyBytes) > 0 {
			bodyReader = bytes.NewReader(bodyBytes)
		}
		req, err := http.NewRequestWithContext(ctx, method, rawURL, bodyReader)
		if err != nil {
			return errs.New(errs.CodeInternal, fmt.Sprintf("build graph request: %v", err))
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if contentType != "" && len(bodyBytes) > 0 {
			req.Header.Set("Content-Type", contentType)
		}
		req.Header.Set("Accept", "application/json")

		resp, err := c.Doer.Do(req)
		if err != nil {
			lastErr = errs.New(errs.CodeUnavailable, fmt.Sprintf("graph transport error: %v", err))
			if attempt+1 < attempts && pol.RetryOnErr && ctx.Err() == nil {
				if sleepErr := clk.Sleep(ctx, pol.delay(attempt, nil, clk.Now())); sleepErr != nil {
					return lastErr
				}
				continue
			}
			return lastErr
		}

		body, readErr := readResponseBody(resp)
		if readErr != nil {
			lastErr = errs.New(errs.CodeUnavailable, fmt.Sprintf("read graph response: %v", readErr))
			if attempt+1 < attempts && pol.RetryOnErr && ctx.Err() == nil {
				if sleepErr := clk.Sleep(ctx, pol.delay(attempt, resp.Header, clk.Now())); sleepErr != nil {
					return lastErr
				}
				continue
			}
			return lastErr
		}

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if out != nil && len(body) > 0 {
				if err := json.Unmarshal(body, out); err != nil {
					return errs.New(errs.CodeUpstreamError, fmt.Sprintf("decode graph response: %v", err),
						errs.WithUpstream(errs.UpstreamError{
							Code:    resp.StatusCode,
							Message: string(body),
						}),
					)
				}
			}
			return nil
		}

		lastErr = classifyResponse(resp.StatusCode, body, resp.Header, clk.Now())
		if attempt+1 < attempts && pol.shouldRetryResponse(resp.StatusCode, lastErr) && ctx.Err() == nil {
			delay := pol.delay(attempt, resp.Header, clk.Now())
			if sleepErr := clk.Sleep(ctx, delay); sleepErr != nil {
				return lastErr
			}
			continue
		}
		return lastErr
	}

	if lastErr != nil {
		return lastErr
	}
	return errs.New(errs.CodeUnavailable, "graph request failed")
}

func (c *Client) buildURL(endpoint string, query url.Values) string {
	ep := strings.TrimLeft(endpoint, "/")
	base := c.baseURL() + "/" + c.version()
	if ep != "" {
		base += "/" + ep
	}
	if len(query) == 0 {
		return base
	}
	// Never allow access_token in the URL query (I5, OQ-10).
	clean := make(url.Values, len(query))
	for k, vals := range query {
		if strings.EqualFold(k, "access_token") {
			continue
		}
		clean[k] = append([]string(nil), vals...)
	}
	if len(clean) == 0 {
		return base
	}
	return base + "?" + clean.Encode()
}

func readResponseBody(resp *http.Response) ([]byte, error) {
	if resp == nil || resp.Body == nil {
		return nil, nil
	}
	defer func() { _ = resp.Body.Close() }()
	return io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes))
}

package authserver

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/netguard"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const (
	// CIMDMaxBytes is the maximum permitted CIMD JSON document size (5 KiB).
	CIMDMaxBytes = 5 * 1024
	// CIMDTimeout is the HTTP fetch timeout for CIMD documents.
	CIMDTimeout = 5 * time.Second
	// CIMDDefaultTTL is the cache lifetime when Cache-Control: max-age is absent.
	CIMDDefaultTTL = time.Hour
	// CIMDMinTTL is the lower clamp for Cache-Control: max-age.
	CIMDMinTTL = 5 * time.Minute
	// CIMDMaxTTL is the upper clamp for Cache-Control: max-age.
	CIMDMaxTTL = 24 * time.Hour
)

// CIMDOption configures a CIMDFetcher.
type CIMDOption func(*CIMDFetcher)

// WithCIMDAudit attaches an audit.Log for recording oauth.cimd_rejected events.
func WithCIMDAudit(a *audit.Log) CIMDOption {
	return func(f *CIMDFetcher) { f.audit = a }
}

// CIMDFetcher resolves HTTPS Client ID Metadata Documents through an SSRF-guarded
// netguard *http.Client with SQLite TTL caching in oauth_clients (STORY-11-05 / FR-084 AC1).
type CIMDFetcher struct {
	hc    *http.Client
	db    *store.DB
	clk   clock.Clock
	audit *audit.Log
}

// NewCIMDFetcher constructs a CIMDFetcher. If hc is nil, a strict production netguard client
// (HTTPS-only, 0 redirects, 5 KiB + 1 byte cap, 5 s timeout) is created.
func NewCIMDFetcher(hc *http.Client, db *store.DB, clk clock.Clock, opts ...CIMDOption) *CIMDFetcher {
	if clk == nil {
		clk = clock.Real{}
	}
	if hc == nil {
		hc = NewCIMDHTTPClient()
	}
	f := &CIMDFetcher{
		hc:  hc,
		db:  db,
		clk: clk,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(f)
		}
	}
	return f
}

// NewCIMDHTTPClient returns a netguard-backed *http.Client configured with the CIMD SSRF policy
// (HTTPS only, 0 redirects, 5 KiB + 1 byte body cap, 5 s timeout) plus any extra netguard options.
func NewCIMDHTTPClient(extraOpts ...netguard.Option) *http.Client {
	pol := netguard.Policy{
		AllowHTTP:       false,
		MaxRedirects:    0,
		MaxRedirectsSet: true,
		MaxBytes:        CIMDMaxBytes + 1,
		Timeout:         CIMDTimeout,
	}
	return netguard.New(pol, extraOpts...)
}

// Resolve fetches (or serves from cache) the CIMD document at clientID.
func (f *CIMDFetcher) Resolve(ctx context.Context, clientID string) (Client, error) {
	if f == nil || f.hc == nil {
		return Client{}, ErrClientMetadataUnavailable
	}

	u, err := url.Parse(clientID)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Hostname() == "" || u.User != nil {
		f.auditReject(ctx, clientID, "client_metadata_blocked")
		return Client{}, ErrClientMetadataBlocked
	}

	now := f.clk.Now().UTC()
	if cached, ok := f.loadCache(ctx, clientID, now); ok {
		return cached, nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, clientID, nil)
	if err != nil {
		f.auditReject(ctx, clientID, "client_metadata_blocked")
		return Client{}, ErrClientMetadataBlocked
	}
	req.Header.Set("Accept", "application/json")

	resp, err := f.hc.Do(req)
	if err != nil {
		mapped := mapCIMDFetchError(err)
		f.auditReject(ctx, clientID, ClientErrorReason(mapped))
		return Client{}, mapped
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		f.auditReject(ctx, clientID, "client_metadata_blocked")
		return Client{}, ErrClientMetadataBlocked
	}
	if resp.StatusCode != http.StatusOK {
		f.auditReject(ctx, clientID, "client_metadata_unavailable")
		return Client{}, ErrClientMetadataUnavailable
	}

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, CIMDMaxBytes+1))
	if readErr != nil {
		mapped := mapCIMDFetchError(readErr)
		f.auditReject(ctx, clientID, ClientErrorReason(mapped))
		return Client{}, mapped
	}
	if len(body) > CIMDMaxBytes {
		f.auditReject(ctx, clientID, "client_metadata_too_large")
		return Client{}, ErrClientMetadataTooLarge
	}

	client, parseErr := ParseCIMD(clientID, body)
	if parseErr != nil {
		f.auditReject(ctx, clientID, ClientErrorReason(parseErr))
		return Client{}, parseErr
	}

	ttl := parseCacheControlTTL(resp.Header.Get("Cache-Control"))
	f.saveCache(ctx, client, now, now.Add(ttl))
	return client, nil
}

// ParseCIMD validates a raw CIMD JSON body against clientURL (STORY-11-05 AC3, AC4).
func ParseCIMD(clientURL string, body []byte) (Client, error) {
	if len(body) > CIMDMaxBytes {
		return Client{}, ErrClientMetadataTooLarge
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return Client{}, ErrClientMetadataInvalid
	}

	var doc struct {
		ClientID                string   `json:"client_id"`
		ClientName              string   `json:"client_name"`
		RedirectURIs            []string `json:"redirect_uris"`
		TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
	}
	if err := json.Unmarshal(trimmed, &doc); err != nil {
		return Client{}, ErrClientMetadataInvalid
	}
	if doc.ClientID != clientURL {
		return Client{}, ErrClientIDMismatch
	}
	if doc.TokenEndpointAuthMethod != "" && doc.TokenEndpointAuthMethod != "none" {
		return Client{}, ErrClientMetadataInvalid
	}
	if len(doc.RedirectURIs) == 0 {
		return Client{}, ErrClientMetadataInvalid
	}
	for _, uri := range doc.RedirectURIs {
		if err := ValidateRedirectURI(uri); err != nil {
			return Client{}, ErrClientMetadataInvalid
		}
	}
	return Client{
		ID:           doc.ClientID,
		Kind:         ClientKindCIMD,
		Name:         doc.ClientName,
		RedirectURIs: doc.RedirectURIs,
	}, nil
}

func mapCIMDFetchError(err error) error {
	if e, ok := errs.As(err); ok {
		if e.Code == errs.CodeURLBlocked {
			if reason, _ := e.Details["reason"].(string); reason == "too_large" {
				return ErrClientMetadataTooLarge
			}
			return ErrClientMetadataBlocked
		}
	}
	return ErrClientMetadataUnavailable
}

func parseCacheControlTTL(header string) time.Duration {
	if header == "" {
		return CIMDDefaultTTL
	}
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		if !strings.HasPrefix(strings.ToLower(part), "max-age=") {
			continue
		}
		valStr := strings.Trim(part[len("max-age="):], `" `)
		secs, err := strconv.ParseInt(valStr, 10, 64)
		if err != nil {
			continue
		}
		d := time.Duration(secs) * time.Second
		if d < CIMDMinTTL {
			return CIMDMinTTL
		}
		if d > CIMDMaxTTL {
			return CIMDMaxTTL
		}
		return d
	}
	return CIMDDefaultTTL
}

func (f *CIMDFetcher) loadCache(ctx context.Context, clientID string, now time.Time) (Client, bool) {
	if f.db == nil {
		return Client{}, false
	}
	var (
		metaJSON   string
		expiresStr string
	)
	err := f.db.SQL().QueryRowContext(ctx, `
		SELECT metadata_json, expires_at
		FROM oauth_clients
		WHERE client_id = ? AND kind = ?
	`, clientID, ClientKindCIMD).Scan(&metaJSON, &expiresStr)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return Client{}, false
		}
		return Client{}, false
	}
	expiresAt := parseTime(expiresStr)
	if expiresAt.IsZero() || !now.Before(expiresAt) {
		return Client{}, false
	}
	var rec clientMetaRecord
	if err := json.Unmarshal([]byte(metaJSON), &rec); err != nil {
		return Client{}, false
	}
	return Client{
		ID:           clientID,
		Kind:         ClientKindCIMD,
		Name:         rec.ClientName,
		RedirectURIs: rec.RedirectURIs,
	}, true
}

func (f *CIMDFetcher) saveCache(ctx context.Context, c Client, fetchedAt, expiresAt time.Time) {
	if f.db == nil {
		return
	}
	metaBytes, err := json.Marshal(clientMetaRecord{
		ClientID:                c.ID,
		ClientName:              c.Name,
		RedirectURIs:            c.RedirectURIs,
		TokenEndpointAuthMethod: "none",
	})
	if err != nil {
		return
	}
	_, _ = f.db.SQL().ExecContext(ctx, `
		INSERT INTO oauth_clients (client_id, kind, metadata_json, fetched_at, expires_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(client_id) DO UPDATE SET
			kind = excluded.kind,
			metadata_json = excluded.metadata_json,
			fetched_at = excluded.fetched_at,
			expires_at = excluded.expires_at
	`, c.ID, ClientKindCIMD, string(metaBytes), formatTime(fetchedAt), formatTime(expiresAt))
}

func (f *CIMDFetcher) auditReject(ctx context.Context, clientID, reason string) {
	if f.audit == nil {
		return
	}
	_, _ = f.audit.Append(ctx, audit.Entry{
		Action: "oauth.cimd_rejected",
		Target: clientID,
		Detail: map[string]any{
			"reason": reason,
		},
	})
}

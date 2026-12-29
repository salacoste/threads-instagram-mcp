package authserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const (
	ClientKindCIMD         = "cimd"
	ClientKindDCR          = "dcr"
	ClientKindStatelessDCR = "stateless_dcr"
	ClientKindStatic       = "static"
)

var (
	// ErrClientMetadataBlocked indicates a CIMD fetch was blocked by SSRF or scheme/redirect policy.
	ErrClientMetadataBlocked = errors.New("client_metadata_blocked")
	// ErrClientMetadataTooLarge indicates a CIMD document exceeded the 5 KiB limit.
	ErrClientMetadataTooLarge = errors.New("client_metadata_too_large")
	// ErrClientIDMismatch indicates a CIMD document's client_id did not equal its fetch URL.
	ErrClientIDMismatch = errors.New("client_id_mismatch")
	// ErrClientMetadataInvalid indicates malformed or invalid CIMD metadata.
	ErrClientMetadataInvalid = errors.New("client_metadata_invalid")
	// ErrClientMetadataUnavailable indicates the CIMD server failed and no valid cache entry exists.
	ErrClientMetadataUnavailable = errors.New("client_metadata_unavailable")
	// ErrClientNotFound indicates an unknown client_id.
	ErrClientNotFound = errors.New("invalid_client")
)

// Client is a resolved OAuth 2.1 public client.
type Client struct {
	ID           string   `json:"client_id"`
	Kind         string   `json:"kind,omitempty"`
	Name         string   `json:"client_name,omitempty"`
	RedirectURIs []string `json:"redirect_uris"`
}

// HasRedirectURI reports whether uri is an exact string match in c.RedirectURIs.
func (c Client) HasRedirectURI(uri string) bool {
	if uri == "" {
		return false
	}
	for _, allowed := range c.RedirectURIs {
		if allowed == uri {
			return true
		}
	}
	return false
}

// ClientResolver resolves an OAuth client_id from CIMD, DCR, or static registration.
type ClientResolver interface {
	Resolve(ctx context.Context, clientID string) (Client, error)
}

// ClientErrorReason maps a ClientResolver error to a stable machine-readable reason code.
func ClientErrorReason(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrClientMetadataBlocked):
		return "client_metadata_blocked"
	case errors.Is(err, ErrClientMetadataTooLarge):
		return "client_metadata_too_large"
	case errors.Is(err, ErrClientIDMismatch):
		return "client_id_mismatch"
	case errors.Is(err, ErrClientMetadataInvalid):
		return "client_metadata_invalid"
	case errors.Is(err, ErrClientMetadataUnavailable):
		return "client_metadata_unavailable"
	default:
		return "invalid_client"
	}
}

// ValidateRedirectURI enforces OAuth 2.1 / RFC 8252 redirect URI rules:
// absolute URL, no fragment, no userinfo, and either https:// with a non-empty host
// OR http:// strictly on loopback (127.0.0.1, localhost, [::1]).
func ValidateRedirectURI(raw string) error {
	if strings.TrimSpace(raw) == "" || raw != strings.TrimSpace(raw) {
		return errors.New("redirect_uri must not be empty or contain surrounding whitespace")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid redirect_uri: %w", err)
	}
	if u.Fragment != "" {
		return errors.New("redirect_uri must not contain a fragment")
	}
	if u.User != nil {
		return errors.New("redirect_uri must not contain credentials")
	}
	host := u.Hostname()
	if host == "" {
		return errors.New("redirect_uri host is required")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		if strings.EqualFold(host, "localhost") {
			return nil
		}
		if ip, err := netip.ParseAddr(host); err == nil && ip.IsLoopback() {
			return nil
		}
		return errors.New("http redirect_uri is only permitted for loopback addresses")
	default:
		return fmt.Errorf("unsupported redirect_uri scheme %q", u.Scheme)
	}
}

type compositeClientResolver struct {
	cimd               *CIMDFetcher
	db                 *store.DB
	statelessDCRSecret []byte
	clk                clock.Clock
}

// ClientResolverOption configures optional ClientResolver capabilities.
type ClientResolverOption func(*compositeClientResolver)

// WithStatelessDCR enables verification of HMAC-SHA256 stateless DCR client IDs (sdcr1.*).
func WithStatelessDCR(secret []byte, clk clock.Clock) ClientResolverOption {
	secretCopy := append([]byte(nil), secret...)
	return func(r *compositeClientResolver) {
		r.statelessDCRSecret = secretCopy
		if clk != nil {
			r.clk = clk
		}
	}
}

// NewClientResolver returns a ClientResolver that resolves https:// (and rejects http://)
// URLs via CIMDFetcher, optionally verifies stateless HMAC-SHA256 DCR client IDs (sdcr1.*),
// and resolves non-URL client IDs from oauth_clients (dcr/static).
func NewClientResolver(cimd *CIMDFetcher, db *store.DB, opts ...ClientResolverOption) ClientResolver {
	r := &compositeClientResolver{
		cimd: cimd,
		db:   db,
		clk:  clock.Real{},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	return r
}

func (r *compositeClientResolver) Resolve(ctx context.Context, clientID string) (Client, error) {
	if clientID == "" {
		return Client{}, ErrClientNotFound
	}
	if len(r.statelessDCRSecret) > 0 && strings.HasPrefix(clientID, StatelessDCRPrefix) {
		clk := r.clk
		if clk == nil {
			clk = clock.Real{}
		}
		return VerifyStatelessDCRClientID(r.statelessDCRSecret, clientID, clk.Now().UTC())
	}
	lower := strings.ToLower(clientID)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
		if r.cimd == nil {
			return Client{}, ErrClientMetadataUnavailable
		}
		return r.cimd.Resolve(ctx, clientID)
	}
	if r.db == nil {
		return Client{}, ErrClientNotFound
	}
	return lookupStoredClient(ctx, r.db, clientID)
}

type statelessDCRWrapper struct {
	secret   []byte
	clk      clock.Clock
	fallback ClientResolver
}

func (w *statelessDCRWrapper) Resolve(ctx context.Context, clientID string) (Client, error) {
	if strings.HasPrefix(clientID, StatelessDCRPrefix) {
		clk := w.clk
		if clk == nil {
			clk = clock.Real{}
		}
		return VerifyStatelessDCRClientID(w.secret, clientID, clk.Now().UTC())
	}
	if w.fallback == nil {
		return Client{}, ErrClientNotFound
	}
	return w.fallback.Resolve(ctx, clientID)
}

func lookupStoredClient(ctx context.Context, db *store.DB, clientID string) (Client, error) {
	var (
		kind     string
		metaJSON string
	)
	err := db.SQL().QueryRowContext(ctx, `
		SELECT kind, metadata_json
		FROM oauth_clients
		WHERE client_id = ? AND kind IN (?, ?)
	`, clientID, ClientKindDCR, ClientKindStatic).Scan(&kind, &metaJSON)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Client{}, ErrClientNotFound
		}
		return Client{}, fmt.Errorf("authserver: lookup client %q: %w", clientID, err)
	}

	var stored clientMetaRecord
	if err := json.Unmarshal([]byte(metaJSON), &stored); err != nil {
		return Client{}, fmt.Errorf("authserver: decode client metadata %q: %w", clientID, err)
	}
	return Client{
		ID:           clientID,
		Kind:         kind,
		Name:         stored.ClientName,
		RedirectURIs: stored.RedirectURIs,
	}, nil
}

type clientMetaRecord struct {
	ClientID                string   `json:"client_id"`
	ClientName              string   `json:"client_name,omitempty"`
	RedirectURIs            []string `json:"redirect_uris"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method,omitempty"`
}

// RegisterStaticClient persists a pre-configured static OAuth client in oauth_clients.
func RegisterStaticClient(ctx context.Context, db *store.DB, clk clock.Clock, c Client) error {
	if db == nil {
		return errors.New("authserver: nil db")
	}
	if strings.TrimSpace(c.ID) == "" {
		return errors.New("authserver: client_id is required")
	}
	if len(c.RedirectURIs) == 0 {
		return errors.New("authserver: at least one redirect_uri is required")
	}
	for _, uri := range c.RedirectURIs {
		if err := ValidateRedirectURI(uri); err != nil {
			return err
		}
	}
	if clk == nil {
		clk = clock.Real{}
	}
	metaBytes, err := json.Marshal(clientMetaRecord{
		ClientID:                c.ID,
		ClientName:              c.Name,
		RedirectURIs:            c.RedirectURIs,
		TokenEndpointAuthMethod: "none",
	})
	if err != nil {
		return fmt.Errorf("authserver: marshal static client: %w", err)
	}
	nowStr := formatTime(clk.Now().UTC())
	_, err = db.SQL().ExecContext(ctx, `
		INSERT INTO oauth_clients (client_id, kind, metadata_json, fetched_at, expires_at)
		VALUES (?, ?, ?, ?, '')
		ON CONFLICT(client_id) DO UPDATE SET
			kind = excluded.kind,
			metadata_json = excluded.metadata_json,
			fetched_at = excluded.fetched_at,
			expires_at = ''
	`, c.ID, ClientKindStatic, string(metaBytes), nowStr)
	if err != nil {
		return fmt.Errorf("authserver: save static client: %w", err)
	}
	return nil
}

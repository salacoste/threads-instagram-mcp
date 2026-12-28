package media

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

const (
	// S3URLModePresigned issues SigV4 presigned GET URLs (default per OQ-04).
	S3URLModePresigned = "presigned"
	// S3URLModePublic issues unsigned object URLs backed by prefix public-read + 1-day lifecycle.
	S3URLModePublic = "public"

	// S3PathStyleAuto selects virtual-hosted vs path-style from the endpoint profile.
	S3PathStyleAuto = "auto"
	// S3PathStyleOn forces /{bucket}/{key}.
	S3PathStyleOn = "on"
	// S3PathStyleOff forces {bucket}.{host}/{key}.
	S3PathStyleOff = "off"

	// MinPresignTTL is the minimum presigned URL lifetime (STORY-06-03 AC3).
	MinPresignTTL = time.Hour
	// MaxPresignTTL is the AWS SigV4 maximum presigned URL lifetime (7 days).
	MaxPresignTTL = 7 * 24 * time.Hour
	// DefaultPublicTTL is the local staged_media TTL in public mode (matches 1-day lifecycle).
	DefaultPublicTTL = 24 * time.Hour

	s3LifecycleRuleID = "threadsmcp-media-expire"
	s3LifecyclePrefix = "m/"
	s3LifecycleDays   = 1
)

// S3Config configures S3Host (AWS S3, Cloudflare R2, MinIO, or any S3-compatible endpoint).
type S3Config struct {
	Endpoint     string
	Bucket       string
	Region       string
	AccessKey    string
	SecretKey    string
	URLMode      string        // "presigned" (default) | "public"
	PathStyle    string        // "auto" (default) | "on" | "off"
	PresignTTL   time.Duration // default 1h, minimum 1h
	PublicTTL    time.Duration // default 24h
	InsecureHTTP bool          // allow http:// endpoint (tests/local MinIO)
	HTTPClient   *http.Client  // explicit client; never http.DefaultClient
	Clock        clock.Clock   // explicit clock; defaults to clock.Real{}
	Logger       *slog.Logger  // optional structured logger
}

// ResolveS3Config validates cfg and applies endpoint profiles (AWS, R2, MinIO)
// and defaults (URLMode="presigned", PresignTTL=1h, PublicTTL=24h).
func ResolveS3Config(cfg S3Config) (S3Config, error) {
	out := cfg
	out.Endpoint = strings.TrimSpace(out.Endpoint)
	out.Bucket = strings.TrimSpace(out.Bucket)
	out.Region = strings.TrimSpace(out.Region)
	out.URLMode = strings.ToLower(strings.TrimSpace(out.URLMode))
	out.PathStyle = strings.ToLower(strings.TrimSpace(out.PathStyle))

	if out.Endpoint == "" {
		return S3Config{}, errs.InvalidArgument("s3_endpoint", "s3 endpoint is required")
	}
	if out.Bucket == "" {
		return S3Config{}, errs.InvalidArgument("s3_bucket", "s3 bucket is required")
	}

	if out.URLMode == "" {
		out.URLMode = S3URLModePresigned
	}
	switch out.URLMode {
	case S3URLModePresigned, S3URLModePublic:
	default:
		return S3Config{}, errs.InvalidArgument("media_url", fmt.Sprintf("unsupported S3 URL mode %q (want presigned or public)", out.URLMode))
	}

	if out.PresignTTL == 0 {
		out.PresignTTL = MinPresignTTL
	} else if out.PresignTTL < MinPresignTTL || out.PresignTTL > MaxPresignTTL {
		return S3Config{}, errs.InvalidArgument("presign_ttl", fmt.Sprintf("presign_ttl must be between %s and %s", MinPresignTTL, MaxPresignTTL))
	}
	if out.PublicTTL == 0 {
		out.PublicTTL = DefaultPublicTTL
	}

	host := endpointHost(out.Endpoint)
	lowerHost := strings.ToLower(host)
	isR2 := strings.HasSuffix(lowerHost, ".r2.cloudflarestorage.com")
	isAWS := strings.HasSuffix(lowerHost, ".amazonaws.com")

	if out.Region == "" {
		switch {
		case isR2:
			out.Region = "auto"
		case isAWS:
			out.Region = inferAWSRegion(lowerHost)
		default:
			out.Region = "us-east-1"
		}
	}

	switch out.PathStyle {
	case "", S3PathStyleAuto:
		if isR2 || isAWS {
			out.PathStyle = S3PathStyleOff
		} else {
			out.PathStyle = S3PathStyleOn
		}
	case S3PathStyleOn, S3PathStyleOff:
	default:
		return S3Config{}, errs.InvalidArgument("s3_path_style", fmt.Sprintf("invalid path style %q (want auto, on, or off)", out.PathStyle))
	}

	if out.Clock == nil {
		out.Clock = clock.Real{}
	}
	return out, nil
}

func endpointHost(raw string) string {
	if strings.Contains(raw, "://") {
		if u, err := url.Parse(raw); err == nil && u.Host != "" {
			return u.Host
		}
	}
	return strings.TrimRight(raw, "/")
}

func inferAWSRegion(lowerHost string) string {
	// e.g. s3.eu-west-1.amazonaws.com or s3-us-west-2.amazonaws.com
	parts := strings.Split(lowerHost, ".")
	if len(parts) >= 4 && parts[0] == "s3" && parts[1] != "amazonaws" {
		return parts[1]
	}
	return "us-east-1"
}

// S3Host implements MediaHost using pure-stdlib AWS SigV4 (no external S3 SDK).
type S3Host struct {
	cfg      S3Config
	scheme   string
	host     string
	client   *http.Client
	clk      clock.Clock
	logger   *slog.Logger
	pathStyl bool
}

var (
	_ MediaHost      = (*S3Host)(nil)
	_ hostPolicyInfo = (*S3Host)(nil)
)

// NewS3Host constructs an S3Host after resolving endpoint profiles and defaults.
func NewS3Host(cfg S3Config) (*S3Host, error) {
	resolved, err := ResolveS3Config(cfg)
	if err != nil {
		return nil, err
	}

	scheme := "https"
	host := resolved.Endpoint
	if strings.Contains(resolved.Endpoint, "://") {
		u, err := url.Parse(resolved.Endpoint)
		if err != nil || u.Host == "" {
			return nil, errs.InvalidArgument("s3_endpoint", "invalid S3 endpoint URL")
		}
		scheme = strings.ToLower(u.Scheme)
		host = u.Host
	} else if resolved.InsecureHTTP {
		scheme = "http"
	}

	client := resolved.HTTPClient
	if client == nil {
		client = &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
			},
			Timeout: 60 * time.Second,
		}
	}

	return &S3Host{
		cfg:      resolved,
		scheme:   scheme,
		host:     host,
		client:   client,
		clk:      resolved.Clock,
		logger:   resolved.Logger,
		pathStyl: resolved.PathStyle == S3PathStyleOn,
	}, nil
}

// Name implements MediaHost.
func (h *S3Host) Name() string { return "s3" }

// Config returns the resolved S3Config (with credentials redacted).
func (h *S3Host) Config() S3Config {
	cp := h.cfg
	cp.AccessKey = ""
	cp.SecretKey = ""
	return cp
}

// URLMode returns "presigned" or "public".
func (h *S3Host) URLMode() string { return h.cfg.URLMode }

// DefaultTTL returns the host TTL for the configured URLMode.
func (h *S3Host) DefaultTTL() time.Duration {
	if h.cfg.URLMode == S3URLModePublic {
		return h.cfg.PublicTTL
	}
	return h.cfg.PresignTTL
}

// DefaultDownloadsLeft returns 0 (S3Host does not track downloads_left).
func (h *S3Host) DefaultDownloadsLeft() int { return 0 }

// Put uploads data under key with Content-Type and returns a presigned or public URL.
func (h *S3Host) Put(ctx context.Context, key, contentType string, data []byte, ttl time.Duration) (string, error) {
	if key == "" {
		var err error
		key, err = GenerateS3Key(h.clk.Now().UTC(), ExtForContentType(contentType))
		if err != nil {
			return "", err
		}
	}
	if h.cfg.URLMode == S3URLModePresigned {
		if ttl == 0 {
			ttl = h.cfg.PresignTTL
		} else if ttl < MinPresignTTL || ttl > MaxPresignTTL {
			return "", errs.InvalidArgument("presign_ttl", fmt.Sprintf("presign_ttl must be between %s and %s", MinPresignTTL, MaxPresignTTL))
		}
	}

	reqHost, reqPath := h.objectHostAndPath(key)
	rawURL := fmt.Sprintf("%s://%s%s", h.scheme, reqHost, reqPath)

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, rawURL, bytes.NewReader(data))
	if err != nil {
		return "", h.wrapError("put object", 0, err.Error())
	}
	req.ContentLength = int64(len(data))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	h.signRequest(req, reqHost, reqPath, nil, data)

	resp, err := h.client.Do(req)
	if err != nil {
		return "", h.wrapError("put object", 0, err.Error())
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return "", h.wrapError("put object", resp.StatusCode, string(body))
	}

	if h.cfg.URLMode == S3URLModePublic {
		return rawURL, nil
	}
	return h.presignGetURL(key, ttl), nil
}

// Delete removes key from S3. Deleting a missing object (404) is idempotent and returns nil.
func (h *S3Host) Delete(ctx context.Context, key string) error {
	if strings.TrimSpace(key) == "" {
		return nil
	}
	reqHost, reqPath := h.objectHostAndPath(key)
	rawURL := fmt.Sprintf("%s://%s%s", h.scheme, reqHost, reqPath)

	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, rawURL, nil)
	if err != nil {
		return h.wrapError("delete object", 0, err.Error())
	}
	h.signRequest(req, reqHost, reqPath, nil, nil)

	resp, err := h.client.Do(req)
	if err != nil {
		return h.wrapError("delete object", 0, err.Error())
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound || (resp.StatusCode >= 200 && resp.StatusCode < 300) {
		return nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return h.wrapError("delete object", resp.StatusCode, string(body))
}

// BucketPolicyJSON returns the minimal bucket policy allowing anonymous s3:GetObject
// strictly on arn:aws:s3:::{bucket}/m/* (STORY-06-03 AC4).
func BucketPolicyJSON(bucket string) ([]byte, error) {
	policy := map[string]any{
		"Version": "2012-10-17",
		"Statement": []map[string]any{
			{
				"Sid":       "ThreadsMCPPublicMediaRead",
				"Effect":    "Allow",
				"Principal": "*",
				"Action":    "s3:GetObject",
				"Resource":  fmt.Sprintf("arn:aws:s3:::%s/m/*", bucket),
			},
		},
	}
	b, err := json.Marshal(policy)
	if err != nil {
		return nil, err
	}
	return b, nil
}

// LifecycleRuleJSON returns the 1-day expiry lifecycle rule JSON for prefix "m/" (NFR-COMP-2).
func LifecycleRuleJSON() ([]byte, error) {
	doc := map[string]any{
		"Rules": []map[string]any{
			{
				"ID":     s3LifecycleRuleID,
				"Status": "Enabled",
				"Filter": map[string]any{
					"Prefix": s3LifecyclePrefix,
				},
				"Expiration": map[string]any{
					"Days": s3LifecycleDays,
				},
			},
		},
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

type s3LifecycleConfiguration struct {
	XMLName xml.Name          `xml:"LifecycleConfiguration"`
	Rules   []s3LifecycleRule `xml:"Rule"`
}

type s3LifecycleRule struct {
	ID         string                `xml:"ID"`
	Filter     s3LifecycleFilter     `xml:"Filter"`
	Status     string                `xml:"Status"`
	Expiration s3LifecycleExpiration `xml:"Expiration"`
}

type s3LifecycleFilter struct {
	Prefix string `xml:"Prefix"`
}

type s3LifecycleExpiration struct {
	Days int `xml:"Days"`
}

// LifecycleConfigXML renders the S3 XML lifecycle configuration expiring "m/" after 1 day.
func LifecycleConfigXML() ([]byte, error) {
	cfg := s3LifecycleConfiguration{
		Rules: []s3LifecycleRule{
			{
				ID:     s3LifecycleRuleID,
				Filter: s3LifecycleFilter{Prefix: s3LifecyclePrefix},
				Status: "Enabled",
				Expiration: s3LifecycleExpiration{
					Days: s3LifecycleDays,
				},
			},
		},
	}
	return xml.Marshal(cfg)
}

// EnsureBucket idempotently applies the m/* public-read bucket policy and 1-day
// lifecycle rule when URLMode is "public" (STORY-06-03 AC4). In "presigned" mode
// it is a no-op.
func (h *S3Host) EnsureBucket(ctx context.Context) error {
	if h.cfg.URLMode != S3URLModePublic {
		return nil
	}
	if err := h.ensurePolicy(ctx); err != nil {
		return err
	}
	return h.ensureLifecycle(ctx)
}

func (h *S3Host) ensurePolicy(ctx context.Context) error {
	want, err := BucketPolicyJSON(h.cfg.Bucket)
	if err != nil {
		return err
	}
	current, status, err := h.bucketSubresourceGet(ctx, "policy")
	if err != nil {
		return err
	}
	if status == http.StatusOK && jsonEqual(current, want) {
		return nil
	}
	return h.bucketSubresourcePut(ctx, "policy", "application/json", want)
}

func (h *S3Host) ensureLifecycle(ctx context.Context) error {
	want, err := LifecycleConfigXML()
	if err != nil {
		return err
	}
	current, status, err := h.bucketSubresourceGet(ctx, "lifecycle")
	if err != nil {
		return err
	}
	if status == http.StatusOK && lifecycleMatches(current) {
		return nil
	}
	return h.bucketSubresourcePut(ctx, "lifecycle", "application/xml", want)
}

func lifecycleMatches(raw []byte) bool {
	var cfg s3LifecycleConfiguration
	if err := xml.Unmarshal(raw, &cfg); err != nil {
		return false
	}
	for _, r := range cfg.Rules {
		if r.ID == s3LifecycleRuleID && r.Status == "Enabled" &&
			r.Filter.Prefix == s3LifecyclePrefix && r.Expiration.Days == s3LifecycleDays {
			return true
		}
	}
	return false
}

func jsonEqual(a, b []byte) bool {
	var va, vb any
	if err := json.Unmarshal(a, &va); err != nil {
		return false
	}
	if err := json.Unmarshal(b, &vb); err != nil {
		return false
	}
	na, err1 := json.Marshal(va)
	nb, err2 := json.Marshal(vb)
	return err1 == nil && err2 == nil && bytes.Equal(na, nb)
}

func (h *S3Host) bucketSubresourceGet(ctx context.Context, sub string) ([]byte, int, error) {
	reqHost, reqPath := h.bucketHostAndPath()
	rawURL := fmt.Sprintf("%s://%s%s?%s=", h.scheme, reqHost, reqPath, sub)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, 0, h.wrapError("get "+sub, 0, err.Error())
	}
	q := url.Values{sub: []string{""}}
	h.signRequest(req, reqHost, reqPath, q, nil)

	resp, err := h.client.Do(req)
	if err != nil {
		return nil, 0, h.wrapError("get "+sub, 0, err.Error())
	}
	defer func() { _ = resp.Body.Close() }()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode == http.StatusNotFound {
		return nil, resp.StatusCode, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, resp.StatusCode, h.wrapError("get "+sub, resp.StatusCode, string(body))
	}
	return body, resp.StatusCode, nil
}

func (h *S3Host) bucketSubresourcePut(ctx context.Context, sub, contentType string, data []byte) error {
	reqHost, reqPath := h.bucketHostAndPath()
	rawURL := fmt.Sprintf("%s://%s%s?%s=", h.scheme, reqHost, reqPath, sub)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, rawURL, bytes.NewReader(data))
	if err != nil {
		return h.wrapError("put "+sub, 0, err.Error())
	}
	req.ContentLength = int64(len(data))
	req.Header.Set("Content-Type", contentType)
	q := url.Values{sub: []string{""}}
	h.signRequest(req, reqHost, reqPath, q, data)

	resp, err := h.client.Do(req)
	if err != nil {
		return h.wrapError("put "+sub, 0, err.Error())
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return h.wrapError("put "+sub, resp.StatusCode, string(body))
	}
	return nil
}

func (h *S3Host) bucketHostAndPath() (string, string) {
	if h.pathStyl {
		return h.host, "/" + encodeS3Path(h.cfg.Bucket)
	}
	return h.cfg.Bucket + "." + h.host, "/"
}

func (h *S3Host) objectHostAndPath(key string) (string, string) {
	cleanKey := strings.TrimLeft(key, "/")
	if h.pathStyl {
		return h.host, "/" + encodeS3Path(h.cfg.Bucket+"/"+cleanKey)
	}
	return h.cfg.Bucket + "." + h.host, "/" + encodeS3Path(cleanKey)
}

func (h *S3Host) signRequest(req *http.Request, host, canonicalURI string, query url.Values, payload []byte) {
	now := h.clk.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	payloadHash := sha256Hex(payload)

	req.Host = host
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)

	headers := map[string]string{
		"host":                 host,
		"x-amz-content-sha256": payloadHash,
		"x-amz-date":           amzDate,
	}
	if ct := req.Header.Get("Content-Type"); ct != "" {
		headers["content-type"] = strings.TrimSpace(ct)
	}

	keys := make([]string, 0, len(headers))
	for k := range headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var canonHeaders strings.Builder
	for _, k := range keys {
		canonHeaders.WriteString(k)
		canonHeaders.WriteByte(':')
		canonHeaders.WriteString(headers[k])
		canonHeaders.WriteByte('\n')
	}
	signedHeaders := strings.Join(keys, ";")
	canonQuery := canonicalQueryString(query)

	canonReq := strings.Join([]string{
		req.Method,
		canonicalURI,
		canonQuery,
		canonHeaders.String(),
		signedHeaders,
		payloadHash,
	}, "\n")

	scope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, h.cfg.Region)
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		sha256Hex([]byte(canonReq)),
	}, "\n")

	signingKey := sigV4SigningKey(h.cfg.SecretKey, dateStamp, h.cfg.Region, "s3")
	signature := hex.EncodeToString(hmacSHA256(signingKey, stringToSign))

	auth := fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		h.cfg.AccessKey, scope, signedHeaders, signature)
	req.Header.Set("Authorization", auth)
}

func (h *S3Host) presignGetURL(key string, ttl time.Duration) string {
	now := h.clk.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	expiresSec := int64(ttl / time.Second)
	if expiresSec < int64(MinPresignTTL/time.Second) {
		expiresSec = int64(MinPresignTTL / time.Second)
	}

	reqHost, reqPath := h.objectHostAndPath(key)
	scope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, h.cfg.Region)

	q := url.Values{
		"X-Amz-Algorithm":     []string{"AWS4-HMAC-SHA256"},
		"X-Amz-Credential":    []string{h.cfg.AccessKey + "/" + scope},
		"X-Amz-Date":          []string{amzDate},
		"X-Amz-Expires":       []string{strconv.FormatInt(expiresSec, 10)},
		"X-Amz-SignedHeaders": []string{"host"},
	}
	canonQuery := canonicalQueryString(q)
	canonHeaders := "host:" + reqHost + "\n"
	canonReq := strings.Join([]string{
		http.MethodGet,
		reqPath,
		canonQuery,
		canonHeaders,
		"host",
		"UNSIGNED-PAYLOAD",
	}, "\n")

	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		sha256Hex([]byte(canonReq)),
	}, "\n")

	signingKey := sigV4SigningKey(h.cfg.SecretKey, dateStamp, h.cfg.Region, "s3")
	signature := hex.EncodeToString(hmacSHA256(signingKey, stringToSign))

	return fmt.Sprintf("%s://%s%s?%s&X-Amz-Signature=%s",
		h.scheme, reqHost, reqPath, canonQuery, signature)
}

func sigV4SigningKey(secret, dateStamp, region, service string) []byte {
	kDate := hmacSHA256([]byte("AWS4"+secret), dateStamp)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, service)
	return hmacSHA256(kService, "aws4_request")
}

func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(data))
	return mac.Sum(nil)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func canonicalQueryString(q url.Values) string {
	if len(q) == 0 {
		return ""
	}
	type kv struct{ k, v string }
	pairs := make([]kv, 0, len(q))
	for k, vals := range q {
		ek := awsPercentEncode(k)
		if len(vals) == 0 {
			pairs = append(pairs, kv{ek, ""})
			continue
		}
		for _, v := range vals {
			pairs = append(pairs, kv{ek, awsPercentEncode(v)})
		}
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].k != pairs[j].k {
			return pairs[i].k < pairs[j].k
		}
		return pairs[i].v < pairs[j].v
	})
	var b strings.Builder
	for i, p := range pairs {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(p.k)
		b.WriteByte('=')
		b.WriteString(p.v)
	}
	return b.String()
}

func encodeS3Path(p string) string {
	segs := strings.Split(p, "/")
	for i, seg := range segs {
		segs[i] = awsPercentEncode(seg)
	}
	return strings.Join(segs, "/")
}

func awsPercentEncode(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			_, _ = fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func (h *S3Host) wrapError(op string, status int, detail string) *errs.Error {
	safe := h.redactSecrets(detail)
	if h.logger != nil {
		h.logger.Error("s3 media operation failed",
			slog.String("op", op),
			slog.Int("status", status),
			slog.String("detail", safe),
		)
	}
	details := errs.WithDetails{"op": op}
	if status > 0 {
		details["status"] = status
	}
	return errs.New(
		errs.CodeUnavailable,
		fmt.Sprintf("s3 %s failed (status %d)", op, status),
		details,
	)
}

func (h *S3Host) redactSecrets(s string) string {
	if s == "" {
		return ""
	}
	out := s
	for _, secret := range []string{h.cfg.SecretKey, h.cfg.AccessKey} {
		if secret != "" {
			out = strings.ReplaceAll(out, secret, "[REDACTED]")
			out = strings.ReplaceAll(out, url.QueryEscape(secret), "[REDACTED]")
		}
	}
	// Scrub any SigV4 Authorization header or X-Amz-Signature token echoed by a server.
	for _, marker := range []string{"Signature=", "X-Amz-Signature=", "Credential="} {
		for {
			idx := strings.Index(out, marker)
			if idx < 0 {
				break
			}
			start := idx + len(marker)
			end := start
			for end < len(out) && out[end] != '&' && out[end] != ',' && out[end] != ' ' && out[end] != '"' && out[end] != '\n' && out[end] != '\r' {
				end++
			}
			if out[start:end] == "[REDACTED]" {
				break
			}
			out = out[:start] + "[REDACTED]" + out[end:]
		}
	}
	return out
}

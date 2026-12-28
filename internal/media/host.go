package media

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

// MediaHost stores staged media objects and returns a fetchable HTTPS URL.
type MediaHost interface {
	Name() string
	Put(ctx context.Context, key, contentType string, data []byte, ttl time.Duration) (url string, err error)
	Delete(ctx context.Context, key string) error
}

// hostPolicyInfo is an optional internal interface implemented by hosts to
// advertise their default TTL, downloads_left, and URL mode.
type hostPolicyInfo interface {
	DefaultTTL() time.Duration
	DefaultDownloadsLeft() int
	URLMode() string
}

var base32NoPad = base32.StdEncoding.WithPadding(base32.NoPadding)

// ExtForFormat returns the canonical file extension (without leading dot) for a format.
func ExtForFormat(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case FormatJPEG:
		return "jpg"
	case FormatPNG:
		return "png"
	case FormatWebP:
		return "webp"
	case FormatGIF:
		return "gif"
	case FormatHEIC:
		return "heic"
	case FormatMP4:
		return "mp4"
	case FormatMOV:
		return "mov"
	default:
		return "bin"
	}
}

// ExtForContentType maps a MIME Content-Type to a canonical file extension.
func ExtForContentType(contentType string) string {
	ct := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	switch ct {
	case "image/jpeg":
		return "jpg"
	case "image/png":
		return "png"
	case "image/webp":
		return "webp"
	case "image/gif":
		return "gif"
	case "image/heic":
		return "heic"
	case "video/mp4":
		return "mp4"
	case "video/quicktime":
		return "mov"
	default:
		return "bin"
	}
}

// GenerateS3Key generates an unguessable 128-bit S3 object key of the form
// "m/{yyyy}/{26 RFC4648 base32 chars}.{ext}" (STORY-06-03).
func GenerateS3Key(now time.Time, ext string) (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("media: generating random key: %w", err)
	}
	encoded := base32NoPad.EncodeToString(raw[:])
	ext = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(ext)), ".")
	if ext == "" {
		ext = "bin"
	}
	return fmt.Sprintf("m/%04d/%s.%s", now.UTC().Year(), encoded, ext), nil
}

// GenerateHexKey generates an unguessable 128-bit lowercase hex key with optional ".ext".
func GenerateHexKey(ext string) (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("media: generating random hex key: %w", err)
	}
	key := hex.EncodeToString(raw[:])
	ext = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(ext)), ".")
	if ext != "" {
		return key + "." + ext, nil
	}
	return key, nil
}

// MemObject is one object stored in MemHost.
type MemObject struct {
	Key         string
	URL         string
	ContentType string
	Data        []byte
	ExpiresAt   time.Time
}

// MemHostOption configures MemHost.
type MemHostOption func(*MemHost)

// WithMemHostName overrides MemHost.Name() (e.g. "s3" for diagnostics tests).
func WithMemHostName(name string) MemHostOption {
	return func(m *MemHost) {
		if name != "" {
			m.name = name
		}
	}
}

// WithMemHostURLMode sets the URLMode reported by MemHost (e.g. "presigned").
func WithMemHostURLMode(mode string) MemHostOption {
	return func(m *MemHost) {
		m.urlMode = mode
	}
}

// WithMemHostTTL sets the default TTL used by MemHost.
func WithMemHostTTL(d time.Duration) MemHostOption {
	return func(m *MemHost) {
		if d > 0 {
			m.defaultTTL = d
		}
	}
}

// MemHost is an in-memory MediaHost double (architecture section 15.1, STORY-06-02).
// It is safe for concurrent use and exposes RoundTripper() for probing without network I/O.
type MemHost struct {
	mu          sync.Mutex
	name        string
	urlMode     string
	baseURL     string
	clk         clock.Clock
	defaultTTL  time.Duration
	objects     map[string]MemObject
	released    []string
	failNextPut error
	failNextDel error
	failNextAny error
}

var (
	_ MediaHost      = (*MemHost)(nil)
	_ hostPolicyInfo = (*MemHost)(nil)
)

// NewMemHost constructs an in-memory MediaHost serving URLs under baseURL.
func NewMemHost(baseURL string, clk clock.Clock, opts ...MemHostOption) *MemHost {
	if clk == nil {
		clk = clock.Real{}
	}
	baseURL = strings.TrimRight(baseURL, "/")
	if baseURL == "" {
		baseURL = "https://mem.media.test"
	}
	m := &MemHost{
		name:       "mem",
		baseURL:    baseURL,
		clk:        clk,
		defaultTTL: time.Hour,
		objects:    make(map[string]MemObject),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	return m
}

// Name implements MediaHost.
func (m *MemHost) Name() string { return m.name }

// DefaultTTL returns the configured default TTL.
func (m *MemHost) DefaultTTL() time.Duration { return m.defaultTTL }

// DefaultDownloadsLeft returns 0 (MemHost does not enforce a download counter).
func (m *MemHost) DefaultDownloadsLeft() int { return 0 }

// URLMode returns the configured URL mode.
func (m *MemHost) URLMode() string { return m.urlMode }

// FailNext makes the next Put or Delete fail with err once.
func (m *MemHost) FailNext(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failNextAny = err
}

// FailNextPut makes the next Put fail with err once.
func (m *MemHost) FailNextPut(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failNextPut = err
}

// FailNextDelete makes the next Delete fail with err once.
func (m *MemHost) FailNextDelete(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failNextDel = err
}

// Put stores an object in memory and returns its URL.
func (m *MemHost) Put(_ context.Context, key, contentType string, data []byte, ttl time.Duration) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.failNextAny != nil {
		err := m.failNextAny
		m.failNextAny = nil
		return "", err
	}
	if m.failNextPut != nil {
		err := m.failNextPut
		m.failNextPut = nil
		return "", err
	}
	if key == "" {
		var err error
		key, err = GenerateS3Key(m.clk.Now().UTC(), ExtForContentType(contentType))
		if err != nil {
			return "", err
		}
	}
	if ttl <= 0 {
		ttl = m.defaultTTL
	}
	objURL := m.baseURL + "/" + strings.TrimLeft(key, "/")
	cp := append([]byte(nil), data...)
	m.objects[key] = MemObject{
		Key:         key,
		URL:         objURL,
		ContentType: contentType,
		Data:        cp,
		ExpiresAt:   m.clk.Now().UTC().Add(ttl),
	}
	return objURL, nil
}

// Delete removes key from memory and records it in Released(). Deleting a missing key is idempotent.
func (m *MemHost) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.failNextAny != nil {
		err := m.failNextAny
		m.failNextAny = nil
		return err
	}
	if m.failNextDel != nil {
		err := m.failNextDel
		m.failNextDel = nil
		return err
	}
	if _, exists := m.objects[key]; exists {
		delete(m.objects, key)
		m.released = append(m.released, key)
	}
	return nil
}

// Objects returns a snapshot copy of currently stored objects.
func (m *MemHost) Objects() map[string]MemObject {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]MemObject, len(m.objects))
	for k, v := range m.objects {
		v.Data = append([]byte(nil), v.Data...)
		out[k] = v
	}
	return out
}

// Released returns a copy of keys deleted via Delete in call order.
func (m *MemHost) Released() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.released...)
}

// RoundTripper returns an in-process http.RoundTripper serving MemHost objects for Prober.
func (m *MemHost) RoundTripper() http.RoundTripper {
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req == nil || req.URL == nil {
			return nil, errs.InvalidArgument("url", "request URL is nil")
		}
		key := strings.TrimPrefix(req.URL.Path, "/")
		m.mu.Lock()
		obj, ok := m.objects[key]
		now := m.clk.Now().UTC()
		m.mu.Unlock()

		hdr := make(http.Header)
		hdr.Set("Cache-Control", "no-store")
		if !ok || !now.Before(obj.ExpiresAt) {
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Status:     "404 Not Found",
				Header:     hdr,
				Body:       io.NopCloser(bytes.NewReader(nil)),
				Request:    req,
			}, nil
		}

		hdr.Set("Content-Type", obj.ContentType)
		hdr.Set("Content-Length", strconv.Itoa(len(obj.Data)))
		var body []byte
		if req.Method != http.MethodHead {
			body = obj.Data
		}
		return &http.Response{
			StatusCode:    http.StatusOK,
			Status:        "200 OK",
			Header:        hdr,
			ContentLength: int64(len(obj.Data)),
			Body:          io.NopCloser(bytes.NewReader(body)),
			Request:       req,
		}, nil
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

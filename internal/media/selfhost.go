package media

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const (
	// DefaultSelfDownloadsLeft is the default download budget per staged object (OQ-11).
	DefaultSelfDownloadsLeft = 3
	// DefaultSelfTTL is the default self-hosted object TTL (STORY-06-04).
	DefaultSelfTTL = time.Hour
)

var validSelfKeyRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{15,63}(\.[a-z0-9]{1,8})?$`)

// SelfHostOptions configures SelfHost.
type SelfHostOptions struct {
	DataDir       string        // directory for blob storage; if empty, blobs are kept in memory
	DownloadsLeft int           // default 3
	TTL           time.Duration // default 1h
}

// SelfHost serves staged media from GET|HEAD /m/{key} with SQLite-backed
// downloads_left CAS decrement and TTL enforcement (STORY-06-04, FR-053).
type SelfHost struct {
	db            *store.DB
	clk           clock.Clock
	publicURL     string
	dataDir       string
	downloadsLeft int
	ttl           time.Duration

	mu       sync.RWMutex
	memBlobs map[string][]byte
}

var (
	_ MediaHost      = (*SelfHost)(nil)
	_ hostPolicyInfo = (*SelfHost)(nil)
)

// NewSelfHost constructs a SelfHost backed by db for downloads_left and TTL state.
// publicURL must be a non-empty https:// URL (STORY-06-04 AC9).
func NewSelfHost(db *store.DB, clk clock.Clock, publicURL string, opts SelfHostOptions) (*SelfHost, error) {
	if db == nil {
		return nil, errs.InvalidArgument("db", "store DB is required for self host")
	}
	cleanURL, err := validateSelfPublicURL(publicURL)
	if err != nil {
		return nil, err
	}
	if clk == nil {
		clk = clock.Real{}
	}
	dl := opts.DownloadsLeft
	if dl <= 0 {
		dl = DefaultSelfDownloadsLeft
	}
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = DefaultSelfTTL
	}
	dataDir := strings.TrimSpace(opts.DataDir)
	if dataDir != "" {
		if err := os.MkdirAll(dataDir, 0o700); err != nil {
			return nil, fmt.Errorf("media: creating self host data dir: %w", err)
		}
	}
	return &SelfHost{
		db:            db,
		clk:           clk,
		publicURL:     cleanURL,
		dataDir:       dataDir,
		downloadsLeft: dl,
		ttl:           ttl,
		memBlobs:      make(map[string][]byte),
	}, nil
}

func validateSelfPublicURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errs.InvalidArgument("public_url", "public_url is required for self media host")
	}
	u, err := url.Parse(raw)
	if err != nil || strings.ToLower(u.Scheme) != "https" || u.Host == "" {
		return "", errs.InvalidArgument("public_url", "public_url must be a valid https:// URL")
	}
	return strings.TrimRight(raw, "/"), nil
}

// Name implements MediaHost.
func (h *SelfHost) Name() string { return "self" }

// URLMode returns "" (not applicable to self host).
func (h *SelfHost) URLMode() string { return "" }

// DefaultTTL returns the default TTL for self-hosted objects.
func (h *SelfHost) DefaultTTL() time.Duration { return h.ttl }

// DefaultDownloadsLeft returns the default download budget per staged object.
func (h *SelfHost) DefaultDownloadsLeft() int { return h.downloadsLeft }

// Put writes the blob and ensures a SQLite staged_media row exists with
// downloads_left and expires_at, returning "{publicURL}/m/{key}".
func (h *SelfHost) Put(ctx context.Context, key, contentType string, data []byte, ttl time.Duration) (string, error) {
	if _, err := validateSelfPublicURL(h.publicURL); err != nil {
		return "", err
	}
	if key == "" {
		var err error
		key, err = GenerateHexKey(ExtForContentType(contentType))
		if err != nil {
			return "", err
		}
	}
	if !validSelfKeyRe.MatchString(key) {
		return "", errs.InvalidArgument("key", "invalid self media key")
	}
	if ttl <= 0 {
		ttl = h.ttl
	}

	if err := h.writeBlob(key, data); err != nil {
		return "", err
	}

	servedURL := h.publicURL + "/m/" + key
	expiresAt := h.clk.Now().UTC().Add(ttl)

	// Upsert placeholder row for standalone SelfHost usage. Stager replaces this
	// placeholder atomically with the principal-owned sm_* row in the same tx.
	placeholderID := selfPlaceholderID(key)
	_, err := h.db.SQL().ExecContext(ctx, `
		INSERT INTO staged_media (
			id, principal_id, host, key, url, content_type, bytes, sha256, expires_at, downloads_left, probe_status
		) VALUES (?, '', 'self', ?, ?, ?, ?, '', ?, ?, '')
		ON CONFLICT(id) DO UPDATE SET
			url = excluded.url,
			content_type = excluded.content_type,
			bytes = excluded.bytes,
			expires_at = excluded.expires_at,
			downloads_left = excluded.downloads_left
	`, placeholderID, key, servedURL, contentType, int64(len(data)), formatTimestamp(expiresAt), h.downloadsLeft)
	if err != nil {
		_ = h.removeBlob(key)
		return "", fmt.Errorf("media: recording self staged object: %w", err)
	}

	return servedURL, nil
}

func selfPlaceholderID(key string) string { return "self:" + key }

// Delete deletes the blob and zeroes downloads_left in SQLite. Idempotent.
func (h *SelfHost) Delete(ctx context.Context, key string) error {
	if !validSelfKeyRe.MatchString(key) {
		return nil
	}
	if _, err := h.db.SQL().ExecContext(ctx,
		`UPDATE staged_media SET downloads_left = 0 WHERE key = ?`, key); err != nil {
		return fmt.Errorf("media: zeroing downloads_left: %w", err)
	}
	return h.removeBlob(key)
}

// Handler returns an http.Handler serving GET and HEAD /m/{key}.
// Every unknown, expired, exhausted, released, or malformed path receives an
// identical empty 404 with Cache-Control: no-store and no auth/cookie headers.
func (h *SelfHost) Handler() http.Handler {
	return http.HandlerFunc(h.serveHTTP)
}

func (h *SelfHost) serveHTTP(w http.ResponseWriter, r *http.Request) {
	// Reject traversal and encoded segments BEFORE any lookup or path join.
	key, ok := extractSafeSelfKey(r)
	if !ok {
		writeSelfNotFound(w)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	now := h.clk.Now().UTC()
	var (
		contentType string
		allowed     bool
		err         error
	)

	if r.Method == http.MethodHead {
		contentType, allowed, err = h.checkAvailable(r.Context(), key, now)
	} else {
		contentType, allowed, err = h.consumeOneDownload(r.Context(), key, now)
	}
	if err != nil || !allowed {
		writeSelfNotFound(w)
		return
	}

	blob, err := h.readBlob(key)
	if err != nil {
		writeSelfNotFound(w)
		return
	}

	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(blob)))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(blob)
	}
}

func extractSafeSelfKey(r *http.Request) (string, bool) {
	if r == nil || r.URL == nil {
		return "", false
	}
	rawPath := r.URL.EscapedPath()
	if !strings.HasPrefix(rawPath, "/m/") {
		return "", false
	}
	rest := strings.TrimPrefix(rawPath, "/m/")
	if rest == "" || strings.ContainsAny(rest, "/%\\") || strings.Contains(rest, "..") {
		return "", false
	}
	if !validSelfKeyRe.MatchString(rest) {
		return "", false
	}
	return rest, true
}

func writeSelfNotFound(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", "0")
	w.WriteHeader(http.StatusNotFound)
}

func (h *SelfHost) checkAvailable(ctx context.Context, key string, now time.Time) (string, bool, error) {
	var (
		contentType   string
		expiresRaw    string
		downloadsLeft int
	)
	err := h.db.SQL().QueryRowContext(ctx, `
		SELECT content_type, expires_at, downloads_left
		FROM staged_media
		WHERE key = ?
		ORDER BY CASE WHEN principal_id != '' THEN 0 ELSE 1 END
		LIMIT 1
	`, key).Scan(&contentType, &expiresRaw, &downloadsLeft)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", false, nil
		}
		return "", false, err
	}
	expiresAt, ok := parseTimestamp(expiresRaw)
	if !ok || downloadsLeft <= 0 || !now.Before(expiresAt) {
		return "", false, nil
	}
	return contentType, true, nil
}

func (h *SelfHost) consumeOneDownload(ctx context.Context, key string, now time.Time) (string, bool, error) {
	tx, err := h.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return "", false, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	var (
		id            string
		contentType   string
		expiresRaw    string
		downloadsLeft int
	)
	err = tx.QueryRowContext(ctx, `
		SELECT id, content_type, expires_at, downloads_left
		FROM staged_media
		WHERE key = ?
		ORDER BY CASE WHEN principal_id != '' THEN 0 ELSE 1 END
		LIMIT 1
	`, key).Scan(&id, &contentType, &expiresRaw, &downloadsLeft)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", false, nil
		}
		return "", false, err
	}

	expiresAt, ok := parseTimestamp(expiresRaw)
	if !ok || downloadsLeft <= 0 || !now.Before(expiresAt) {
		return "", false, nil
	}

	res, err := tx.ExecContext(ctx, `
		UPDATE staged_media
		SET downloads_left = downloads_left - 1
		WHERE id = ? AND downloads_left > 0
	`, id)
	if err != nil {
		return "", false, err
	}
	affected, err := res.RowsAffected()
	if err != nil || affected != 1 {
		return "", false, nil
	}

	if err := tx.Commit(); err != nil {
		return "", false, err
	}
	committed = true
	return contentType, true, nil
}

func (h *SelfHost) writeBlob(key string, data []byte) error {
	if h.dataDir == "" {
		h.mu.Lock()
		h.memBlobs[key] = append([]byte(nil), data...)
		h.mu.Unlock()
		return nil
	}
	target := filepath.Join(h.dataDir, key)
	tmp, err := os.CreateTemp(h.dataDir, ".stage-*")
	if err != nil {
		return fmt.Errorf("media: creating temp blob: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("media: chmod temp blob: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("media: writing temp blob: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("media: closing temp blob: %w", err)
	}
	if err := os.Rename(tmpName, target); err != nil {
		return fmt.Errorf("media: committing blob: %w", err)
	}
	cleanup = false
	return nil
}

func (h *SelfHost) readBlob(key string) ([]byte, error) {
	if h.dataDir == "" {
		h.mu.RLock()
		b, ok := h.memBlobs[key]
		h.mu.RUnlock()
		if !ok {
			return nil, os.ErrNotExist
		}
		return b, nil
	}
	target := filepath.Join(h.dataDir, key)
	// #nosec G304,G703 -- key is strictly validated by validSelfKeyRe (alphanumeric + optional ext, no slashes or "..").
	return os.ReadFile(target)
}

func (h *SelfHost) removeBlob(key string) error {
	if h.dataDir == "" {
		h.mu.Lock()
		delete(h.memBlobs, key)
		h.mu.Unlock()
		return nil
	}
	target := filepath.Join(h.dataDir, key)
	if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func formatTimestamp(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTimestamp(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC(), true
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC(), true
	}
	return time.Time{}, false
}

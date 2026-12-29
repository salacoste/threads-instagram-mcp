package media

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/idgen"
	"github.com/salacoste/threads-instagram-mcp/internal/netguard"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const (
	// DefaultReleaseDelay is the post-publish retention delay before auto-release (NFR-COMP-2).
	DefaultReleaseDelay = 10 * time.Minute
	// DefaultAutoReleaseInterval is the periodic sweep interval for AutoReleaser.
	DefaultAutoReleaseInterval = time.Minute
	// MaxListLimit is the maximum page size returned by Stager.List.
	MaxListLimit = 100
)

// MediaState describes the lifecycle state of a staged media item.
type MediaState string

const (
	StateStaged   MediaState = "staged"
	StateAttached MediaState = "attached"
	StateReleased MediaState = "released"
)

// StagedMedia represents one principal-owned row in staged_media.
type StagedMedia struct {
	ID            string       `json:"staged_media_id"`
	PrincipalID   string       `json:"principal_id"`
	Host          string       `json:"host"`
	Key           string       `json:"key"`
	URL           string       `json:"url"`
	ContentType   string       `json:"content_type"`
	Bytes         int64        `json:"bytes"`
	SHA256        string       `json:"sha256"`
	ExpiresAt     time.Time    `json:"expires_at"`
	DownloadsLeft int          `json:"downloads_left"`
	State         MediaState   `json:"state"`
	OpID          string       `json:"op_id,omitempty"`
	PublishedAt   *time.Time   `json:"published_at,omitempty"`
	ReleasedAt    *time.Time   `json:"released_at,omitempty"`
	Probe         *ProbeResult `json:"probe,omitempty"`
	Width         int           `json:"width,omitempty"`
	Height        int           `json:"height,omitempty"`
	Format        string        `json:"format,omitempty"`
	VideoCodec    string        `json:"video_codec,omitempty"`
	AudioCodec    string        `json:"audio_codec,omitempty"`
	Duration      time.Duration `json:"duration,omitempty"`
	LocalPath     string        `json:"local_path,omitempty"`
	Head          []byte        `json:"-"`
}

// probeStatusRecord is serialized into staged_media.probe_status.
// Probe fields sit at the top level (STORY-06-05 AC3) alongside lifecycle fields
// so full staged/attached/released/published state survives restarts without
// requiring extra columns beyond 0001_init.sql.
type probeStatusRecord struct {
	HasProbe    bool       `json:"has_probe,omitempty"`
	OK          bool       `json:"ok"`
	Status      int        `json:"status,omitempty"`
	ContentType string     `json:"content_type,omitempty"`
	Bytes       int64      `json:"bytes,omitempty"`
	Reason      string     `json:"reason,omitempty"`
	At          *time.Time `json:"at,omitempty"`
	Via         string     `json:"via,omitempty"`

	State       MediaState `json:"state,omitempty"`
	OpID        string     `json:"op_id,omitempty"`
	PublishedAt *time.Time `json:"published_at,omitempty"`
	ReleasedAt  *time.Time `json:"released_at,omitempty"`
	Width       int           `json:"width,omitempty"`
	Height      int           `json:"height,omitempty"`
	Format      string        `json:"format,omitempty"`
	VideoCodec  string        `json:"video_codec,omitempty"`
	AudioCodec  string        `json:"audio_codec,omitempty"`
	Duration    time.Duration `json:"duration,omitempty"`
	LocalPath   string        `json:"local_path,omitempty"`
	HeadHex     string        `json:"head_hex,omitempty"`
}

func (r probeStatusRecord) toProbeResult() *ProbeResult {
	if !r.HasProbe && r.Reason == "" && r.Status == 0 {
		return nil
	}
	res := &ProbeResult{
		OK:          r.OK,
		Status:      r.Status,
		ContentType: r.ContentType,
		Bytes:       r.Bytes,
		Reason:      r.Reason,
		Via:         r.Via,
	}
	if r.At != nil {
		res.At = r.At.UTC()
	}
	return res
}

func (r *probeStatusRecord) setProbe(p ProbeResult) {
	r.HasProbe = true
	r.OK = p.OK
	r.Status = p.Status
	r.ContentType = p.ContentType
	r.Bytes = p.Bytes
	r.Reason = p.Reason
	t := p.At.UTC()
	r.At = &t
	r.Via = p.Via
}

func decodeProbeStatusRecord(raw string) probeStatusRecord {
	var rec probeStatusRecord
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &rec)
	}
	if rec.State == "" {
		rec.State = StateStaged
	}
	return rec
}

func encodeProbeStatusRecord(rec probeStatusRecord) (string, error) {
	if rec.State == "" {
		rec.State = StateStaged
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// StagerOption configures a Stager.
type StagerOption func(*Stager)

// WithReleaseDelay sets how long after publish/terminal completion auto-release waits.
func WithReleaseDelay(d time.Duration) StagerOption {
	return func(s *Stager) {
		if d >= 0 {
			s.releaseDelay = d
		}
	}
}

// WithDefaultTTL overrides the fallback staging TTL when the host does not advertise one.
func WithDefaultTTL(d time.Duration) StagerOption {
	return func(s *Stager) {
		if d > 0 {
			s.defaultTTL = d
		}
	}
}

// WithMaxFetchBytes caps file/URL/base64 read size before validation.
func WithMaxFetchBytes(n int64) StagerOption {
	return func(s *Stager) {
		if n > 0 {
			s.maxFetchBytes = n
		}
	}
}

// WithLocalFilesAllowed controls whether StageFile accepts local filesystem paths
// (true in local/local-daemon mode, false in remote mode; STORY-06-02 AC6).
func WithLocalFilesAllowed(allow bool) StagerOption {
	return func(s *Stager) {
		s.localFilesAllowed = allow
	}
}

// Stager validates, uploads, probes, tracks, lists, and releases staged media in SQLite.
type Stager struct {
	db                *store.DB
	host              MediaHost
	prober            *Prober
	netClient         *http.Client
	clk               clock.Clock
	ids               idgen.IDGen
	releaseDelay      time.Duration
	defaultTTL        time.Duration
	maxFetchBytes     int64
	localFilesAllowed bool
}

// NewStager builds a Stager with explicit dependencies (no globals or wall-clock calls).
func NewStager(
	db *store.DB,
	host MediaHost,
	prober *Prober,
	netClient *http.Client,
	clk clock.Clock,
	ids idgen.IDGen,
	opts ...StagerOption,
) *Stager {
	if clk == nil {
		clk = clock.Real{}
	}
	if ids == nil {
		ids = idgen.NewULID(clk, nil)
	}
	if netClient == nil {
		netClient = netguard.NewClient()
	}
	s := &Stager{
		db:                db,
		host:              host,
		prober:            prober,
		netClient:         netClient,
		clk:               clk,
		ids:               ids,
		releaseDelay:      DefaultReleaseDelay,
		defaultTTL:        time.Hour,
		maxFetchBytes:     netguard.DefaultMaxBytes,
		localFilesAllowed: true,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// LocalFilesAllowed reports whether this Stager permits local filesystem access
// (true in local/daemon mode, false in remote mode).
func (s *Stager) LocalFilesAllowed() bool {
	if s == nil {
		return false
	}
	return s.localFilesAllowed
}

// LocalVideoUpload holds validated metadata for direct local MP4/MOV video upload
// via Meta's rupload.facebook.com resumable upload endpoint (STORY-29-04).
type LocalVideoUpload struct {
	Path        string
	Size        int64
	ContentType string
	Format      string
}

// InspectLocalVideo validates a local MP4/MOV file for direct resumable upload.
// In remote mode (localFilesAllowed == false), it immediately returns
// errs.InvalidArgument before touching the filesystem (NFR-29-2).
func (s *Stager) InspectLocalVideo(path string) (LocalVideoUpload, error) {
	if s == nil {
		return LocalVideoUpload{}, errs.New(errs.CodeInternal, "stager is not initialized")
	}
	return InspectLocalVideoFile(path, !s.localFilesAllowed, s.maxFetchBytes)
}

// InspectLocalVideoFile validates a local MP4/MOV file path for direct resumable
// video upload. When remoteMode is true, it immediately returns errs.InvalidArgument
// before any filesystem inspection or open (NFR-29-2).
func InspectLocalVideoFile(rawPath string, remoteMode bool, maxBytes int64) (LocalVideoUpload, error) {
	if remoteMode {
		return LocalVideoUpload{}, errs.InvalidArgument("path", "local video upload is not allowed in remote mode")
	}
	path, err := normalizeLocalVideoPath(rawPath)
	if err != nil {
		return LocalVideoUpload{}, err
	}
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return LocalVideoUpload{}, errs.New(errs.CodeNotFound, "media file not found", errs.WithDetails{"field": "path"})
		}
		return LocalVideoUpload{}, errs.InvalidArgument("path", "unable to inspect local video file")
	}
	if info.IsDir() {
		return LocalVideoUpload{}, errs.InvalidArgument("path", "path must be a file, not a directory")
	}
	if info.Size() <= 0 {
		return LocalVideoUpload{}, errs.InvalidArgument("path", "local video file is empty")
	}
	capBytes := maxBytes
	if capBytes <= 0 {
		capBytes = MaxVideoBytes
	}
	if info.Size() > capBytes {
		return LocalVideoUpload{}, mediaInvalid(
			"bytes",
			capBytes,
			info.Size(),
			fmt.Sprintf("file size %d exceeds maximum %d bytes; media is not transcoded", info.Size(), capBytes),
		)
	}

	// #nosec G304 -- InspectLocalVideoFile intentionally opens a user-specified local media path in local/daemon mode.
	f, err := os.Open(path)
	if err != nil {
		return LocalVideoUpload{}, fmt.Errorf("media: opening local video file: %w", err)
	}
	defer func() { _ = f.Close() }()

	header := make([]byte, 64)
	n, readErr := io.ReadFull(f, header)
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		return LocalVideoUpload{}, fmt.Errorf("media: reading local video header: %w", readErr)
	}
	header = header[:n]

	format, contentType, ok := sniffLocalVideoFormat(path, header)
	if !ok {
		return LocalVideoUpload{}, errs.New(
			errs.CodeMediaInvalid,
			"local resumable upload supports only MP4 and MOV video files",
			errs.WithDetails{"field": "path", "allowed_formats": []string{FormatMP4, FormatMOV}},
		)
	}

	return LocalVideoUpload{
		Path:        path,
		Size:        info.Size(),
		ContentType: contentType,
		Format:      format,
	}, nil
}

func normalizeLocalVideoPath(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errs.InvalidArgument("path", "path is required")
	}
	if strings.HasPrefix(strings.ToLower(s), "file://") {
		u, err := url.Parse(s)
		if err != nil || strings.TrimSpace(u.Path) == "" {
			return "", errs.InvalidArgument("path", "invalid file:// URI")
		}
		s = u.Path
	}
	return s, nil
}

func sniffLocalVideoFormat(path string, header []byte) (format, contentType string, ok bool) {
	// ISO BMFF (MP4 / QuickTime MOV) starts with 4-byte box size + "ftyp" + 4-byte major brand.
	if len(header) >= 12 && string(header[4:8]) == "ftyp" {
		brand := strings.ToLower(string(header[8:12]))
		if brand == "qt  " {
			return FormatMOV, "video/quicktime", true
		}
		return FormatMP4, "video/mp4", true
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mov":
		if len(header) >= 8 && (string(header[4:8]) == "moov" || string(header[4:8]) == "mdat" || string(header[4:8]) == "wide") {
			return FormatMOV, "video/quicktime", true
		}
	case ".mp4":
		if len(header) >= 8 && (string(header[4:8]) == "moov" || string(header[4:8]) == "mdat") {
			return FormatMP4, "video/mp4", true
		}
	}
	return "", "", false
}

// StageFile reads a local file, validates it, uploads it to MediaHost, records it in SQLite, and probes it.
func (s *Stager) StageFile(ctx context.Context, principalID, path, mediaType string) (StagedMedia, error) {
	if !s.localFilesAllowed {
		return StagedMedia{}, errs.InvalidArgument("path", "local file paths are not allowed in remote mode")
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return StagedMedia{}, errs.InvalidArgument("path", "path is required")
	}
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return StagedMedia{}, errs.New(errs.CodeNotFound, "media file not found", errs.WithDetails{"field": "path"})
		}
		return StagedMedia{}, errs.InvalidArgument("path", "unable to inspect local file")
	}
	if info.IsDir() {
		return StagedMedia{}, errs.InvalidArgument("path", "path must be a file, not a directory")
	}
	if info.Size() > s.maxFetchBytes {
		return StagedMedia{}, mediaInvalid(
			"bytes",
			s.maxFetchBytes,
			info.Size(),
			fmt.Sprintf("file size %d exceeds maximum %d bytes; media is not transcoded", info.Size(), s.maxFetchBytes),
		)
	}

	// #nosec G304 -- StageFile intentionally reads a user-specified local media path in local mode.
	data, err := os.ReadFile(path)
	if err != nil {
		return StagedMedia{}, fmt.Errorf("media: reading file: %w", err)
	}
	return s.stageBytes(ctx, principalID, path, mediaType, data)
}

// StageURL fetches rawURL through the SSRF-guarded netClient, validates, uploads, records, and probes it.
func (s *Stager) StageURL(ctx context.Context, principalID, rawURL, mediaType string) (StagedMedia, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return StagedMedia{}, errs.InvalidArgument("url", "url is required")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return StagedMedia{}, errs.New(errs.CodeURLBlocked, "invalid URL", errs.WithDetails{"reason": "scheme"})
	}
	resp, err := s.netClient.Do(req)
	if err != nil {
		if resp != nil {
			_ = resp.Body.Close()
		}
		if de, ok := errs.As(err); ok {
			return StagedMedia{}, de
		}
		return StagedMedia{}, errs.New(errs.CodeMediaUnreachable, "failed to fetch remote media URL", errs.WithDetails{"reason": "status"})
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return StagedMedia{}, errs.New(
			errs.CodeMediaUnreachable,
			fmt.Sprintf("remote media URL returned HTTP %d", resp.StatusCode),
			errs.WithDetails{"reason": "status", "status": resp.StatusCode},
		)
	}

	data, err := netguard.ReadAllBounded(resp.Body, s.maxFetchBytes)
	if err != nil {
		if de, ok := errs.As(err); ok {
			return StagedMedia{}, de
		}
		return StagedMedia{}, errs.New(errs.CodeMediaUnreachable, "failed to read remote media response", errs.WithDetails{"reason": "status"})
	}
	return s.stageBytes(ctx, principalID, "", mediaType, data)
}

// StageBase64 decodes base64-encoded media bytes, validates, uploads, records, and probes them.
func (s *Stager) StageBase64(ctx context.Context, principalID, encoded, mediaType string) (StagedMedia, error) {
	encoded = strings.TrimSpace(encoded)
	if encoded == "" {
		return StagedMedia{}, errs.InvalidArgument("base64", "base64 data is required")
	}
	// Accept optional data URL prefix such as "data:image/jpeg;base64,...".
	if strings.HasPrefix(strings.ToLower(encoded), "data:") {
		if _, after, ok := strings.Cut(encoded, ","); ok {
			encoded = strings.TrimSpace(after)
		}
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		data, err = base64.RawStdEncoding.DecodeString(encoded)
		if err != nil {
			return StagedMedia{}, errs.InvalidArgument("base64", "invalid base64 encoding")
		}
	}
	if int64(len(data)) > s.maxFetchBytes {
		return StagedMedia{}, mediaInvalid(
			"bytes",
			s.maxFetchBytes,
			int64(len(data)),
			fmt.Sprintf("decoded media size %d exceeds maximum %d bytes; media is not transcoded", len(data), s.maxFetchBytes),
		)
	}
	return s.stageBytes(ctx, principalID, "", mediaType, data)
}

func (s *Stager) stageBytes(ctx context.Context, principalID, filename, mediaType string, data []byte) (StagedMedia, error) {
	if s.db == nil {
		return StagedMedia{}, errs.New(errs.CodeInternal, "stager database is not configured")
	}
	if s.host == nil {
		return StagedMedia{}, errs.New(errs.CodeInternal, "media host is not configured")
	}
	principalID = strings.TrimSpace(principalID)
	if principalID == "" {
		return StagedMedia{}, errs.InvalidArgument("principal_id", "principal_id is required")
	}

	// Validate BEFORE uploading anything (STORY-06-02 AC8).
	validated, err := Validate(mediaType, filename, data, MediaMeta{})
	if err != nil {
		return StagedMedia{}, err
	}

	now := s.clk.Now().UTC()
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])

	var key string
	if s.host.Name() == "self" {
		key, err = GenerateHexKey(validated.Ext)
	} else {
		key, err = GenerateS3Key(now, validated.Ext)
	}
	if err != nil {
		return StagedMedia{}, err
	}

	ttl := s.defaultTTL
	downloadsLeft := 0
	if info, ok := s.host.(hostPolicyInfo); ok {
		if d := info.DefaultTTL(); d > 0 {
			ttl = d
		}
		downloadsLeft = info.DefaultDownloadsLeft()
	}

	hostedURL, err := s.host.Put(ctx, key, validated.Meta.ContentType, data, ttl)
	if err != nil {
		return StagedMedia{}, err
	}

	id := s.ids.New("sm")
	expiresAt := now.Add(ttl)

	rec := probeStatusRecord{
		State:      StateStaged,
		Width:      validated.Meta.Width,
		Height:     validated.Meta.Height,
		Format:     validated.Meta.Format,
		VideoCodec: validated.Meta.Codec,
		AudioCodec: validated.Meta.AudioCodec,
		Duration:   validated.Meta.Duration,
	}
	if s.localFilesAllowed && strings.TrimSpace(filename) != "" {
		rec.LocalPath = strings.TrimSpace(filename)
	}
	headLen := min(len(data), 16)
	var headCopy []byte
	if headLen > 0 {
		headCopy = append([]byte(nil), data[:headLen]...)
		rec.HeadHex = hex.EncodeToString(headCopy)
	}
	var probeRes *ProbeResult
	if s.prober != nil {
		res, _ := s.prober.ProbeExpect(ctx, hostedURL, Expect{
			ContentType: validated.Meta.ContentType,
			Bytes:       validated.Meta.Bytes,
			Target:      validated.Target,
		})
		rec.setProbe(res)
		probeRes = &res
	}

	probeJSON, err := encodeProbeStatusRecord(rec)
	if err != nil {
		return StagedMedia{}, err
	}

	tx, err := s.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return StagedMedia{}, fmt.Errorf("media: begin stage tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	// Remove any standalone placeholder inserted by SelfHost.Put for this key.
	if _, err := tx.ExecContext(ctx, `DELETE FROM staged_media WHERE id = ?`, selfPlaceholderID(key)); err != nil {
		return StagedMedia{}, fmt.Errorf("media: cleaning self placeholder: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO staged_media (
			id, principal_id, host, key, url, content_type, bytes, sha256, expires_at, downloads_left, probe_status
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, id, principalID, s.host.Name(), key, hostedURL, validated.Meta.ContentType, validated.Meta.Bytes, digest, formatTimestamp(expiresAt), downloadsLeft, probeJSON); err != nil {
		return StagedMedia{}, fmt.Errorf("media: inserting staged_media row: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return StagedMedia{}, fmt.Errorf("media: commit stage tx: %w", err)
	}
	committed = true

	return StagedMedia{
		ID:            id,
		PrincipalID:   principalID,
		Host:          s.host.Name(),
		Key:           key,
		URL:           hostedURL,
		ContentType:   validated.Meta.ContentType,
		Bytes:         validated.Meta.Bytes,
		SHA256:        digest,
		ExpiresAt:     expiresAt,
		DownloadsLeft: downloadsLeft,
		State:         StateStaged,
		Probe:         probeRes,
		Width:         validated.Meta.Width,
		Height:        validated.Meta.Height,
		Format:        validated.Meta.Format,
		VideoCodec:    validated.Meta.Codec,
		AudioCodec:    validated.Meta.AudioCodec,
		Duration:      validated.Meta.Duration,
		LocalPath:     rec.LocalPath,
		Head:          headCopy,
	}, nil
}

// ProbeStaged probes the staged media row's URL and updates staged_media.probe_status JSON.
func (s *Stager) ProbeStaged(ctx context.Context, id string) (ProbeResult, error) {
	if s.prober == nil {
		return ProbeResult{}, errs.New(errs.CodeInternal, "prober is not configured")
	}
	row, rec, err := s.loadByID(ctx, id)
	if err != nil {
		return ProbeResult{}, err
	}
	if rec.State == StateReleased || row.URL == "" {
		return ProbeResult{}, errs.New(errs.CodeConflict, "staged media has already been released")
	}

	target, _ := resolveTarget("", formatFromContentType(row.ContentType))
	res, probeErr := s.prober.ProbeExpect(ctx, row.URL, Expect{
		ContentType: row.ContentType,
		Bytes:       row.Bytes,
		Target:      target,
	})
	rec.setProbe(res)
	encoded, err := encodeProbeStatusRecord(rec)
	if err != nil {
		return res, err
	}
	if _, err := s.db.SQL().ExecContext(ctx, `UPDATE staged_media SET probe_status = ? WHERE id = ?`, encoded, id); err != nil {
		return res, fmt.Errorf("media: updating probe_status: %w", err)
	}
	return res, probeErr
}

// Get returns one staged media item scoped strictly to principalID.
func (s *Stager) Get(ctx context.Context, principalID, id string) (StagedMedia, error) {
	item, _, err := s.loadForPrincipal(ctx, principalID, id)
	if err != nil {
		return StagedMedia{}, err
	}
	return item, nil
}

// ListOption customizes Stager.List.
type ListOption func(*listOpts)

type listOpts struct {
	state  MediaState
	limit  int
	cursor string
}

// WithListState filters List results to a specific MediaState.
func WithListState(state MediaState) ListOption {
	return func(o *listOpts) { o.state = state }
}

// WithListLimit caps the number of returned items (capped at MaxListLimit = 100).
func WithListLimit(limit int) ListOption {
	return func(o *listOpts) { o.limit = limit }
}

// WithListCursor returns items with ID > cursor.
func WithListCursor(cursor string) ListOption {
	return func(o *listOpts) { o.cursor = cursor }
}

// List returns staged media belonging strictly to principalID (STORY-06-06 AC1).
func (s *Stager) List(ctx context.Context, principalID string, opts ...ListOption) ([]StagedMedia, error) {
	cfg := listOpts{limit: MaxListLimit}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.limit <= 0 || cfg.limit > MaxListLimit {
		cfg.limit = MaxListLimit
	}

	rows, err := s.db.SQL().QueryContext(ctx, `
		SELECT id, principal_id, host, key, url, content_type, bytes, sha256, expires_at, downloads_left, probe_status
		FROM staged_media
		WHERE principal_id = ? AND id > ?
		ORDER BY id ASC
	`, principalID, cfg.cursor)
	if err != nil {
		return nil, fmt.Errorf("media: listing staged_media: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]StagedMedia, 0)
	for rows.Next() {
		item, _, err := scanStagedMedia(rows)
		if err != nil {
			return nil, err
		}
		if cfg.state != "" && item.State != cfg.state {
			continue
		}
		out = append(out, item)
		if len(out) >= cfg.limit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("media: iterating staged_media: %w", err)
	}
	return out, nil
}

// Attach associates a principal's staged media with opID. It fails with CodeNotFound
// for another principal's media and CodeConflict if already released or attached to
// another non-terminal operation (STORY-06-06).
func (s *Stager) Attach(ctx context.Context, principalID, id, opID string) error {
	if strings.TrimSpace(opID) == "" {
		return errs.InvalidArgument("op_id", "op_id is required")
	}
	_, rec, err := s.loadForPrincipal(ctx, principalID, id)
	if err != nil {
		return err
	}
	if rec.State == StateReleased {
		return errs.New(errs.CodeConflict, "staged media has already been released")
	}
	if rec.OpID != "" && rec.OpID != opID {
		phase, exists, err := s.lookupOpPhase(ctx, rec.OpID)
		if err != nil {
			return err
		}
		if exists && !isAutoReleaseTerminal(phase) {
			return errs.New(
				errs.CodeConflict,
				"staged media is already attached to an active operation",
				errs.WithDetails{"op_id": rec.OpID},
			)
		}
	}
	rec.State = StateAttached
	rec.OpID = opID
	encoded, err := encodeProbeStatusRecord(rec)
	if err != nil {
		return err
	}
	_, err = s.db.SQL().ExecContext(ctx, `UPDATE staged_media SET probe_status = ? WHERE id = ? AND principal_id = ?`, encoded, id, principalID)
	if err != nil {
		return fmt.Errorf("media: attaching staged_media: %w", err)
	}
	return nil
}

// Release deletes the object from MediaHost and marks the row released (clearing URL
// and downloads_left). Releasing an already-released row is idempotent and does not
// call MediaHost.Delete again. Releasing another principal's media returns CodeNotFound.
// Releasing media attached to a non-terminal operation returns CodeConflict{op_id}.
func (s *Stager) Release(ctx context.Context, principalID, id string) error {
	item, rec, err := s.loadForPrincipal(ctx, principalID, id)
	if err != nil {
		return err
	}
	if rec.State == StateReleased {
		return nil
	}
	if rec.OpID != "" {
		phase, exists, err := s.lookupOpPhase(ctx, rec.OpID)
		if err != nil {
			return err
		}
		if exists && !isAutoReleaseTerminal(phase) {
			return errs.New(
				errs.CodeConflict,
				"staged media is attached to an active operation",
				errs.WithDetails{"op_id": rec.OpID},
			)
		}
	}
	return s.releaseRow(ctx, item, rec)
}

// MarkPublished records when staged media id was published so AutoReleaseDue can
// release it after releaseDelay (default 10 min, NFR-COMP-2).
func (s *Stager) MarkPublished(ctx context.Context, id string, at time.Time) error {
	_, rec, err := s.loadByID(ctx, id)
	if err != nil {
		return err
	}
	if rec.State == StateReleased {
		return nil
	}
	t := at.UTC()
	rec.PublishedAt = &t
	encoded, err := encodeProbeStatusRecord(rec)
	if err != nil {
		return err
	}
	_, err = s.db.SQL().ExecContext(ctx, `UPDATE staged_media SET probe_status = ? WHERE id = ?`, encoded, id)
	if err != nil {
		return fmt.Errorf("media: marking staged media published: %w", err)
	}
	return nil
}

// AutoReleaseDue releases all due staged media:
//   - media marked published at least releaseDelay ago (default 10 min, NFR-COMP-2);
//   - media attached to a terminal op (PUBLISHED, FAILED, CANCELLED, EXPIRED) whose
//     updated_at is at least releaseDelay ago (never OUTCOME_UNKNOWN or PUBLISHING);
//   - unattached media whose expires_at <= now.
//
// If MediaHost.Delete fails for an item, that row remains unreleased so the next
// sweep retries it (STORY-06-06 AC8).
func (s *Stager) AutoReleaseDue(ctx context.Context) (int, error) {
	now := s.clk.Now().UTC()

	rows, err := s.db.SQL().QueryContext(ctx, `
		SELECT id, principal_id, host, key, url, content_type, bytes, sha256, expires_at, downloads_left, probe_status
		FROM staged_media
		WHERE principal_id != ''
		ORDER BY id ASC
	`)
	if err != nil {
		return 0, fmt.Errorf("media: querying staged_media for auto-release: %w", err)
	}

	type candidate struct {
		item StagedMedia
		rec  probeStatusRecord
	}
	var candidates []candidate
	for rows.Next() {
		item, rec, scanErr := scanStagedMedia(rows)
		if scanErr != nil {
			_ = rows.Close()
			return 0, scanErr
		}
		if rec.State == StateReleased {
			continue
		}
		candidates = append(candidates, candidate{item: item, rec: rec})
	}
	rowsErr := rows.Err()
	_ = rows.Close()
	if rowsErr != nil {
		return 0, fmt.Errorf("media: iterating auto-release candidates: %w", rowsErr)
	}

	released := 0
	var errsList []error
	for _, c := range candidates {
		due, err := s.isDueForAutoRelease(ctx, c.item, c.rec, now)
		if err != nil {
			errsList = append(errsList, err)
			continue
		}
		if !due {
			continue
		}
		if err := s.releaseRow(ctx, c.item, c.rec); err != nil {
			errsList = append(errsList, err)
			continue
		}
		released++
	}
	return released, errors.Join(errsList...)
}

func (s *Stager) isDueForAutoRelease(ctx context.Context, item StagedMedia, rec probeStatusRecord, now time.Time) (bool, error) {
	// 1. Explicit MarkPublished timestamp.
	if rec.PublishedAt != nil {
		if !now.Before(rec.PublishedAt.UTC().Add(s.releaseDelay)) {
			return true, nil
		}
		// Still within grace window; do not expire early.
		return false, nil
	}

	// 2. Attached to an operation: release ONLY after terminal op phase + releaseDelay.
	// Never release OUTCOME_UNKNOWN or PUBLISHING (STORY-06-06 AC5).
	if rec.OpID != "" {
		phase, updatedAt, exists, err := s.lookupOpPhaseAndUpdatedAt(ctx, rec.OpID)
		if err != nil {
			return false, err
		}
		if !exists {
			return !item.ExpiresAt.IsZero() && !now.Before(item.ExpiresAt), nil
		}
		if !isAutoReleaseTerminal(phase) {
			return false, nil
		}
		return !now.Before(updatedAt.UTC().Add(s.releaseDelay)), nil
	}

	// 3. Unattached staged media past expires_at (NFR-COMP-2, STORY-06-06 AC6).
	return !item.ExpiresAt.IsZero() && !now.Before(item.ExpiresAt), nil
}

func (s *Stager) releaseRow(ctx context.Context, item StagedMedia, rec probeStatusRecord) error {
	if err := s.host.Delete(ctx, item.Key); err != nil {
		return err
	}
	now := s.clk.Now().UTC()
	rec.State = StateReleased
	rec.ReleasedAt = &now
	encoded, err := encodeProbeStatusRecord(rec)
	if err != nil {
		return err
	}
	if _, err := s.db.SQL().ExecContext(ctx, `
		UPDATE staged_media
		SET url = '', downloads_left = 0, probe_status = ?
		WHERE id = ?
	`, encoded, item.ID); err != nil {
		return fmt.Errorf("media: marking row released: %w", err)
	}
	return nil
}

func (s *Stager) loadByID(ctx context.Context, id string) (StagedMedia, probeStatusRecord, error) {
	row := s.db.SQL().QueryRowContext(ctx, `
		SELECT id, principal_id, host, key, url, content_type, bytes, sha256, expires_at, downloads_left, probe_status
		FROM staged_media
		WHERE id = ?
	`, id)
	item, rec, err := scanStagedMedia(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return StagedMedia{}, probeStatusRecord{}, errs.New(errs.CodeNotFound, "staged media not found", errs.WithDetails{"staged_media_id": id})
		}
		return StagedMedia{}, probeStatusRecord{}, err
	}
	return item, rec, nil
}

func (s *Stager) loadForPrincipal(ctx context.Context, principalID, id string) (StagedMedia, probeStatusRecord, error) {
	row := s.db.SQL().QueryRowContext(ctx, `
		SELECT id, principal_id, host, key, url, content_type, bytes, sha256, expires_at, downloads_left, probe_status
		FROM staged_media
		WHERE id = ? AND principal_id = ?
	`, id, principalID)
	item, rec, err := scanStagedMedia(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return StagedMedia{}, probeStatusRecord{}, errs.New(errs.CodeNotFound, "staged media not found", errs.WithDetails{"staged_media_id": id})
		}
		return StagedMedia{}, probeStatusRecord{}, err
	}
	return item, rec, nil
}

func (s *Stager) lookupOpPhase(ctx context.Context, opID string) (domain.Phase, bool, error) {
	phase, _, exists, err := s.lookupOpPhaseAndUpdatedAt(ctx, opID)
	return phase, exists, err
}

func (s *Stager) lookupOpPhaseAndUpdatedAt(ctx context.Context, opID string) (domain.Phase, time.Time, bool, error) {
	var (
		phaseStr   string
		updatedRaw string
	)
	err := s.db.SQL().QueryRowContext(ctx, `SELECT phase, updated_at FROM operations WHERE id = ?`, opID).Scan(&phaseStr, &updatedRaw)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", time.Time{}, false, nil
		}
		return "", time.Time{}, false, err
	}
	updatedAt, _ := parseTimestamp(updatedRaw)
	return domain.Phase(phaseStr), updatedAt, true, nil
}

func isAutoReleaseTerminal(p domain.Phase) bool {
	return p.IsTerminal()
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanStagedMedia(s rowScanner) (StagedMedia, probeStatusRecord, error) {
	var (
		item       StagedMedia
		expiresRaw string
		probeRaw   string
	)
	err := s.Scan(
		&item.ID,
		&item.PrincipalID,
		&item.Host,
		&item.Key,
		&item.URL,
		&item.ContentType,
		&item.Bytes,
		&item.SHA256,
		&expiresRaw,
		&item.DownloadsLeft,
		&probeRaw,
	)
	if err != nil {
		return StagedMedia{}, probeStatusRecord{}, err
	}
	if t, ok := parseTimestamp(expiresRaw); ok {
		item.ExpiresAt = t
	}
	rec := decodeProbeStatusRecord(probeRaw)
	item.State = rec.State
	item.OpID = rec.OpID
	item.PublishedAt = rec.PublishedAt
	item.ReleasedAt = rec.ReleasedAt
	item.Probe = rec.toProbeResult()
	item.Width = rec.Width
	item.Height = rec.Height
	item.Format = rec.Format
	item.VideoCodec = rec.VideoCodec
	item.AudioCodec = rec.AudioCodec
	item.Duration = rec.Duration
	item.LocalPath = rec.LocalPath
	if rec.HeadHex != "" {
		if b, decErr := hex.DecodeString(rec.HeadHex); decErr == nil {
			item.Head = b
		}
	}
	if item.State == StateReleased {
		item.URL = ""
	}
	return item, rec, nil
}

func formatFromContentType(ct string) string {
	switch normalizeMediaType(ct) {
	case "image/jpeg":
		return FormatJPEG
	case "image/png":
		return FormatPNG
	case "image/webp":
		return FormatWebP
	case "image/gif":
		return FormatGIF
	case "video/mp4":
		return FormatMP4
	case "video/quicktime":
		return FormatMOV
	default:
		return ""
	}
}

// AutoReleaser runs Stager.AutoReleaseDue on start and on every clock tick (STORY-06-06).
type AutoReleaser struct {
	stager   *Stager
	clk      clock.Clock
	interval time.Duration
}

// NewAutoReleaser builds a clock-driven periodic auto-release loop.
func NewAutoReleaser(stager *Stager, clk clock.Clock, interval time.Duration) *AutoReleaser {
	if clk == nil {
		clk = clock.Real{}
	}
	if interval <= 0 {
		interval = DefaultAutoReleaseInterval
	}
	return &AutoReleaser{
		stager:   stager,
		clk:      clk,
		interval: interval,
	}
}

// RunOnce executes one auto-release pass.
func (a *AutoReleaser) RunOnce(ctx context.Context) (int, error) {
	return a.stager.AutoReleaseDue(ctx)
}

// Start runs one pass immediately and then repeats every interval using clock.Clock
// until ctx is cancelled.
func (a *AutoReleaser) Start(ctx context.Context) error {
	_, _ = a.stager.AutoReleaseDue(ctx)
	for {
		timer := a.clk.NewTimer(a.interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C():
			_, _ = a.stager.AutoReleaseDue(ctx)
		}
	}
}

package mcpserver

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
	"github.com/salacoste/threads-instagram-mcp/internal/media/convert"
)

type probeOutput struct {
	OK          bool   `json:"ok"`
	Status      int    `json:"status"`
	ContentType string `json:"content_type,omitempty"`
	Bytes       int64  `json:"bytes,omitempty"`
	Reason      string `json:"reason"`
	At          string `json:"at,omitempty"`
	Via         string `json:"via,omitempty"`
}

func toProbeOutput(p *media.ProbeResult) *probeOutput {
	if p == nil {
		return nil
	}
	out := &probeOutput{
		OK:          p.OK,
		Status:      p.Status,
		ContentType: p.ContentType,
		Bytes:       p.Bytes,
		Reason:      p.Reason,
		Via:         p.Via,
	}
	if !p.At.IsZero() {
		out.At = p.At.UTC().Format(time.RFC3339)
	}
	return out
}

// ---- media_stage ---------------------------------------------------------------------

type mediaStageArgs struct {
	Path          string `json:"path"`
	URL           string `json:"url"`
	Base64        string `json:"base64"`
	ContentType   string `json:"content_type"`
	MediaType     string `json:"media_type"`
	Account       string `json:"account"`
	ConvertToJPEG bool   `json:"convert_to_jpeg"`
}

type mediaStageOutput struct {
	StagedMediaID string       `json:"staged_media_id"`
	URL           string       `json:"url"`
	ExpiresAt     string       `json:"expires_at"`
	ContentType   string       `json:"content_type"`
	Bytes         int64        `json:"bytes"`
	SHA256        string       `json:"sha256"`
	State         string       `json:"state"`
	Probe         *probeOutput `json:"probe"`
	ConvertedFrom string       `json:"converted_from,omitempty"`
}

func (s *Server) handleMediaStage(ctx context.Context, call Call) (Reply, error) {
	if s.opts.Stager == nil {
		return nil, errs.New(errs.CodeUnavailable, "media stager is not configured")
	}
	var args mediaStageArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}

	pathVal := strings.TrimSpace(args.Path)
	urlVal := strings.TrimSpace(args.URL)
	b64Val := strings.TrimSpace(args.Base64)

	sources := 0
	if pathVal != "" {
		sources++
	}
	if urlVal != "" {
		sources++
	}
	if b64Val != "" {
		sources++
	}
	if sources != 1 {
		return nil, errs.InvalidArgument("path", "exactly one of path, url, or base64 must be provided")
	}

	mediaType := strings.TrimSpace(args.MediaType)
	if mediaType == "" {
		mediaType = strings.TrimSpace(args.ContentType)
	}

	principal := callMetaFrom(ctx).principal

	var (
		staged        media.StagedMedia
		convertedFrom string
		err           error
	)
	switch {
	case pathVal != "":
		if s.opts.Config.Mode == "remote" {
			return nil, errs.InvalidArgument("path", "local file paths are not allowed in remote mode")
		}
		if args.ConvertToJPEG {
			staged, convertedFrom, err = s.stageConvertedFile(ctx, principal, pathVal, mediaType)
		} else {
			staged, err = s.opts.Stager.StageFile(ctx, principal, pathVal, mediaType)
		}
	case urlVal != "":
		staged, err = s.opts.Stager.StageURL(ctx, principal, urlVal, mediaType)
	default:
		if args.ConvertToJPEG {
			staged, convertedFrom, err = s.stageConvertedBase64(ctx, principal, b64Val, mediaType)
		} else {
			staged, err = s.opts.Stager.StageBase64(ctx, principal, b64Val, mediaType)
		}
	}
	if err != nil {
		return nil, err
	}

	out := mediaStageOutput{
		StagedMediaID: staged.ID,
		URL:           staged.URL,
		ExpiresAt:     staged.ExpiresAt.UTC().Format(time.RFC3339),
		ContentType:   staged.ContentType,
		Bytes:         staged.Bytes,
		SHA256:        staged.SHA256,
		State:         string(staged.State),
		Probe:         toProbeOutput(staged.Probe),
		ConvertedFrom: convertedFrom,
	}
	return Result{Structured: out}, nil
}

func (s *Server) stageConvertedFile(ctx context.Context, principal, pathVal, mediaType string) (media.StagedMedia, string, error) {
	abs, err := filepath.Abs(pathVal)
	if err != nil {
		return media.StagedMedia{}, "", errs.InvalidArgument("path", fmt.Sprintf("invalid path: %v", err))
	}
	// #nosec G304 -- local path is explicitly blocked in remote mode before reaching this helper.
	f, err := os.Open(abs)
	if err != nil {
		return media.StagedMedia{}, "", errs.New(errs.CodeNotFound, fmt.Sprintf("unable to open media file: %v", err))
	}
	raw, readErr := convert.ReadLimited(f, media.MaxImageBytes*2)
	_ = f.Close()
	if readErr != nil {
		return media.StagedMedia{}, "", readErr
	}
	if _, ok := convert.SniffConvertible(raw); !ok {
		staged, sErr := s.opts.Stager.StageFile(ctx, principal, pathVal, mediaType)
		return staged, "", sErr
	}
	res, cErr := convert.ToJPEG(raw)
	if cErr != nil {
		return media.StagedMedia{}, "", cErr
	}
	b64 := base64.StdEncoding.EncodeToString(res.JPEGBytes)
	staged, sErr := s.opts.Stager.StageBase64(ctx, principal, b64, "image/jpeg")
	return staged, res.ConvertedFrom, sErr
}

func (s *Server) stageConvertedBase64(ctx context.Context, principal, b64Val, mediaType string) (media.StagedMedia, string, error) {
	raw, err := base64.StdEncoding.DecodeString(b64Val)
	if err != nil {
		return media.StagedMedia{}, "", errs.InvalidArgument("base64", "invalid base64 payload")
	}
	if _, ok := convert.SniffConvertible(raw); !ok {
		staged, sErr := s.opts.Stager.StageBase64(ctx, principal, b64Val, mediaType)
		return staged, "", sErr
	}
	res, cErr := convert.ToJPEG(raw)
	if cErr != nil {
		return media.StagedMedia{}, "", cErr
	}
	jpegB64 := base64.StdEncoding.EncodeToString(res.JPEGBytes)
	staged, sErr := s.opts.Stager.StageBase64(ctx, principal, jpegB64, "image/jpeg")
	return staged, res.ConvertedFrom, sErr
}

// ---- media_list ----------------------------------------------------------------------

type mediaListArgs struct {
	State  string `json:"state"`
	Limit  *int   `json:"limit"`
	Cursor string `json:"cursor"`
}

type mediaListItem struct {
	StagedMediaID string       `json:"staged_media_id"`
	URL           *string      `json:"url"`
	ContentType   string       `json:"content_type"`
	Bytes         int64        `json:"bytes"`
	SHA256        string       `json:"sha256"`
	ExpiresAt     string       `json:"expires_at"`
	State         string       `json:"state"`
	OpID          string       `json:"op_id,omitempty"`
	Probe         *probeOutput `json:"probe"`
}

type mediaListOutput struct {
	Items []mediaListItem `json:"items"`
}

func (s *Server) handleMediaList(ctx context.Context, call Call) (Reply, error) {
	if s.opts.Stager == nil {
		return nil, errs.New(errs.CodeUnavailable, "media stager is not configured")
	}
	var args mediaListArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}

	var listOpts []media.ListOption
	if st := strings.TrimSpace(args.State); st != "" {
		switch st {
		case string(media.StateStaged):
			listOpts = append(listOpts, media.WithListState(media.StateStaged))
		case string(media.StateAttached):
			listOpts = append(listOpts, media.WithListState(media.StateAttached))
		case string(media.StateReleased):
			listOpts = append(listOpts, media.WithListState(media.StateReleased))
		default:
			return nil, errs.InvalidArgument("state", "state must be staged, attached, or released")
		}
	}
	if args.Limit != nil {
		if *args.Limit < 1 || *args.Limit > media.MaxListLimit {
			return nil, errs.InvalidArgument("limit", fmt.Sprintf("limit must be between 1 and %d", media.MaxListLimit))
		}
		listOpts = append(listOpts, media.WithListLimit(*args.Limit))
	}
	if cur := strings.TrimSpace(args.Cursor); cur != "" {
		listOpts = append(listOpts, media.WithListCursor(cur))
	}

	principal := callMetaFrom(ctx).principal
	rows, err := s.opts.Stager.List(ctx, principal, listOpts...)
	if err != nil {
		return nil, err
	}

	items := make([]mediaListItem, 0, len(rows))
	for _, r := range rows {
		var urlPtr *string
		if r.State != media.StateReleased && r.URL != "" {
			u := r.URL
			urlPtr = &u
		}
		items = append(items, mediaListItem{
			StagedMediaID: r.ID,
			URL:           urlPtr,
			ContentType:   r.ContentType,
			Bytes:         r.Bytes,
			SHA256:        r.SHA256,
			ExpiresAt:     r.ExpiresAt.UTC().Format(time.RFC3339),
			State:         string(r.State),
			OpID:          r.OpID,
			Probe:         toProbeOutput(r.Probe),
		})
	}
	return Result{Structured: mediaListOutput{Items: items}}, nil
}

// ---- media_release -------------------------------------------------------------------

type mediaReleaseArgs struct {
	StagedMediaID string `json:"staged_media_id"`
}

type mediaReleaseOutput struct {
	StagedMediaID string `json:"staged_media_id"`
	Released      bool   `json:"released"`
	State         string `json:"state"`
}

func (s *Server) handleMediaRelease(ctx context.Context, call Call) (Reply, error) {
	if s.opts.Stager == nil {
		return nil, errs.New(errs.CodeUnavailable, "media stager is not configured")
	}
	var args mediaReleaseArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}
	id := strings.TrimSpace(args.StagedMediaID)
	if id == "" {
		return nil, errs.InvalidArgument("staged_media_id", "staged_media_id is required")
	}

	principal := callMetaFrom(ctx).principal
	if err := s.opts.Stager.Release(ctx, principal, id); err != nil {
		return nil, err
	}

	return Result{
		Structured: mediaReleaseOutput{
			StagedMediaID: id,
			Released:      true,
			State:         string(media.StateReleased),
		},
	}, nil
}

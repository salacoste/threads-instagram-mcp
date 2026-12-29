package mcpserver

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/media/transcode"
	"github.com/salacoste/threads-instagram-mcp/internal/publish"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

var (
	serverTranscoderMu sync.Mutex
	serverTranscoders  = map[*Server]transcode.Transcoder{}
)

// SetTranscoder attaches a configured Transcoder to this Server (called by Gate 10 app wiring).
func (s *Server) SetTranscoder(tc transcode.Transcoder) {
	serverTranscoderMu.Lock()
	defer serverTranscoderMu.Unlock()
	if tc == nil {
		delete(serverTranscoders, s)
		return
	}
	serverTranscoders[s] = tc
}

func (s *Server) hasExplicitTranscoder() bool {
	if s.opts.Transcoder != nil {
		return true
	}
	serverTranscoderMu.Lock()
	defer serverTranscoderMu.Unlock()
	return serverTranscoders[s] != nil
}

func (s *Server) transcoder() transcode.Transcoder {
	if s.opts.Transcoder != nil {
		return s.opts.Transcoder
	}
	serverTranscoderMu.Lock()
	defer serverTranscoderMu.Unlock()
	if tc, ok := serverTranscoders[s]; ok && tc != nil {
		return tc
	}
	tc := transcode.NewTranscoder(transcode.Config{
		Mode:         s.opts.Config.Mode,
		FFmpegPath:   s.opts.Config.Media.FFmpegPath,
		FFprobePath:  s.opts.Config.Media.FFprobePath,
		AllowHWAccel: strings.EqualFold(strings.TrimSpace(s.opts.Config.Media.FFmpegHWAccel), "auto"),
	})
	serverTranscoders[s] = tc
	return tc
}

type mediaPrepareVideoOutput struct {
	Phase             string               `json:"phase"`
	Action            string               `json:"action,omitempty"`
	EncoderUsed       string               `json:"encoder_used,omitempty"`
	Warnings          []string             `json:"warnings,omitempty"`
	OutputPath        string               `json:"output_path,omitempty"`
	StagedMediaID     string               `json:"staged_media_id,omitempty"`
	StagedURL         string               `json:"staged_url,omitempty"`
	SizeBytes         int64                `json:"size_bytes,omitempty"`
	ElapsedMS         int64                `json:"elapsed_ms,omitempty"`
	InputProbe        *transcode.ProbeInfo `json:"input_probe,omitempty"`
	OutputProbe       *transcode.ProbeInfo `json:"output_probe,omitempty"`
	FFmpegCommandHint string               `json:"ffmpeg_command_hint,omitempty"`
}

func (s *Server) handleMediaPrepareVideo(ctx context.Context, call Call) (Reply, error) {
	remoteMode := s.opts.Config.Mode == "remote"
	args, err := tools.ParseMediaPrepareVideoArgs(call.Args, remoteMode)
	if err != nil {
		return nil, err
	}

	target := transcode.TargetProfile(args.Target)
	aspect := transcode.AspectMode(args.AspectMode)
	tc := s.transcoder()
	cmdHint := transcode.FFmpegCommandHint(args.Path, target, aspect)

	if args.DryRun || s.opts.DryRun {
		probe, pErr := tc.Probe(ctx, args.Path)
		if pErr != nil {
			return nil, pErr
		}
		out := mediaPrepareVideoOutput{
			Phase:             "DRY_RUN",
			Action:            "validated_only",
			InputProbe:        &probe,
			FFmpegCommandHint: cmdHint,
		}
		return Result{
			Text:       fmt.Sprintf("Dry-run validated %s (%s %dx%d, %.1fs). Suggested command: %s", args.Path, probe.VideoCodec, probe.DisplayWidth, probe.DisplayHeight, probe.Duration.Seconds(), cmdHint),
			Structured: out,
		}, nil
	}

	hwMode := transcode.HWAccelNone
	if args.AllowHWAccel || strings.EqualFold(strings.TrimSpace(s.opts.Config.Media.FFmpegHWAccel), "auto") {
		hwMode = transcode.HWAccelAuto
	}
	res, err := transcode.RunNormalizeWithHWFallback(ctx, tc, transcode.NormalizeOptions{
		InputPath:      args.Path,
		Target:         target,
		AspectMode:     aspect,
		AllowRemuxOnly: args.FastRemux,
		AllowHWAccel:   args.AllowHWAccel,
		MaxOutputBytes: args.MaxOutputBytes,
		OnProgress:     publish.ReportProgress,
	}, hwMode)
	if err != nil {
		return nil, err
	}
	defer func() {
		if res.Cleanup != nil {
			_ = res.Cleanup()
		}
	}()

	out := mediaPrepareVideoOutput{
		Phase:       "COMPLETED",
		Action:      res.Action,
		EncoderUsed: res.EncoderUsed,
		Warnings:    res.Warnings,
		SizeBytes:   res.SizeBytes,
		ElapsedMS:   res.Elapsed.Milliseconds(),
		InputProbe:  &res.InputProbe,
		OutputProbe: &res.OutputProbe,
	}

	if args.OutputPath != "" {
		written, wErr := copyFileToConfinedExport(s.mediaKitExportDir(), args.OutputPath, ".mp4", res.OutputPath)
		if wErr != nil {
			return nil, wErr
		}
		out.OutputPath = written
	}

	if args.AutoStage {
		if s.opts.Stager == nil {
			return nil, errs.New(errs.CodeUnavailable, "media stager is not configured")
		}
		principal := callMetaFrom(ctx).principal
		staged, sErr := s.opts.Stager.StageFile(ctx, principal, res.OutputPath, "video/mp4")
		if sErr != nil {
			return nil, sErr
		}
		out.StagedMediaID = staged.ID
		out.StagedURL = staged.URL
	}

	return Result{
		Text:       fmt.Sprintf("Prepared %s video (%s via %s, %d bytes, %dms).", args.Target, res.Action, res.EncoderUsed, res.SizeBytes, res.Elapsed.Milliseconds()),
		Structured: out,
	}, nil
}

type mediaExtractCoverOutput struct {
	Phase             string                       `json:"phase"`
	OutputPath        string                       `json:"output_path,omitempty"`
	StagedMediaID     string                       `json:"staged_media_id,omitempty"`
	StagedURL         string                       `json:"staged_url,omitempty"`
	Width             int                          `json:"width,omitempty"`
	Height            int                          `json:"height,omitempty"`
	SizeBytes         int64                        `json:"size_bytes,omitempty"`
	Quality           int                          `json:"quality,omitempty"`
	TimestampMS       int64                        `json:"timestamp_ms,omitempty"`
	ContactSheetCount int                          `json:"contact_sheet_count,omitempty"`
	Columns           int                          `json:"columns,omitempty"`
	Rows              int                          `json:"rows,omitempty"`
	Tiles             []transcode.ContactSheetTile `json:"tiles,omitempty"`
	FFmpegCommandHint string                       `json:"ffmpeg_command_hint,omitempty"`
}

func (s *Server) handleMediaExtractCover(ctx context.Context, call Call) (Reply, error) {
	remoteMode := s.opts.Config.Mode == "remote"
	args, err := tools.ParseMediaExtractCoverArgs(call.Args, remoteMode)
	if err != nil {
		return nil, err
	}

	tc := s.transcoder()
	if args.ContactSheetCount > 0 {
		return s.handleMediaExtractContactSheet(ctx, tc, args)
	}
	if args.DryRun || s.opts.DryRun {
		probe, pErr := tc.Probe(ctx, args.Path)
		if pErr != nil {
			return nil, pErr
		}
		hint := fmt.Sprintf(`ffmpeg -ss %.3f -i %q -frames:v 1 -vf "scale='min(%d,iw)':-2,setsar=1" -q:v 2 cover.jpg`,
			float64(args.TimestampMS)/1000.0, args.Path, args.MaxWidth)
		out := mediaExtractCoverOutput{
			Phase:             "DRY_RUN",
			Width:             probe.DisplayWidth,
			Height:            probe.DisplayHeight,
			TimestampMS:       args.TimestampMS,
			FFmpegCommandHint: hint,
		}
		return Result{
			Text:       fmt.Sprintf("Dry-run validated cover extraction for %s (%dx%d). Suggested command: %s", args.Path, probe.DisplayWidth, probe.DisplayHeight, hint),
			Structured: out,
		}, nil
	}

	res, err := tc.ExtractCover(ctx, transcode.CoverOptions{
		InputPath:  args.Path,
		Strategy:   transcode.CoverStrategy(args.Strategy),
		Offset:     time.Duration(args.TimestampMS) * time.Millisecond,
		MaxWidth:   args.MaxWidth,
		OnProgress: publish.ReportProgress,
	})
	if err != nil {
		return nil, err
	}
	defer func() {
		if res.Cleanup != nil {
			_ = res.Cleanup()
		}
	}()

	out := mediaExtractCoverOutput{
		Phase:       "COMPLETED",
		Width:       res.Width,
		Height:      res.Height,
		SizeBytes:   res.SizeBytes,
		Quality:     res.Quality,
		TimestampMS: res.TimestampMS,
	}

	if args.OutputPath != "" {
		written, wErr := copyFileToConfinedExport(s.mediaKitExportDir(), args.OutputPath, ".jpg", res.OutputPath)
		if wErr != nil {
			return nil, wErr
		}
		out.OutputPath = written
	}

	if args.AutoStage {
		if s.opts.Stager == nil {
			return nil, errs.New(errs.CodeUnavailable, "media stager is not configured")
		}
		principal := callMetaFrom(ctx).principal
		staged, sErr := s.opts.Stager.StageFile(ctx, principal, res.OutputPath, "image/jpeg")
		if sErr != nil {
			return nil, sErr
		}
		out.StagedMediaID = staged.ID
		out.StagedURL = staged.URL
	}

	return Result{
		Text:       fmt.Sprintf("Extracted %dx%d JPEG cover (%d bytes, q=%d, t=%dms).", res.Width, res.Height, res.SizeBytes, res.Quality, res.TimestampMS),
		Structured: out,
	}, nil
}

func (s *Server) handleMediaExtractContactSheet(ctx context.Context, tc transcode.Transcoder, args tools.MediaExtractCoverArgs) (Reply, error) {
	if args.DryRun || s.opts.DryRun {
		probe, pErr := tc.Probe(ctx, args.Path)
		if pErr != nil {
			return nil, pErr
		}
		hint := transcode.ContactSheetCommandHint(args.Path, args.ContactSheetCount)
		out := mediaExtractCoverOutput{
			Phase:             "DRY_RUN",
			Width:             probe.DisplayWidth,
			Height:            probe.DisplayHeight,
			ContactSheetCount: args.ContactSheetCount,
			FFmpegCommandHint: hint,
		}
		return Result{
			Text:       fmt.Sprintf("Dry-run validated %d-frame contact sheet for %s (%dx%d). %s", args.ContactSheetCount, args.Path, probe.DisplayWidth, probe.DisplayHeight, hint),
			Structured: out,
		}, nil
	}

	res, err := transcode.ExtractContactSheet(ctx, tc, transcode.ContactSheetRequest{
		InputPath:  args.Path,
		Count:      args.ContactSheetCount,
		Mode:       s.opts.Config.Mode,
		OnProgress: publish.ReportProgress,
	})
	if err != nil {
		return nil, err
	}
	defer func() {
		if res.Cleanup != nil {
			_ = res.Cleanup()
		}
	}()

	out := mediaExtractCoverOutput{
		Phase:             "COMPLETED",
		Width:             res.Width,
		Height:            res.Height,
		SizeBytes:         res.SizeBytes,
		Quality:           res.Quality,
		ContactSheetCount: res.Count,
		Columns:           res.Columns,
		Rows:              res.Rows,
		Tiles:             res.Tiles,
	}

	if args.OutputPath != "" {
		written, wErr := copyFileToConfinedExport(s.mediaKitExportDir(), args.OutputPath, ".jpg", res.OutputPath)
		if wErr != nil {
			return nil, wErr
		}
		out.OutputPath = written
	}

	return Result{
		Text:       fmt.Sprintf("Extracted %d-frame (%dx%d) JPEG contact sheet (%dx%d px, %d bytes, q=%d).", res.Count, res.Columns, res.Rows, res.Width, res.Height, res.SizeBytes, res.Quality),
		Structured: out,
	}, nil
}

func copyFileToConfinedExport(exportRoot, relPath, requiredExt, srcPath string) (string, error) {
	s := strings.TrimSpace(relPath)
	if s == "" || strings.HasPrefix(s, "/") || strings.HasPrefix(s, "\\") || filepath.IsAbs(s) || (len(s) >= 2 && s[1] == ':') {
		return "", errs.InvalidArgument("output_path", "output_path must be a relative path inside the export directory")
	}
	slashPath := strings.ReplaceAll(s, "\\", "/")
	for seg := range strings.SplitSeq(slashPath, "/") {
		if seg == ".." {
			return "", errs.InvalidArgument("output_path", "output_path must not contain '..' traversal")
		}
	}
	clean := path.Clean(slashPath)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", errs.InvalidArgument("output_path", "output_path must stay inside the export directory")
	}
	ext := strings.ToLower(path.Ext(clean))
	if requiredExt == ".jpg" && ext != ".jpg" && ext != ".jpeg" {
		return "", errs.InvalidArgument("output_path", "output_path must end with .jpg or .jpeg")
	}
	if requiredExt == ".mp4" && ext != ".mp4" {
		return "", errs.InvalidArgument("output_path", "output_path must end with .mp4")
	}

	if err := os.MkdirAll(exportRoot, 0o700); err != nil {
		return "", errs.New(errs.CodeInternal, fmt.Sprintf("unable to create export directory: %v", err))
	}
	root, err := os.OpenRoot(exportRoot)
	if err != nil {
		return "", errs.New(errs.CodeInternal, fmt.Sprintf("unable to open confined export root: %v", err))
	}
	defer func() { _ = root.Close() }()

	if dir := path.Dir(clean); dir != "." && dir != "" {
		parts := strings.Split(dir, "/")
		cur := ""
		for _, p := range parts {
			if p == "" || p == "." {
				continue
			}
			if cur == "" {
				cur = p
			} else {
				cur = cur + "/" + p
			}
			if mErr := root.Mkdir(cur, 0o700); mErr != nil && !os.IsExist(mErr) {
				return "", errs.InvalidArgument("output_path", fmt.Sprintf("unable to create export subdirectory: %v", mErr))
			}
		}
	}

	// #nosec G304 -- srcPath is produced inside a confined 0700 transcode job directory.
	src, err := os.Open(srcPath)
	if err != nil {
		return "", errs.New(errs.CodeInternal, fmt.Sprintf("unable to open prepared media output: %v", err))
	}
	defer func() { _ = src.Close() }()

	dst, err := root.OpenFile(clean, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", errs.InvalidArgument("output_path", fmt.Sprintf("unable to open confined output file: %v", err))
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		return "", errs.New(errs.CodeInternal, fmt.Sprintf("unable to write confined output file: %v", err))
	}
	if err := dst.Close(); err != nil {
		return "", errs.New(errs.CodeInternal, fmt.Sprintf("unable to close confined output file: %v", err))
	}
	return filepath.Join(exportRoot, filepath.FromSlash(clean)), nil
}

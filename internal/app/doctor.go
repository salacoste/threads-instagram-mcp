package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/config"
	"github.com/salacoste/threads-instagram-mcp/internal/doctor"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
	"github.com/salacoste/threads-instagram-mcp/internal/media/transcode"
	"github.com/salacoste/threads-instagram-mcp/internal/netguard"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

type doctorOpts struct {
	mediaHost              string
	publicURL              string
	mediaURL               string
	probeURL               string
	probeVia               string
	check                  string
	checkExplicit          bool
	mediaFlagExplicit      bool
	dbPath                 string
	dbPathExplicit         bool
	configPath             string
	mode                   string
	modeExplicit           bool
	logLevel               string
	logLevelExplicit       bool
	publicURLExplicit      bool
	toolsets               string
	toolsetsExplicit       bool
	kekFile                string
	principal              string
	allowInsecurePublicURL bool
	s3Endpoint             string
	s3Bucket               string
	s3Region               string
	s3AccessKey            string
	s3SecretKey            string
	s3PathStyle            string
	s3InsecureHTTP         bool
	ffmpegPath             string
	ffprobePath            string
	jsonOutput             bool
}

func runDoctor(ctx context.Context, args []string, env map[string]string, stdout, stderr io.Writer) int {
	opts, showHelp, err := parseDoctorArgs(args, env)
	if showHelp {
		writeDoctorHelp(stdout)
		return 0
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "doctor: %v\n", err)
		return 2
	}

	clk := clock.Real{}
	var proberOpts []media.ProberOption
	if opts.probeVia != "" {
		guardClient := netguard.NewClient()
		proberOpts = append(proberOpts, media.WithProbeVia(opts.probeVia, guardClient))
	}
	prober := media.NewProber(nil, clk, proberOpts...)

	// Preserve Wave 2 media-only behavior when media flags (--media-host, --probe-url, etc.)
	// are passed without an explicit --check=... filter.
	if !opts.checkExplicit && opts.mediaFlagExplicit {
		report := runDoctorMediaCheck(ctx, opts, clk, prober, env)

		if opts.jsonOutput {
			if err := writeJSONLine(stdout, report); err != nil {
				_, _ = fmt.Fprintf(stderr, "doctor: marshal report: %v\n", err)
				return 1
			}
		} else if opts.mediaHost == "none" && opts.probeURL == "" {
			_, _ = fmt.Fprintln(stdout, "media.host OK host=none")
		} else {
			for _, line := range report.Lines() {
				_, _ = fmt.Fprintln(stdout, line)
			}
		}

		if !report.OK {
			return 1
		}
		return 0
	}

	return runDoctorFull(ctx, opts, clk, prober, env, stdout, stderr)
}

func runDoctorFull(ctx context.Context, opts doctorOpts, clk clock.Clock, prober *media.Prober, env map[string]string, stdout, stderr io.Writer) int {
	secReg := obs.NewSecretRegistry()
	if v := strings.TrimSpace(env[secrets.EnvKEKVar]); v != "" {
		secReg.Register(v)
	}
	if opts.s3SecretKey != "" {
		secReg.Register(opts.s3SecretKey)
	}

	cfgArgs := buildDoctorConfigArgs(opts)
	cfgPath := opts.configPath
	if cfgPath == "" {
		cfgPath = strings.TrimSpace(env[config.EnvPrefix+"CONFIG"])
	}
	cfg, cfgErr := loadConfig(cfgArgs, env)

	// Resolve KEK provider.
	var kekProvider secrets.KEKProvider
	if opts.kekFile != "" {
		kekProvider = secrets.FileKEK(opts.kekFile)
	} else if strings.TrimSpace(env[secrets.EnvKEKVar]) != "" {
		p, pErr := resolveKEKProvider("", secrets.EnvKEKVar, env, false)
		if pErr != nil {
			kekProvider = errKEKProvider{err: pErr}
		} else {
			kekProvider = p
		}
	} else {
		kekProvider = secrets.KEKChain(secrets.KeyringKEK(), secrets.EnvKEK())
	}

	// Open SQLite store without silently creating a missing database file.
	effectiveDBPath := opts.dbPath
	if effectiveDBPath == "" && cfgErr == nil {
		effectiveDBPath = cfg.DBPath
	}
	resolvedDB := resolveCLIDBPath(effectiveDBPath, env)
	var (
		db    *store.DB
		dbErr error
	)
	if cfgErr == nil {
		db, dbErr = openExistingDoctorDB(ctx, resolvedDB)
		if db != nil {
			defer func() { _ = db.Close() }()
		}
	}

	var mediaReport *media.DoctorReport
	if opts.mediaHost != "none" || opts.probeURL != "" {
		mr := runDoctorMediaCheck(ctx, opts, clk, prober, env)
		mediaReport = &mr
	}

	principal := opts.principal
	if principal == "" {
		principal = "local"
	}

	tc := transcode.NewTranscoder(transcode.Config{
		Mode:        cfg.Mode,
		FFmpegPath:  cfg.Media.FFmpegPath,
		FFprobePath: cfg.Media.FFprobePath,
	})

	runner := doctor.New(doctor.Deps{
		Clock:                  clk,
		Config:                 cfg,
		ConfigErr:              cfgErr,
		ConfigFile:             cfgPath,
		KEK:                    kekProvider,
		KEKFilePath:            opts.kekFile,
		DB:                     db,
		DBErr:                  dbErr,
		PrincipalID:            principal,
		MediaReport:            mediaReport,
		MediaProber:            prober,
		Transcoder:             tc,
		AllowInsecurePublicURL: opts.allowInsecurePublicURL,
		Secrets:                secReg,
	}, doctor.WithCheckFilter(opts.check))

	rep := runner.Run(ctx, opts.check)

	if opts.jsonOutput {
		raw, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "doctor: marshal report: %v\n", err)
			return 1
		}
		// Runner.Run already redacted every Check's Message, Hint, and Details via obs.RedactJSONWith.
		// Apply secReg.RedactString as defense-in-depth without clobbering the diagnostic "code" field.
		_, _ = fmt.Fprintln(stdout, secReg.RedactString(string(raw)))
	} else {
		for _, line := range rep.Lines() {
			_, _ = fmt.Fprintln(stdout, secReg.RedactString(line))
		}
	}

	return rep.ExitCode()
}

func buildDoctorConfigArgs(opts doctorOpts) []string {
	var args []string
	if opts.configPath != "" {
		args = append(args, "--config="+opts.configPath)
	}
	if opts.modeExplicit {
		args = append(args, "--mode="+opts.mode)
	}
	if opts.logLevelExplicit {
		args = append(args, "--log-level="+opts.logLevel)
	}
	if opts.publicURLExplicit {
		args = append(args, "--public-url="+opts.publicURL)
	}
	if opts.dbPathExplicit {
		args = append(args, "--db-path="+opts.dbPath)
	}
	if opts.toolsetsExplicit {
		args = append(args, "--toolsets="+opts.toolsets)
	}
	if opts.ffmpegPath != "" {
		args = append(args, "--ffmpeg-path="+opts.ffmpegPath)
	}
	if opts.ffprobePath != "" {
		args = append(args, "--ffprobe-path="+opts.ffprobePath)
	}
	return args
}

func openExistingDoctorDB(ctx context.Context, resolved string) (*store.DB, error) {
	if resolved != ":memory:" && !strings.HasPrefix(resolved, "file:") {
		info, err := os.Stat(resolved)
		if err != nil {
			return nil, err
		}
		if info == nil || info.IsDir() {
			return nil, fmt.Errorf("%q is a directory", resolved)
		}
	}
	return store.Open(ctx, resolved)
}

type errKEKProvider struct {
	err error
}

func (e errKEKProvider) KEK(_ context.Context) (string, []byte, error) {
	return "", nil, e.err
}

func writeDoctorHelp(w io.Writer) {
	_, _ = fmt.Fprintln(w, "usage: threads-instagram-mcp doctor [--check=all|media|config|kek|store|accounts|tokens_grant|quota_breakers|audit_chain|remote_security|app-review|intel] [--db-path=PATH] [--db=PATH] [--kek-file=PATH] [--config=PATH] [--mode=local|daemon|remote] [--log-level=debug|info|warn|error] [--toolsets=LIST] [--public-url=URL] [--principal=ID] [--allow-insecure-public-url] [--media-host=self|s3|none] [--media-url=presigned|public] [--probe-url=URL] [--probe-via=URL] [--ffmpeg-path=PATH] [--ffprobe-path=PATH] [--s3-endpoint=URL] [--s3-bucket=NAME] [--s3-region=REGION] [--s3-access-key=KEY] [--s3-secret-key=SECRET] [--s3-path-style=on|off] [--s3-insecure-http] [--json|--format=json|text] [--help|-h]")
	_, _ = fmt.Fprintln(w, "Exit codes: 0 all checks healthy (warnings allowed), 1 one or more checks failed, 2 invalid flags")
}

func parseDoctorArgs(args []string, env map[string]string) (doctorOpts, bool, error) {
	opts := doctorOpts{
		mediaHost:   strings.ToLower(strings.TrimSpace(env[config.EnvPrefix+"MEDIA_HOST"])),
		publicURL:   strings.TrimSpace(env[config.EnvPrefix+"PUBLIC_URL"]),
		mediaURL:    strings.ToLower(strings.TrimSpace(env[config.EnvPrefix+"MEDIA_URL"])),
		probeURL:    strings.TrimSpace(env[config.EnvPrefix+"PROBE_URL"]),
		probeVia:    strings.TrimSpace(env[config.EnvPrefix+"PROBE_VIA"]),
		check:       "all",
		kekFile:     strings.TrimSpace(env[config.EnvPrefix+"KEK_FILE"]),
		s3Endpoint:  strings.TrimSpace(env[config.EnvPrefix+"S3_ENDPOINT"]),
		s3Bucket:    strings.TrimSpace(env[config.EnvPrefix+"S3_BUCKET"]),
		s3Region:    strings.TrimSpace(env[config.EnvPrefix+"S3_REGION"]),
		s3AccessKey: strings.TrimSpace(env[config.EnvPrefix+"S3_ACCESS_KEY"]),
		s3SecretKey: strings.TrimSpace(env[config.EnvPrefix+"S3_SECRET_KEY"]),
		s3PathStyle: strings.TrimSpace(env[config.EnvPrefix+"S3_PATH_STYLE"]),
	}
	if opts.mediaHost == "" {
		opts.mediaHost = "none"
	}
	if v := strings.ToLower(strings.TrimSpace(env[config.EnvPrefix+"S3_INSECURE_HTTP"])); v == "1" || v == "true" {
		opts.s3InsecureHTTP = true
	}
	if v := strings.ToLower(strings.TrimSpace(env[config.EnvPrefix+"ALLOW_INSECURE_PUBLIC_URL"])); v == "1" || v == "true" {
		opts.allowInsecurePublicURL = true
	}

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if isHelpFlag(arg) {
			return doctorOpts{}, true, nil
		}
		if arg == "--json" || arg == "-json" {
			opts.jsonOutput = true
			continue
		}
		if arg == "--s3-insecure-http" || arg == "-s3-insecure-http" {
			opts.s3InsecureHTTP = true
			opts.mediaFlagExplicit = true
			continue
		}
		if arg == "--allow-insecure-public-url" || arg == "-allow-insecure-public-url" {
			opts.allowInsecurePublicURL = true
			continue
		}

		if _, nextIdx, matched, err := matchDoctorStringFlag(args, i, &opts); matched {
			if err != nil {
				return doctorOpts{}, false, err
			}
			i = nextIdx
			continue
		}
		return doctorOpts{}, false, fmt.Errorf("unknown flag or argument %q", arg)
	}

	switch opts.mediaHost {
	case "self", "s3", "none":
	default:
		return doctorOpts{}, false, fmt.Errorf("invalid --media-host %q (use self, s3, or none)", opts.mediaHost)
	}

	if opts.mediaURL != "" {
		switch opts.mediaURL {
		case media.S3URLModePresigned, media.S3URLModePublic:
		default:
			return doctorOpts{}, false, fmt.Errorf("invalid --media-url %q (use presigned or public)", opts.mediaURL)
		}
	} else if opts.mediaHost == "s3" {
		opts.mediaURL = media.S3URLModePresigned
	}

	switch opts.check {
	case "all", "media", "config", "kek", "store", "accounts", "tokens_grant", "quota_breakers", "audit_chain", "remote_security", "app-review", "app_review", "intel":
	default:
		return doctorOpts{}, false, fmt.Errorf("invalid --check %q (use all, media, config, kek, store, accounts, tokens_grant, quota_breakers, audit_chain, remote_security, app-review, or intel)", opts.check)
	}

	return opts, false, nil
}

func matchDoctorStringFlag(args []string, idx int, opts *doctorOpts) (string, int, bool, error) {
	flags := []struct {
		names     []string
		dst       *string
		lower     bool
		onMatched func()
	}{
		{[]string{"media-host"}, &opts.mediaHost, true, func() { opts.mediaFlagExplicit = true }},
		{[]string{"public-url"}, &opts.publicURL, false, func() { opts.publicURLExplicit = true }},
		{[]string{"media-url"}, &opts.mediaURL, true, func() { opts.mediaFlagExplicit = true }},
		{[]string{"probe-url"}, &opts.probeURL, false, func() { opts.mediaFlagExplicit = true }},
		{[]string{"probe-via"}, &opts.probeVia, false, func() { opts.mediaFlagExplicit = true }},
		{[]string{"check"}, &opts.check, true, func() { opts.checkExplicit = true }},
		{[]string{"db-path", "db"}, &opts.dbPath, false, func() { opts.dbPathExplicit = true }},
		{[]string{"config"}, &opts.configPath, false, nil},
		{[]string{"mode"}, &opts.mode, true, func() { opts.modeExplicit = true }},
		{[]string{"log-level"}, &opts.logLevel, true, func() { opts.logLevelExplicit = true }},
		{[]string{"toolsets"}, &opts.toolsets, false, func() { opts.toolsetsExplicit = true }},
		{[]string{"kek-file"}, &opts.kekFile, false, nil},
		{[]string{"principal"}, &opts.principal, false, nil},
		{[]string{"s3-endpoint"}, &opts.s3Endpoint, false, func() { opts.mediaFlagExplicit = true }},
		{[]string{"s3-bucket"}, &opts.s3Bucket, false, func() { opts.mediaFlagExplicit = true }},
		{[]string{"s3-region"}, &opts.s3Region, false, func() { opts.mediaFlagExplicit = true }},
		{[]string{"s3-access-key"}, &opts.s3AccessKey, false, func() { opts.mediaFlagExplicit = true }},
		{[]string{"s3-secret-key"}, &opts.s3SecretKey, false, func() { opts.mediaFlagExplicit = true }},
		{[]string{"s3-path-style"}, &opts.s3PathStyle, true, func() { opts.mediaFlagExplicit = true }},
		{[]string{"ffmpeg-path"}, &opts.ffmpegPath, false, nil},
		{[]string{"ffprobe-path"}, &opts.ffprobePath, false, nil},
	}

	for _, f := range flags {
		val, nextIdx, matched, err := matchValueFlag(args, idx, f.names...)
		if !matched {
			continue
		}
		if err != nil {
			return "", idx, true, err
		}
		trimmed := strings.TrimSpace(val)
		if f.lower {
			trimmed = strings.ToLower(trimmed)
		}
		*f.dst = trimmed
		if f.onMatched != nil {
			f.onMatched()
		}
		return trimmed, nextIdx, true, nil
	}

	if val, nextIdx, matched, err := matchValueFlag(args, idx, "format"); matched {
		if err != nil {
			return "", idx, true, err
		}
		switch strings.ToLower(strings.TrimSpace(val)) {
		case "json":
			opts.jsonOutput = true
		case "text":
			opts.jsonOutput = false
		default:
			return "", idx, true, fmt.Errorf("unsupported --format %q (use text or json)", val)
		}
		return val, nextIdx, true, nil
	}

	return "", idx, false, nil
}

func runDoctorMediaCheck(ctx context.Context, opts doctorOpts, clk clock.Clock, prober *media.Prober, env map[string]string) media.DoctorReport {
	if opts.probeURL != "" {
		host := &directProbeHost{
			name: opts.mediaHost,
			url:  opts.probeURL,
		}
		report := media.DoctorCheck(ctx, host, prober)
		report.URLMode = opts.mediaURL
		report.Recommendation = media.Recommendation(report.Host, report.URLMode, &report.Probe)
		return report
	}

	switch opts.mediaHost {
	case "none":
		return media.DoctorReport{
			OK:      true,
			Host:    "none",
			StageOK: true,
			Probe: media.ProbeResult{
				OK:     true,
				Reason: "ok",
				At:     clk.Now().UTC(),
				Via:    "direct",
			},
			CleanupOK: true,
		}

	case "self":
		dbPath := opts.dbPath
		dbEnv := env
		if dbPath == "" && strings.TrimSpace(env[config.EnvPrefix+"DB_PATH"]) == "" {
			dbPath = ":memory:"
			dbEnv = nil
		}
		db, err := openAndMigrateCLIDB(ctx, dbPath, dbEnv)
		if err != nil {
			return media.DoctorReport{
				OK:         false,
				Host:       "self",
				StageError: fmt.Sprintf("open db: %v", err),
			}
		}
		defer func() { _ = db.Close() }()

		selfHost, err := media.NewSelfHost(db, clk, opts.publicURL, media.SelfHostOptions{})
		if err != nil {
			return media.DoctorReport{
				OK:         false,
				Host:       "self",
				StageError: err.Error(),
			}
		}
		return media.DoctorCheck(ctx, selfHost, prober)

	case "s3":
		s3Host, err := media.NewS3Host(media.S3Config{
			Endpoint:     opts.s3Endpoint,
			Bucket:       opts.s3Bucket,
			Region:       opts.s3Region,
			AccessKey:    opts.s3AccessKey,
			SecretKey:    opts.s3SecretKey,
			URLMode:      opts.mediaURL,
			PathStyle:    opts.s3PathStyle,
			InsecureHTTP: opts.s3InsecureHTTP,
			Clock:        clk,
		})
		if err != nil {
			return media.DoctorReport{
				OK:         false,
				Host:       "s3",
				URLMode:    opts.mediaURL,
				StageError: err.Error(),
			}
		}
		return media.DoctorCheck(ctx, s3Host, prober)

	default:
		return media.DoctorReport{
			OK:         false,
			Host:       opts.mediaHost,
			StageError: fmt.Sprintf("unsupported media host %q", opts.mediaHost),
		}
	}
}

type directProbeHost struct {
	name string
	url  string
}

func (h *directProbeHost) Name() string {
	if h.name == "" {
		return "none"
	}
	return h.name
}

func (h *directProbeHost) Put(_ context.Context, _, _ string, _ []byte, _ time.Duration) (string, error) {
	return h.url, nil
}

func (h *directProbeHost) Delete(_ context.Context, _ string) error {
	return nil
}

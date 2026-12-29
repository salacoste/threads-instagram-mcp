package installer

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pmezard/go-difflib/difflib"
)

// Options configures a client installation or dry-run diff preview.
type Options struct {
	Client     string
	ConfigPath string           // optional override for tests / custom paths
	BinaryPath string           // default "threads-instagram-mcp"
	Tools      string           // --tools
	Toolsets   string           // --toolsets
	ReadOnly   bool             // --readonly
	EnableIGDM bool             // --enable-ig-dm
	DryRun     bool             // --dry-run
	Now        func() time.Time // defaults to time.Now
}

// Result reports the outcome of Install.
type Result struct {
	Client     string
	ConfigPath string
	BackupPath string
	Changed    bool
	DryRun     bool
	Diff       string
	Content    string
}

// BuildArgs constructs the exact MCP server argument list for a client entry.
func BuildArgs(opts Options) []string {
	args := []string{"serve", "--mode=local"}
	if t := strings.TrimSpace(opts.Tools); t != "" {
		args = append(args, "--tools="+t)
	}
	if ts := strings.TrimSpace(opts.Toolsets); ts != "" {
		args = append(args, "--toolsets="+ts)
	}
	if opts.ReadOnly {
		args = append(args, "--readonly")
	}
	if opts.EnableIGDM {
		args = append(args, "--enable-ig-dm")
	}
	return args
}

// Install computes the updated configuration for opts.Client, produces a unified diff,
// and unless opts.DryRun is true, writes a timestamped .bak backup (if the file exists)
// and atomically renames the new configuration into place.
func Install(opts Options) (Result, error) {
	spec, err := lookupClient(opts.Client)
	if err != nil {
		return Result{}, err
	}

	configPath := strings.TrimSpace(opts.ConfigPath)
	if configPath == "" {
		configPath, err = DefaultConfigPath(spec.name)
		if err != nil {
			return Result{}, err
		}
	}

	binary := strings.TrimSpace(opts.BinaryPath)
	if binary == "" {
		binary = ServerName
	}
	args := BuildArgs(opts)

	var (
		oldBytes []byte
		existed  bool
		origMode os.FileMode = 0o600
	)
	info, statErr := os.Stat(configPath)
	switch {
	case statErr == nil:
		if info.IsDir() {
			return Result{}, fmt.Errorf("%w: %s is a directory", ErrInvalidConfig, configPath)
		}
		existed = true
		origMode = info.Mode().Perm()
		if origMode == 0 {
			origMode = 0o600
		}
		oldBytes, err = os.ReadFile(configPath) // #nosec G304 -- user-configured or canonical client config path
		if err != nil {
			return Result{}, fmt.Errorf("read existing config %s: %w", configPath, err)
		}
	case errors.Is(statErr, os.ErrNotExist):
		existed = false
	default:
		return Result{}, fmt.Errorf("stat config %s: %w", configPath, statErr)
	}

	oldContent := string(oldBytes)
	var newContent string
	switch spec.format {
	case formatJSON:
		newContent, err = mergeJSONConfig(oldBytes, spec, binary, args)
	case formatTOML:
		newContent, err = mergeCodexTOML(oldContent, binary, args)
	default:
		return Result{}, fmt.Errorf("unsupported config format %q", spec.format)
	}
	if err != nil {
		return Result{}, err
	}

	diffText, err := difflib.GetUnifiedDiffString(difflib.UnifiedDiff{
		A:        difflib.SplitLines(oldContent),
		B:        difflib.SplitLines(newContent),
		FromFile: configPath + " (before)",
		ToFile:   configPath + " (after)",
		Context:  3,
	})
	if err != nil {
		return Result{}, fmt.Errorf("compute diff: %w", err)
	}

	changed := !existed || oldContent != newContent
	res := Result{
		Client:     spec.name,
		ConfigPath: configPath,
		Changed:    changed,
		DryRun:     opts.DryRun,
		Diff:       diffText,
		Content:    newContent,
	}

	if opts.DryRun || !changed {
		return res, nil
	}

	dir := filepath.Dir(configPath)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return Result{}, fmt.Errorf("create config directory %s: %w", dir, err)
	}

	if existed {
		nowFn := opts.Now
		if nowFn == nil {
			nowFn = time.Now
		}
		ts := nowFn().UTC().Format("20060102T150405Z")
		backupPath := fmt.Sprintf("%s.%s.bak", configPath, ts)
		if err := writeFileAtomic(backupPath, oldBytes, origMode); err != nil {
			return Result{}, fmt.Errorf("write backup %s: %w", backupPath, err)
		}
		res.BackupPath = backupPath
	}

	if err := writeFileAtomic(configPath, []byte(newContent), origMode); err != nil {
		return Result{}, fmt.Errorf("write config %s: %w", configPath, err)
	}

	return res, nil
}

func mergeJSONConfig(existing []byte, spec clientSpec, binary string, args []string) (string, error) {
	doc := make(map[string]any)
	trimmed := bytes.TrimSpace(existing)
	if len(trimmed) > 0 {
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		var parsed any
		if err := dec.Decode(&parsed); err != nil {
			return "", fmt.Errorf("%w: invalid JSON: %v", ErrInvalidConfig, err)
		}
		// Reject trailing garbage after the root JSON value.
		var trailing any
		if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
			return "", fmt.Errorf("%w: invalid JSON: trailing tokens after root object", ErrInvalidConfig)
		}
		obj, ok := parsed.(map[string]any)
		if !ok {
			return "", fmt.Errorf("%w: expected top-level JSON object", ErrInvalidConfig)
		}
		doc = obj
	}

	var servers map[string]any
	if rawServers, exists := doc[spec.serversKey]; !exists || rawServers == nil {
		servers = make(map[string]any)
	} else {
		m, ok := rawServers.(map[string]any)
		if !ok {
			return "", fmt.Errorf("%w: %q must be a JSON object", ErrInvalidConfig, spec.serversKey)
		}
		servers = m
	}

	entry := map[string]any{
		"command": binary,
		"args":    args,
	}
	if spec.includeStd {
		entry["type"] = "stdio"
	}

	servers[ServerName] = entry
	doc[spec.serversKey] = servers

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return "", fmt.Errorf("marshal JSON config: %w", err)
	}
	return buf.String(), nil
}

func writeFileAtomic(target string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(target)
	tmp, err := os.CreateTemp(dir, ".threads-instagram-mcp-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, target); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// Package config resolves flags, environment and the config file into one validated Config
// (STORY-01-09, NFR-PORT-3). Precedence: flags > env THREADS_INSTAGRAM_MCP_* > file.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// EnvPrefix is the prefix of every environment variable (owner decision D-10).
const EnvPrefix = "THREADS_INSTAGRAM_MCP_"

const (
	defaultMode                       = "local"
	defaultLogLevel                   = "info"
	defaultMissedGraceMinutes         = 60
	minMissedGraceMinutes             = 1
	maxMissedGraceMinutes             = 1440
	minAnalyticsSnapshotIntervalHours = 0
	maxAnalyticsSnapshotIntervalHours = 168

	hintMode                           = "use one of: local, daemon, remote"
	hintLogLevel                       = "use one of: debug, info, warn, error"
	hintBool                           = "use one of: true, false, 1, 0"
	hintMissedGraceMinutes             = "use an integer between 1 and 1440"
	hintAnalyticsSnapshotIntervalHours = "use 0 (manual-only) or an integer between 1 and 168"
)

// IGDM configures Instagram Direct Messaging (STORY-20-02).
type IGDM struct {
	Enabled           bool `json:"enabled"`
	HumanAgentEnabled bool `json:"human_agent_enabled"`
}

// Scheduler configures background scheduled-job execution (STORY-21-02 / FR-203).
type Scheduler struct {
	MissedGraceMinutes int `json:"missed_grace_minutes"`
}

// Analytics configures periodic longitudinal analytics snapshots (EPIC-28).
type Analytics struct {
	SnapshotIntervalHours int `json:"snapshot_interval_hours" yaml:"snapshot_interval_hours"`
}

// Config is the effective configuration (Wave 0 keys + Wave 6 IG DM + Wave 7 Scheduler + Wave 8 Analytics).
type Config struct {
	Mode      string    `json:"mode"`       // local | daemon | remote
	LogLevel  string    `json:"log_level"`  // debug | info | warn | error
	Toolsets  []string  `json:"toolsets"`   // enabled toolsets
	ReadOnly  bool      `json:"readonly"`   // refuse every write tool
	PublicURL string    `json:"public_url"` // required for mode remote
	DBPath    string    `json:"db_path"`
	Config    string    `json:"config"` // path of the config file, if any
	IGDM      IGDM      `json:"ig_dm,omitempty"`
	Scheduler Scheduler `json:"scheduler,omitempty"`
	Analytics Analytics `json:"analytics,omitempty" yaml:"analytics,omitempty"`
}

// Warnings returns non-fatal configuration warnings (for example requesting toolset ig.dm
// without --enable-ig-dm).
func (c Config) Warnings() []string {
	if c.IGDM.Enabled {
		return nil
	}
	for _, ts := range c.Toolsets {
		if strings.TrimSpace(ts) == "ig.dm" {
			return []string{"ig.dm requires --enable-ig-dm"}
		}
	}
	return nil
}

// Sources are the three inputs of Load. Nothing is read from the process environment or the disk by Load itself.
type Sources struct {
	// Args are the flags, without the subcommand, in the form --key=value (booleans: --readonly or --readonly=true).
	// Boolean env values: "1" and "true" mean true, "0" and "false" mean false.
	// Flag names equal the config keys with underscores replaced by dashes (--log-level, --public-url, --db-path).
	Args []string
	// Env holds environment variables by full name, for example THREADS_INSTAGRAM_MCP_TOOLSETS.
	Env map[string]string
	// File is the content of the YAML config file (the caller reads the path given by --config or
	// THREADS_INSTAGRAM_MCP_CONFIG). Nil means no file. File keys equal the config keys.
	File []byte
}

// KeyError is a validation error that names the offending key.
type KeyError struct {
	Key   string // config key, for example "log_level"
	Value string // offending value; empty if the problem is a missing key
	Hint  string // what to do, for example "use one of: debug, info, warn, error"
}

// Error formats the configuration key error with its actionable hint.
func (e *KeyError) Error() string {
	if e == nil {
		return ""
	}
	if e.Value != "" {
		return fmt.Sprintf("%s (%q): %s", e.Key, e.Value, e.Hint)
	}
	return fmt.Sprintf("%s: %s", e.Key, e.Hint)
}

// Load merges the sources by precedence and validates the result. Every error is a *KeyError.
func Load(src Sources) (Config, error) {
	cfg := Config{
		Mode:     defaultMode,
		LogLevel: defaultLogLevel,
		Scheduler: Scheduler{
			MissedGraceMinutes: defaultMissedGraceMinutes,
		},
	}

	if err := applyFile(&cfg, src.File); err != nil {
		return Config{}, err
	}
	if err := applyEnv(&cfg, src.Env); err != nil {
		return Config{}, err
	}
	if err := applyArgs(&cfg, src.Args); err != nil {
		return Config{}, err
	}
	if err := validate(cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func applyFile(cfg *Config, raw []byte) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return &KeyError{Key: "config", Hint: fmt.Sprintf("invalid YAML: %v", err)}
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		return nil
	}
	root := doc.Content[0]
	if root.Kind == yaml.ScalarNode && root.Tag == "!!null" {
		return nil
	}
	if root.Kind != yaml.MappingNode {
		return &KeyError{Key: "config", Hint: "config file top level must be a YAML mapping"}
	}

	for i := 0; i+1 < len(root.Content); i += 2 {
		keyNode := root.Content[i]
		valNode := root.Content[i+1]
		key := keyNode.Value

		if valNode.Kind == yaml.ScalarNode && valNode.Tag == "!!null" {
			if !isKnownKey(key) {
				return &KeyError{Key: key, Hint: "unknown configuration key"}
			}
			continue
		}

		switch key {
		case "mode":
			s, err := decodeYAMLString(key, valNode)
			if err != nil {
				return err
			}
			cfg.Mode = s
		case "log_level":
			s, err := decodeYAMLString(key, valNode)
			if err != nil {
				return err
			}
			cfg.LogLevel = s
		case "public_url":
			s, err := decodeYAMLString(key, valNode)
			if err != nil {
				return err
			}
			cfg.PublicURL = s
		case "db", "db_path":
			s, err := decodeYAMLString(key, valNode)
			if err != nil {
				return err
			}
			cfg.DBPath = s
		case "config":
			s, err := decodeYAMLString(key, valNode)
			if err != nil {
				return err
			}
			cfg.Config = s
		case "readonly":
			b, err := decodeYAMLBool(key, valNode)
			if err != nil {
				return err
			}
			cfg.ReadOnly = b
		case "toolsets":
			ts, err := decodeYAMLToolsets(valNode)
			if err != nil {
				return err
			}
			cfg.Toolsets = ts
		case "ig_dm":
			if err := decodeYAMLIGDM(&cfg.IGDM, valNode); err != nil {
				return err
			}
		case "scheduler":
			if err := decodeYAMLScheduler(&cfg.Scheduler, valNode); err != nil {
				return err
			}
		case "analytics":
			if err := decodeYAMLAnalytics(&cfg.Analytics, valNode); err != nil {
				return err
			}
		default:
			return &KeyError{
				Key:   key,
				Value: valNode.Value,
				Hint:  "unknown configuration key; allowed keys: mode, log_level, toolsets, readonly, public_url, db, db_path, config, ig_dm, scheduler, analytics",
			}
		}
	}
	return nil
}

func decodeYAMLIGDM(dst *IGDM, n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return &KeyError{Key: "ig_dm", Hint: "ig_dm must be a YAML mapping with keys: enabled, human_agent_enabled"}
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		subKey := n.Content[i].Value
		subVal := n.Content[i+1]
		if subVal.Kind == yaml.ScalarNode && subVal.Tag == "!!null" {
			if subKey != "enabled" && subKey != "human_agent_enabled" {
				return &KeyError{Key: "ig_dm." + subKey, Hint: "unknown configuration key"}
			}
			continue
		}
		switch subKey {
		case "enabled":
			b, err := decodeYAMLBool("ig_dm.enabled", subVal)
			if err != nil {
				return err
			}
			dst.Enabled = b
		case "human_agent_enabled":
			b, err := decodeYAMLBool("ig_dm.human_agent_enabled", subVal)
			if err != nil {
				return err
			}
			dst.HumanAgentEnabled = b
		default:
			return &KeyError{
				Key:   "ig_dm." + subKey,
				Value: subVal.Value,
				Hint:  "unknown configuration key; allowed keys under ig_dm: enabled, human_agent_enabled",
			}
		}
	}
	return nil
}

func decodeYAMLScheduler(dst *Scheduler, n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return &KeyError{Key: "scheduler", Hint: "scheduler must be a YAML mapping with keys: missed_grace_minutes"}
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		subKey := n.Content[i].Value
		subVal := n.Content[i+1]
		if subVal.Kind == yaml.ScalarNode && subVal.Tag == "!!null" {
			if subKey != "missed_grace_minutes" {
				return &KeyError{Key: "scheduler." + subKey, Hint: "unknown configuration key"}
			}
			continue
		}
		switch subKey {
		case "missed_grace_minutes":
			v, err := decodeYAMLInt("scheduler.missed_grace_minutes", subVal, hintMissedGraceMinutes)
			if err != nil {
				return err
			}
			dst.MissedGraceMinutes = v
		default:
			return &KeyError{
				Key:   "scheduler." + subKey,
				Value: subVal.Value,
				Hint:  "unknown configuration key; allowed keys under scheduler: missed_grace_minutes",
			}
		}
	}
	return nil
}

func decodeYAMLAnalytics(dst *Analytics, n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return &KeyError{Key: "analytics", Hint: "analytics must be a YAML mapping with keys: snapshot_interval_hours"}
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		subKey := n.Content[i].Value
		subVal := n.Content[i+1]
		if subVal.Kind == yaml.ScalarNode && subVal.Tag == "!!null" {
			if subKey != "snapshot_interval_hours" {
				return &KeyError{Key: "analytics." + subKey, Hint: "unknown configuration key"}
			}
			continue
		}
		switch subKey {
		case "snapshot_interval_hours":
			v, err := decodeYAMLInt("analytics.snapshot_interval_hours", subVal, hintAnalyticsSnapshotIntervalHours)
			if err != nil {
				return err
			}
			dst.SnapshotIntervalHours = v
		default:
			return &KeyError{
				Key:   "analytics." + subKey,
				Value: subVal.Value,
				Hint:  "unknown configuration key; allowed keys under analytics: snapshot_interval_hours",
			}
		}
	}
	return nil
}

func decodeYAMLInt(key string, n *yaml.Node, hint string) (int, error) {
	if n.Kind != yaml.ScalarNode {
		return 0, &KeyError{Key: key, Hint: hint}
	}
	var v int
	if err := n.Decode(&v); err != nil {
		return 0, &KeyError{Key: key, Value: n.Value, Hint: hint}
	}
	return v, nil
}

func isKnownKey(key string) bool {
	switch key {
	case "mode", "log_level", "toolsets", "readonly", "public_url", "db", "db_path", "config", "ig_dm", "scheduler", "analytics":
		return true
	default:
		return false
	}
}

func decodeYAMLString(key string, n *yaml.Node) (string, error) {
	if n.Kind != yaml.ScalarNode {
		return "", &KeyError{Key: key, Hint: "expected a string value"}
	}
	var s string
	if err := n.Decode(&s); err != nil {
		return "", &KeyError{Key: key, Value: n.Value, Hint: "expected a string value"}
	}
	return s, nil
}

func decodeYAMLBool(key string, n *yaml.Node) (bool, error) {
	if n.Kind != yaml.ScalarNode {
		return false, &KeyError{Key: key, Hint: "use true or false"}
	}
	var b bool
	if err := n.Decode(&b); err != nil {
		return false, &KeyError{Key: key, Value: n.Value, Hint: "use true or false"}
	}
	return b, nil
}

func decodeYAMLToolsets(n *yaml.Node) ([]string, error) {
	switch n.Kind {
	case yaml.ScalarNode:
		var s string
		if err := n.Decode(&s); err != nil {
			return nil, &KeyError{Key: "toolsets", Value: n.Value, Hint: "toolsets must be a string or list of strings"}
		}
		return parseCommaList(s), nil
	case yaml.SequenceNode:
		var list []string
		if err := n.Decode(&list); err != nil {
			return nil, &KeyError{Key: "toolsets", Hint: "toolsets must be a string or list of strings"}
		}
		out := make([]string, 0, len(list))
		for _, item := range list {
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out, nil
	case yaml.DocumentNode, yaml.MappingNode, yaml.AliasNode:
		return nil, &KeyError{Key: "toolsets", Hint: "toolsets must be a string or list of strings"}
	default:
		return nil, &KeyError{Key: "toolsets", Hint: "toolsets must be a string or list of strings"}
	}
}

func applyEnv(cfg *Config, env map[string]string) error {
	if len(env) == 0 {
		return nil
	}
	// Empty env value counts as unset.
	if v := env[EnvPrefix+"CONFIG"]; v != "" {
		cfg.Config = v
	}
	if v := env[EnvPrefix+"MODE"]; v != "" {
		cfg.Mode = v
	}
	if v := env[EnvPrefix+"LOG_LEVEL"]; v != "" {
		cfg.LogLevel = v
	}
	if v := env[EnvPrefix+"PUBLIC_URL"]; v != "" {
		cfg.PublicURL = v
	}
	if v := env[EnvPrefix+"DB_PATH"]; v != "" {
		cfg.DBPath = v
	}
	if v := env[EnvPrefix+"DB"]; v != "" {
		cfg.DBPath = v
	}
	if v := env[EnvPrefix+"TOOLSETS"]; v != "" {
		cfg.Toolsets = parseCommaList(v)
	}
	if v := env[EnvPrefix+"READONLY"]; v != "" {
		b, err := parseBool(v)
		if err != nil {
			return &KeyError{Key: "readonly", Value: v, Hint: hintBool}
		}
		cfg.ReadOnly = b
	}
	if v := env[EnvPrefix+"ENABLE_IG_DM"]; v != "" {
		b, err := parseBool(v)
		if err != nil {
			return &KeyError{Key: "enable_ig_dm", Value: v, Hint: hintBool}
		}
		cfg.IGDM.Enabled = b
	}
	if v := env[EnvPrefix+"IG_DM_HUMAN_AGENT"]; v != "" {
		b, err := parseBool(v)
		if err != nil {
			return &KeyError{Key: "ig_dm_human_agent", Value: v, Hint: hintBool}
		}
		cfg.IGDM.HumanAgentEnabled = b
	}
	if v := env[EnvPrefix+"MISSED_GRACE_MINUTES"]; v != "" {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return &KeyError{Key: "scheduler.missed_grace_minutes", Value: v, Hint: hintMissedGraceMinutes}
		}
		cfg.Scheduler.MissedGraceMinutes = n
	}
	if v := env[EnvPrefix+"ANALYTICS_SNAPSHOT_INTERVAL_HOURS"]; v != "" {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return &KeyError{Key: "analytics.snapshot_interval_hours", Value: v, Hint: hintAnalyticsSnapshotIntervalHours}
		}
		cfg.Analytics.SnapshotIntervalHours = n
	}
	return nil
}

func applyArgs(cfg *Config, args []string) error {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			return &KeyError{Key: "config", Value: arg, Hint: "unexpected positional argument"}
		}

		trimmed := strings.TrimPrefix(arg, "--")
		if trimmed == arg {
			trimmed = strings.TrimPrefix(arg, "-")
		}

		name, val, hasEq := strings.Cut(trimmed, "=")
		key := strings.ReplaceAll(name, "-", "_")

		if key == "readonly" {
			if !hasEq {
				cfg.ReadOnly = true
				continue
			}
			b, err := parseBool(val)
			if err != nil {
				return &KeyError{Key: "readonly", Value: val, Hint: hintBool}
			}
			cfg.ReadOnly = b
			continue
		}
		if key == "enable_ig_dm" {
			if !hasEq {
				cfg.IGDM.Enabled = true
				continue
			}
			b, err := parseBool(val)
			if err != nil {
				return &KeyError{Key: "enable_ig_dm", Value: val, Hint: hintBool}
			}
			cfg.IGDM.Enabled = b
			continue
		}
		if key == "ig_dm_human_agent" {
			if !hasEq {
				cfg.IGDM.HumanAgentEnabled = true
				continue
			}
			b, err := parseBool(val)
			if err != nil {
				return &KeyError{Key: "ig_dm_human_agent", Value: val, Hint: hintBool}
			}
			cfg.IGDM.HumanAgentEnabled = b
			continue
		}
		if key == "missed_grace_minutes" {
			if !hasEq {
				if i+1 >= len(args) {
					return &KeyError{Key: "scheduler.missed_grace_minutes", Hint: fmt.Sprintf("missing value for --%s", name)}
				}
				i++
				val = args[i]
			}
			n, err := strconv.Atoi(strings.TrimSpace(val))
			if err != nil {
				return &KeyError{Key: "scheduler.missed_grace_minutes", Value: val, Hint: hintMissedGraceMinutes}
			}
			cfg.Scheduler.MissedGraceMinutes = n
			continue
		}
		if key == "analytics_snapshot_interval_hours" {
			if !hasEq {
				if i+1 >= len(args) {
					return &KeyError{Key: "analytics.snapshot_interval_hours", Hint: fmt.Sprintf("missing value for --%s", name)}
				}
				i++
				val = args[i]
			}
			n, err := strconv.Atoi(strings.TrimSpace(val))
			if err != nil {
				return &KeyError{Key: "analytics.snapshot_interval_hours", Value: val, Hint: hintAnalyticsSnapshotIntervalHours}
			}
			cfg.Analytics.SnapshotIntervalHours = n
			continue
		}

		if !isKnownKey(key) {
			return &KeyError{Key: key, Value: val, Hint: "unknown configuration flag"}
		}

		if !hasEq {
			if i+1 >= len(args) {
				return &KeyError{Key: key, Hint: fmt.Sprintf("missing value for --%s", name)}
			}
			i++
			val = args[i]
		}

		switch key {
		case "mode":
			cfg.Mode = val
		case "log_level":
			cfg.LogLevel = val
		case "public_url":
			cfg.PublicURL = val
		case "db", "db_path":
			cfg.DBPath = val
		case "config":
			cfg.Config = val
		case "toolsets":
			cfg.Toolsets = parseCommaList(val)
		}
	}
	return nil
}

func validate(cfg Config) error {
	switch cfg.Mode {
	case "local", "daemon", "remote":
	default:
		return &KeyError{Key: "mode", Value: cfg.Mode, Hint: hintMode}
	}

	switch cfg.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return &KeyError{Key: "log_level", Value: cfg.LogLevel, Hint: hintLogLevel}
	}

	if cfg.Mode == "remote" && strings.TrimSpace(cfg.PublicURL) == "" {
		return &KeyError{
			Key:  "public_url",
			Hint: "set --public-url or public_url when mode is remote",
		}
	}

	if strings.TrimSpace(cfg.DBPath) != "" {
		if _, err := ParseDBURL(cfg.DBPath); err != nil {
			return err
		}
	}

	if cfg.Scheduler.MissedGraceMinutes < minMissedGraceMinutes || cfg.Scheduler.MissedGraceMinutes > maxMissedGraceMinutes {
		return &KeyError{
			Key:   "scheduler.missed_grace_minutes",
			Value: strconv.Itoa(cfg.Scheduler.MissedGraceMinutes),
			Hint:  hintMissedGraceMinutes,
		}
	}
	if cfg.Analytics.SnapshotIntervalHours < minAnalyticsSnapshotIntervalHours || cfg.Analytics.SnapshotIntervalHours > maxAnalyticsSnapshotIntervalHours {
		return &KeyError{
			Key:   "analytics.snapshot_interval_hours",
			Value: strconv.Itoa(cfg.Analytics.SnapshotIntervalHours),
			Hint:  hintAnalyticsSnapshotIntervalHours,
		}
	}
	return nil
}

func parseBool(s string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true":
		return true, nil
	case "0", "false":
		return false, nil
	default:
		return false, errors.New("invalid boolean")
	}
}

func parseCommaList(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

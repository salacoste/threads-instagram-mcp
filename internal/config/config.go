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
	defaultPrecreateLeadMinutes       = 10
	minPrecreateLeadMinutes           = 1
	maxPrecreateLeadMinutes           = 60
	minAnalyticsSnapshotIntervalHours = 0
	maxAnalyticsSnapshotIntervalHours = 168

	hintMode                           = "use one of: local, daemon, remote"
	hintLogLevel                       = "use one of: debug, info, warn, error"
	hintBool                           = "use one of: true, false, 1, 0"
	hintTools                          = "use one of: threads, instagram, read, creator, all"
	hintToolsConflict                  = "cannot specify both tools and toolsets; use one or the other"
	hintDisabledActions                = "use a comma-separated list or YAML sequence of non-empty tool names"
	hintMissedGraceMinutes             = "use an integer between 1 and 1440"
	hintPrecreateLeadMinutes           = "use an integer between 1 and 60"
	hintAnalyticsSnapshotIntervalHours = "use 0 (manual-only) or an integer between 1 and 168"
)

// IGDM configures Instagram Direct Messaging (STORY-20-02, STORY-30-05).
type IGDM struct {
	Enabled           bool `json:"enabled"`
	HumanAgentEnabled bool `json:"human_agent_enabled"`
	AutoDMEnabled     bool `json:"autodm_enabled,omitempty" yaml:"autodm_enabled,omitempty"`
}

// AutoDMActive reports whether Instagram AutoDM is active.
// Per NFR-30-1, AutoDM is disabled unless BOTH IGDM.Enabled and IGDM.AutoDMEnabled are true.
func (g IGDM) AutoDMActive() bool {
	return g.Enabled && g.AutoDMEnabled
}

// RemoteConfig configures remote MCP transport and OAuth behavior (Wave 9).
type RemoteConfig struct {
	StatelessDCR bool `json:"stateless_dcr,omitempty" yaml:"stateless_dcr,omitempty"`
}

// Scheduler configures background scheduled-job execution (STORY-21-02 / FR-203, STORY-29-04).
type Scheduler struct {
	MissedGraceMinutes   int `json:"missed_grace_minutes" yaml:"missed_grace_minutes"`
	PrecreateLeadMinutes int `json:"precreate_lead_minutes" yaml:"precreate_lead_minutes"`
}

// PolicyConfig configures runtime tool execution policy (STORY-29-03).
type PolicyConfig struct {
	DisabledActions []string `json:"disabled_actions,omitempty" yaml:"disabled_actions,omitempty"`
}

// Analytics configures periodic longitudinal analytics snapshots and PDF Media Kit export (EPIC-28, Wave 10).
type Analytics struct {
	SnapshotIntervalHours int    `json:"snapshot_interval_hours" yaml:"snapshot_interval_hours"`
	MediaKitDir           string `json:"media_kit_dir,omitempty" yaml:"media_kit_dir,omitempty"`
}

// MediaConfig configures optional external ffmpeg/ffprobe discovery (Wave 10).
type MediaConfig struct {
	FFmpegPath  string `json:"ffmpeg_path,omitempty" yaml:"ffmpeg_path,omitempty"`
	FFprobePath string `json:"ffprobe_path,omitempty" yaml:"ffprobe_path,omitempty"`
}

// WebUIConfig configures the opt-in embedded Web Studio (Wave 10).
type WebUIConfig struct {
	Enabled bool `json:"enabled,omitempty" yaml:"enabled,omitempty"`
}

// Config is the effective configuration (Wave 0 keys + Wave 6 IG DM + Wave 7 Scheduler + Wave 8 Analytics/Context/Policy + Wave 9 Opt-In Flags + Wave 10 Media/WebUI).
type Config struct {
	Mode        string       `json:"mode"`                         // local | daemon | remote
	LogLevel    string       `json:"log_level"`                    // debug | info | warn | error
	Tools       string       `json:"tools,omitempty" yaml:"tools"` // threads | instagram | read | creator | all
	Toolsets    []string     `json:"toolsets"`                     // enabled toolsets
	ReadOnly    bool         `json:"readonly"`                     // refuse every write tool
	DryRun      bool         `json:"dry_run,omitempty" yaml:"dry_run"`
	EnableMCPUI bool         `json:"enable_mcp_ui,omitempty" yaml:"enable_mcp_ui,omitempty"`
	PublicURL   string       `json:"public_url"` // required for mode remote
	DBPath      string       `json:"db_path"`
	Config      string       `json:"config"` // path of the config file, if any
	IGDM        IGDM         `json:"ig_dm,omitempty"`
	Remote      RemoteConfig `json:"remote,omitempty" yaml:"remote,omitempty"`
	Scheduler   Scheduler    `json:"scheduler,omitempty"`
	Analytics   Analytics    `json:"analytics,omitempty" yaml:"analytics,omitempty"`
	Media       MediaConfig  `json:"media,omitempty" yaml:"media,omitempty"`
	WebUI       WebUIConfig  `json:"web_ui,omitempty" yaml:"web_ui,omitempty"`
	Policy      PolicyConfig `json:"policy,omitempty" yaml:"policy,omitempty"`
}

// Warnings returns non-fatal configuration warnings (for example requesting toolset ig.dm
// or --enable-ig-autodm without --enable-ig-dm).
func (c Config) Warnings() []string {
	if c.IGDM.Enabled {
		return nil
	}
	var warnings []string
	for _, ts := range c.Toolsets {
		if strings.TrimSpace(ts) == "ig.dm" {
			warnings = append(warnings, "ig.dm requires --enable-ig-dm")
			break
		}
	}
	if c.IGDM.AutoDMEnabled {
		warnings = append(warnings, "ig_dm.autodm_enabled (--enable-ig-autodm) requires --enable-ig-dm (ig_dm.enabled=true); AutoDM remains disabled")
	}
	return warnings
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

type loadState struct {
	toolsSet    bool
	toolsetsSet bool
}

// Load merges the sources by precedence and validates the result. Every error is a *KeyError.
func Load(src Sources) (Config, error) {
	cfg := Config{
		Mode:     defaultMode,
		LogLevel: defaultLogLevel,
		Scheduler: Scheduler{
			MissedGraceMinutes:   defaultMissedGraceMinutes,
			PrecreateLeadMinutes: defaultPrecreateLeadMinutes,
		},
	}
	var st loadState

	if err := applyFile(&cfg, &st, src.File); err != nil {
		return Config{}, err
	}
	if err := applyEnv(&cfg, &st, src.Env); err != nil {
		return Config{}, err
	}
	if err := applyArgs(&cfg, &st, src.Args); err != nil {
		return Config{}, err
	}
	if st.toolsSet && st.toolsetsSet {
		return Config{}, &KeyError{
			Key:   "tools",
			Value: cfg.Tools,
			Hint:  hintToolsConflict,
		}
	}
	if cfg.Tools == "read" {
		cfg.ReadOnly = true
	}
	if err := validate(cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func applyFile(cfg *Config, st *loadState, raw []byte) error {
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
		case "dry_run":
			b, err := decodeYAMLBool(key, valNode)
			if err != nil {
				return err
			}
			cfg.DryRun = b
		case "enable_mcp_ui":
			b, err := decodeYAMLBool(key, valNode)
			if err != nil {
				return err
			}
			cfg.EnableMCPUI = b
		case "tools":
			s, err := decodeYAMLString(key, valNode)
			if err != nil {
				return err
			}
			cfg.Tools = strings.TrimSpace(s)
			if cfg.Tools != "" {
				st.toolsSet = true
			}
		case "toolsets":
			ts, err := decodeYAMLToolsets(valNode)
			if err != nil {
				return err
			}
			cfg.Toolsets = ts
			st.toolsetsSet = true
		case "ig_dm":
			if err := decodeYAMLIGDM(&cfg.IGDM, valNode); err != nil {
				return err
			}
		case "remote":
			if err := decodeYAMLRemote(&cfg.Remote, valNode); err != nil {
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
		case "media":
			if err := decodeYAMLMedia(&cfg.Media, valNode); err != nil {
				return err
			}
		case "web_ui":
			if err := decodeYAMLWebUI(&cfg.WebUI, valNode); err != nil {
				return err
			}
		case "policy":
			if err := decodeYAMLPolicy(&cfg.Policy, valNode); err != nil {
				return err
			}
		default:
			return &KeyError{
				Key:   key,
				Value: valNode.Value,
				Hint:  "unknown configuration key; allowed keys: mode, log_level, tools, toolsets, readonly, dry_run, enable_mcp_ui, public_url, db, db_path, config, ig_dm, remote, scheduler, analytics, media, web_ui, policy",
			}
		}
	}
	return nil
}

func decodeYAMLIGDM(dst *IGDM, n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return &KeyError{Key: "ig_dm", Hint: "ig_dm must be a YAML mapping with keys: enabled, human_agent_enabled, autodm_enabled"}
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		subKey := n.Content[i].Value
		subVal := n.Content[i+1]
		if subVal.Kind == yaml.ScalarNode && subVal.Tag == "!!null" {
			if subKey != "enabled" && subKey != "human_agent_enabled" && subKey != "autodm_enabled" {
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
		case "autodm_enabled":
			b, err := decodeYAMLBool("ig_dm.autodm_enabled", subVal)
			if err != nil {
				return err
			}
			dst.AutoDMEnabled = b
		default:
			return &KeyError{
				Key:   "ig_dm." + subKey,
				Value: subVal.Value,
				Hint:  "unknown configuration key; allowed keys under ig_dm: enabled, human_agent_enabled, autodm_enabled",
			}
		}
	}
	return nil
}

func decodeYAMLRemote(dst *RemoteConfig, n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return &KeyError{Key: "remote", Hint: "remote must be a YAML mapping with keys: stateless_dcr"}
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		subKey := n.Content[i].Value
		subVal := n.Content[i+1]
		if subVal.Kind == yaml.ScalarNode && subVal.Tag == "!!null" {
			if subKey != "stateless_dcr" {
				return &KeyError{Key: "remote." + subKey, Hint: "unknown configuration key"}
			}
			continue
		}
		switch subKey {
		case "stateless_dcr":
			b, err := decodeYAMLBool("remote.stateless_dcr", subVal)
			if err != nil {
				return err
			}
			dst.StatelessDCR = b
		default:
			return &KeyError{
				Key:   "remote." + subKey,
				Value: subVal.Value,
				Hint:  "unknown configuration key; allowed keys under remote: stateless_dcr",
			}
		}
	}
	return nil
}

func decodeYAMLScheduler(dst *Scheduler, n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return &KeyError{Key: "scheduler", Hint: "scheduler must be a YAML mapping with keys: missed_grace_minutes, precreate_lead_minutes"}
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		subKey := n.Content[i].Value
		subVal := n.Content[i+1]
		if subVal.Kind == yaml.ScalarNode && subVal.Tag == "!!null" {
			if subKey != "missed_grace_minutes" && subKey != "precreate_lead_minutes" {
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
		case "precreate_lead_minutes":
			v, err := decodeYAMLInt("scheduler.precreate_lead_minutes", subVal, hintPrecreateLeadMinutes)
			if err != nil {
				return err
			}
			dst.PrecreateLeadMinutes = v
		default:
			return &KeyError{
				Key:   "scheduler." + subKey,
				Value: subVal.Value,
				Hint:  "unknown configuration key; allowed keys under scheduler: missed_grace_minutes, precreate_lead_minutes",
			}
		}
	}
	return nil
}

func decodeYAMLPolicy(dst *PolicyConfig, n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return &KeyError{Key: "policy", Hint: "policy must be a YAML mapping with keys: disabled_actions"}
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		subKey := n.Content[i].Value
		subVal := n.Content[i+1]
		if subVal.Kind == yaml.ScalarNode && subVal.Tag == "!!null" {
			if subKey != "disabled_actions" {
				return &KeyError{Key: "policy." + subKey, Hint: "unknown configuration key"}
			}
			continue
		}
		switch subKey {
		case "disabled_actions":
			list, err := decodeYAMLDisabledActions(subVal)
			if err != nil {
				return err
			}
			dst.DisabledActions = list
		default:
			return &KeyError{
				Key:   "policy." + subKey,
				Value: subVal.Value,
				Hint:  "unknown configuration key; allowed keys under policy: disabled_actions",
			}
		}
	}
	return nil
}

func decodeYAMLDisabledActions(n *yaml.Node) ([]string, error) {
	switch n.Kind {
	case yaml.ScalarNode:
		var s string
		if err := n.Decode(&s); err != nil {
			return nil, &KeyError{Key: "policy.disabled_actions", Value: n.Value, Hint: hintDisabledActions}
		}
		return parseDisabledActionsComma(s, "policy.disabled_actions")
	case yaml.SequenceNode:
		var list []string
		if err := n.Decode(&list); err != nil {
			return nil, &KeyError{Key: "policy.disabled_actions", Hint: hintDisabledActions}
		}
		return normalizeDisabledActions(list, "policy.disabled_actions")
	case yaml.DocumentNode, yaml.MappingNode, yaml.AliasNode:
		return nil, &KeyError{Key: "policy.disabled_actions", Hint: hintDisabledActions}
	default:
		return nil, &KeyError{Key: "policy.disabled_actions", Hint: hintDisabledActions}
	}
}

func decodeYAMLAnalytics(dst *Analytics, n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return &KeyError{Key: "analytics", Hint: "analytics must be a YAML mapping with keys: snapshot_interval_hours, media_kit_dir"}
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		subKey := n.Content[i].Value
		subVal := n.Content[i+1]
		if subVal.Kind == yaml.ScalarNode && subVal.Tag == "!!null" {
			if subKey != "snapshot_interval_hours" && subKey != "media_kit_dir" {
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
		case "media_kit_dir":
			s, err := decodeYAMLString("analytics.media_kit_dir", subVal)
			if err != nil {
				return err
			}
			dst.MediaKitDir = strings.TrimSpace(s)
		default:
			return &KeyError{
				Key:   "analytics." + subKey,
				Value: subVal.Value,
				Hint:  "unknown configuration key; allowed keys under analytics: snapshot_interval_hours, media_kit_dir",
			}
		}
	}
	return nil
}

func decodeYAMLMedia(dst *MediaConfig, n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return &KeyError{Key: "media", Hint: "media must be a YAML mapping with keys: ffmpeg_path, ffprobe_path"}
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		subKey := n.Content[i].Value
		subVal := n.Content[i+1]
		if subVal.Kind == yaml.ScalarNode && subVal.Tag == "!!null" {
			if subKey != "ffmpeg_path" && subKey != "ffprobe_path" {
				return &KeyError{Key: "media." + subKey, Hint: "unknown configuration key"}
			}
			continue
		}
		switch subKey {
		case "ffmpeg_path":
			s, err := decodeYAMLString("media.ffmpeg_path", subVal)
			if err != nil {
				return err
			}
			dst.FFmpegPath = strings.TrimSpace(s)
		case "ffprobe_path":
			s, err := decodeYAMLString("media.ffprobe_path", subVal)
			if err != nil {
				return err
			}
			dst.FFprobePath = strings.TrimSpace(s)
		default:
			return &KeyError{
				Key:   "media." + subKey,
				Value: subVal.Value,
				Hint:  "unknown configuration key; allowed keys under media: ffmpeg_path, ffprobe_path",
			}
		}
	}
	return nil
}

func decodeYAMLWebUI(dst *WebUIConfig, n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return &KeyError{Key: "web_ui", Hint: "web_ui must be a YAML mapping with keys: enabled"}
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		subKey := n.Content[i].Value
		subVal := n.Content[i+1]
		if subVal.Kind == yaml.ScalarNode && subVal.Tag == "!!null" {
			if subKey != "enabled" {
				return &KeyError{Key: "web_ui." + subKey, Hint: "unknown configuration key"}
			}
			continue
		}
		switch subKey {
		case "enabled":
			b, err := decodeYAMLBool("web_ui.enabled", subVal)
			if err != nil {
				return err
			}
			dst.Enabled = b
		default:
			return &KeyError{
				Key:   "web_ui." + subKey,
				Value: subVal.Value,
				Hint:  "unknown configuration key; allowed keys under web_ui: enabled",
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
	case "mode", "log_level", "tools", "toolsets", "readonly", "dry_run", "enable_mcp_ui", "public_url", "db", "db_path", "config", "ig_dm", "remote", "scheduler", "analytics", "media", "web_ui", "policy":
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

func applyEnv(cfg *Config, st *loadState, env map[string]string) error {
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
	if v := env[EnvPrefix+"TOOLS"]; v != "" {
		cfg.Tools = strings.TrimSpace(v)
		if cfg.Tools != "" {
			st.toolsSet = true
		}
	}
	if v := env[EnvPrefix+"TOOLSETS"]; v != "" {
		cfg.Toolsets = parseCommaList(v)
		st.toolsetsSet = true
	}
	if v := env[EnvPrefix+"READONLY"]; v != "" {
		b, err := parseBool(v)
		if err != nil {
			return &KeyError{Key: "readonly", Value: v, Hint: hintBool}
		}
		cfg.ReadOnly = b
	}
	if v := env[EnvPrefix+"DRY_RUN"]; v != "" {
		b, err := parseBool(v)
		if err != nil {
			return &KeyError{Key: "dry_run", Value: v, Hint: hintBool}
		}
		cfg.DryRun = b
	}
	if v := env[EnvPrefix+"DISABLED_ACTIONS"]; v != "" {
		list, err := parseDisabledActionsComma(v, "policy.disabled_actions")
		if err != nil {
			return err
		}
		cfg.Policy.DisabledActions = list
	}
	if err := applyBoolEnv(&cfg.IGDM.Enabled, env, "ENABLE_IG_DM", "enable_ig_dm"); err != nil {
		return err
	}
	if err := applyBoolEnv(&cfg.IGDM.HumanAgentEnabled, env, "IG_DM_HUMAN_AGENT", "ig_dm_human_agent"); err != nil {
		return err
	}
	if err := applyBoolEnv(&cfg.IGDM.AutoDMEnabled, env, "IG_AUTODM_ENABLED", "ig_dm.autodm_enabled"); err != nil {
		return err
	}
	if err := applyBoolEnv(&cfg.Remote.StatelessDCR, env, "REMOTE_STATELESS_DCR", "remote.stateless_dcr"); err != nil {
		return err
	}
	if err := applyBoolEnv(&cfg.EnableMCPUI, env, "ENABLE_MCP_UI", "enable_mcp_ui"); err != nil {
		return err
	}
	if err := applyBoolEnv(&cfg.WebUI.Enabled, env, "ENABLE_WEB_UI", "web_ui.enabled"); err != nil {
		return err
	}
	if v := strings.TrimSpace(env[EnvPrefix+"FFMPEG_PATH"]); v != "" {
		cfg.Media.FFmpegPath = v
	}
	if v := strings.TrimSpace(env[EnvPrefix+"FFPROBE_PATH"]); v != "" {
		cfg.Media.FFprobePath = v
	}
	if v := strings.TrimSpace(env[EnvPrefix+"MEDIA_KIT_DIR"]); v != "" {
		cfg.Analytics.MediaKitDir = v
	}
	if v := env[EnvPrefix+"MISSED_GRACE_MINUTES"]; v != "" {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return &KeyError{Key: "scheduler.missed_grace_minutes", Value: v, Hint: hintMissedGraceMinutes}
		}
		cfg.Scheduler.MissedGraceMinutes = n
	}
	if v := env[EnvPrefix+"PRECREATE_LEAD_MINUTES"]; v != "" {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return &KeyError{Key: "scheduler.precreate_lead_minutes", Value: v, Hint: hintPrecreateLeadMinutes}
		}
		cfg.Scheduler.PrecreateLeadMinutes = n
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

func applyArgs(cfg *Config, st *loadState, args []string) error {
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
		if key == "dry_run" {
			if !hasEq {
				cfg.DryRun = true
				continue
			}
			b, err := parseBool(val)
			if err != nil {
				return &KeyError{Key: "dry_run", Value: val, Hint: hintBool}
			}
			cfg.DryRun = b
			continue
		}
		if key == "disabled_actions" {
			if !hasEq {
				if i+1 >= len(args) {
					return &KeyError{Key: "policy.disabled_actions", Hint: fmt.Sprintf("missing value for --%s", name)}
				}
				i++
				val = args[i]
			}
			list, err := parseDisabledActionsComma(val, "policy.disabled_actions")
			if err != nil {
				return err
			}
			cfg.Policy.DisabledActions = list
			continue
		}
		if key == "enable_ig_dm" {
			if err := applyBoolFlag(&cfg.IGDM.Enabled, "enable_ig_dm", val, hasEq); err != nil {
				return err
			}
			continue
		}
		if key == "ig_dm_human_agent" {
			if err := applyBoolFlag(&cfg.IGDM.HumanAgentEnabled, "ig_dm_human_agent", val, hasEq); err != nil {
				return err
			}
			continue
		}
		if key == "enable_ig_autodm" {
			if err := applyBoolFlag(&cfg.IGDM.AutoDMEnabled, "enable_ig_autodm", val, hasEq); err != nil {
				return err
			}
			continue
		}
		if key == "remote_stateless_dcr" {
			if err := applyBoolFlag(&cfg.Remote.StatelessDCR, "remote_stateless_dcr", val, hasEq); err != nil {
				return err
			}
			continue
		}
		if key == "enable_mcp_ui" {
			if err := applyBoolFlag(&cfg.EnableMCPUI, "enable_mcp_ui", val, hasEq); err != nil {
				return err
			}
			continue
		}
		if key == "enable_web_ui" {
			if err := applyBoolFlag(&cfg.WebUI.Enabled, "web_ui.enabled", val, hasEq); err != nil {
				return err
			}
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
		if key == "precreate_lead_minutes" {
			if !hasEq {
				if i+1 >= len(args) {
					return &KeyError{Key: "scheduler.precreate_lead_minutes", Hint: fmt.Sprintf("missing value for --%s", name)}
				}
				i++
				val = args[i]
			}
			n, err := strconv.Atoi(strings.TrimSpace(val))
			if err != nil {
				return &KeyError{Key: "scheduler.precreate_lead_minutes", Value: val, Hint: hintPrecreateLeadMinutes}
			}
			cfg.Scheduler.PrecreateLeadMinutes = n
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

		if !isKnownFlagKey(key) {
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
		case "tools":
			cfg.Tools = strings.TrimSpace(val)
			if cfg.Tools != "" {
				st.toolsSet = true
			}
		case "toolsets":
			cfg.Toolsets = parseCommaList(val)
			st.toolsetsSet = true
		case "ffmpeg_path":
			cfg.Media.FFmpegPath = strings.TrimSpace(val)
		case "ffprobe_path":
			cfg.Media.FFprobePath = strings.TrimSpace(val)
		case "media_kit_dir":
			cfg.Analytics.MediaKitDir = strings.TrimSpace(val)
		}
	}
	return nil
}

func isKnownFlagKey(key string) bool {
	switch key {
	case "mode", "log_level", "tools", "toolsets", "public_url", "db", "db_path", "config", "ffmpeg_path", "ffprobe_path", "media_kit_dir":
		return true
	default:
		return false
	}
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

	switch cfg.Tools {
	case "", "threads", "instagram", "read", "creator", "all":
	default:
		return &KeyError{Key: "tools", Value: cfg.Tools, Hint: hintTools}
	}

	if cfg.Mode == "remote" && strings.TrimSpace(cfg.PublicURL) == "" {
		return &KeyError{
			Key:  "public_url",
			Hint: "set --public-url or public_url when mode is remote",
		}
	}
	if cfg.WebUI.Enabled && cfg.Mode == "local" {
		return &KeyError{
			Key:   "web_ui.enabled",
			Value: "true",
			Hint:  "Web Studio (--enable-web-ui) cannot run in --mode=local (stdio); use --mode=daemon or --mode=remote",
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
	if cfg.Scheduler.PrecreateLeadMinutes < minPrecreateLeadMinutes || cfg.Scheduler.PrecreateLeadMinutes > maxPrecreateLeadMinutes {
		return &KeyError{
			Key:   "scheduler.precreate_lead_minutes",
			Value: strconv.Itoa(cfg.Scheduler.PrecreateLeadMinutes),
			Hint:  hintPrecreateLeadMinutes,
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

func parseDisabledActionsComma(raw, key string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	return normalizeDisabledActions(parts, key)
}

func normalizeDisabledActions(items []string, key string) ([]string, error) {
	if len(items) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		norm := strings.ToLower(strings.TrimSpace(item))
		if norm == "" {
			return nil, &KeyError{
				Key:   key,
				Value: item,
				Hint:  hintDisabledActions,
			}
		}
		if seen[norm] {
			continue
		}
		seen[norm] = true
		out = append(out, norm)
	}
	return out, nil
}

func applyBoolEnv(dst *bool, env map[string]string, suffix, errKey string) error {
	v := env[EnvPrefix+suffix]
	if v == "" {
		return nil
	}
	b, err := parseBool(v)
	if err != nil {
		return &KeyError{Key: errKey, Value: v, Hint: hintBool}
	}
	*dst = b
	return nil
}

func applyBoolFlag(dst *bool, errKey, val string, hasEq bool) error {
	if !hasEq {
		*dst = true
		return nil
	}
	b, err := parseBool(val)
	if err != nil {
		return &KeyError{Key: errKey, Value: val, Hint: hintBool}
	}
	*dst = b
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

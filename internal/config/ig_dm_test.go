package config_test

import (
	"slices"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/config"
)

// T-20-02-1
// FR-123 AC1
func TestConfig_EnableIGDMSources(t *testing.T) {
	t.Run("default-off", func(t *testing.T) {
		cfg, err := config.Load(config.Sources{})
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.IGDM.Enabled {
			t.Errorf("IGDM.Enabled = true, want false by default")
		}
		if cfg.IGDM.HumanAgentEnabled {
			t.Errorf("IGDM.HumanAgentEnabled = true, want false by default")
		}
		if ws := cfg.Warnings(); len(ws) != 0 {
			t.Errorf("Warnings() = %v, want empty", ws)
		}
	})

	t.Run("flag-on", func(t *testing.T) {
		cfg, err := config.Load(config.Sources{
			Args: []string{"--enable-ig-dm", "--ig-dm-human-agent"},
		})
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if !cfg.IGDM.Enabled {
			t.Errorf("IGDM.Enabled = false, want true")
		}
		if !cfg.IGDM.HumanAgentEnabled {
			t.Errorf("IGDM.HumanAgentEnabled = false, want true")
		}
	})

	t.Run("env-on", func(t *testing.T) {
		cfg, err := config.Load(config.Sources{
			Env: map[string]string{
				config.EnvPrefix + "ENABLE_IG_DM":      "1",
				config.EnvPrefix + "IG_DM_HUMAN_AGENT": "true",
			},
		})
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if !cfg.IGDM.Enabled {
			t.Errorf("IGDM.Enabled = false, want true from env")
		}
		if !cfg.IGDM.HumanAgentEnabled {
			t.Errorf("IGDM.HumanAgentEnabled = false, want true from env")
		}

		// Flag overrides env.
		cfgOverride, err := config.Load(config.Sources{
			Args: []string{"--enable-ig-dm=false"},
			Env: map[string]string{
				config.EnvPrefix + "ENABLE_IG_DM": "1",
			},
		})
		if err != nil {
			t.Fatalf("Load override: %v", err)
		}
		if cfgOverride.IGDM.Enabled {
			t.Errorf("IGDM.Enabled = true, want false when overridden by flag")
		}
	})

	t.Run("file-on", func(t *testing.T) {
		cfg, err := config.Load(config.Sources{
			File: []byte("ig_dm:\n  enabled: true\n  human_agent_enabled: true\n"),
		})
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if !cfg.IGDM.Enabled {
			t.Errorf("IGDM.Enabled = false, want true from file")
		}
		if !cfg.IGDM.HumanAgentEnabled {
			t.Errorf("IGDM.HumanAgentEnabled = false, want true from file")
		}
	})

	t.Run("toolset-without-flag-warns", func(t *testing.T) {
		cfg, err := config.Load(config.Sources{
			Args: []string{"--toolsets=ig.read,ig.write,ig.dm"},
		})
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.IGDM.Enabled {
			t.Errorf("IGDM.Enabled = true, want false")
		}
		ws := cfg.Warnings()
		if !slices.Contains(ws, "ig.dm requires --enable-ig-dm") {
			t.Errorf("Warnings() = %v, want to contain %q", ws, "ig.dm requires --enable-ig-dm")
		}
	})
}

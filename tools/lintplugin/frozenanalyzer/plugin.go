// Package frozenanalyzer registers the repository's frozen analyzer as a golangci-lint module plugin.
package frozenanalyzer

import (
	"errors"
	"fmt"
	"strings"

	"github.com/golangci/plugin-module-register/register"
	"golang.org/x/tools/go/analysis"

	"github.com/salacoste/threads-instagram-mcp/tools/freeze/analyzer"
)

func init() {
	register.Plugin("frozenanalyzer", New)
}

type settings struct {
	FrozenGlobs string `json:"frozen-globs"`
	Allowlist   string `json:"allowlist"`
}

// New constructs the frozenanalyzer golangci-lint module plugin from decoded settings.
func New(conf any) (register.LinterPlugin, error) {
	if conf == nil {
		return nil, errors.New("frozenanalyzer: missing settings")
	}

	s, err := register.DecodeSettings[settings](conf)
	if err != nil {
		return nil, fmt.Errorf("frozenanalyzer: invalid settings: %w", err)
	}

	globs := analyzer.SplitGlobs(s.FrozenGlobs)
	if len(globs) == 0 {
		return nil, errors.New("frozenanalyzer: frozen-globs must not be empty")
	}

	allowlist := strings.TrimSpace(s.Allowlist)
	if allowlist == "" {
		return nil, errors.New("frozenanalyzer: allowlist must not be empty")
	}

	return &plugin{
		settings: analyzer.Settings{
			FrozenGlobs: globs,
			Allowlist:   allowlist,
		},
	}, nil
}

type plugin struct {
	settings analyzer.Settings
}

func (p *plugin) BuildAnalyzers() ([]*analysis.Analyzer, error) {
	return []*analysis.Analyzer{analyzer.New(p.settings)}, nil
}

func (p *plugin) GetLoadMode() string {
	return register.LoadModeTypesInfo
}

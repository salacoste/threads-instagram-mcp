package cicheck

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

const golangciFile = ".golangci.yml"

var requiredLinters = []string{
	"govet", "staticcheck", "errcheck", "exhaustive", "gochecksumtype", "nilaway", "depguard", "forbidigo",
	"gosec", "frozenanalyzer",
}

func golangci(root string) []Violation {
	b, err := os.ReadFile(filepath.Join(root, golangciFile))
	if err != nil {
		return []Violation{{File: golangciFile, Subject: golangciFile, Message: "cannot read: " + err.Error()}}
	}
	var cfg struct {
		Linters struct {
			Enable   []string `yaml:"enable"`
			Disable  []string `yaml:"disable"`
			Settings struct {
				Custom map[string]struct {
					Type string `yaml:"type"`
				} `yaml:"custom"`
			} `yaml:"settings"`
			Exclusions struct {
				Rules []any `yaml:"rules"`
			} `yaml:"exclusions"`
		} `yaml:"linters"`
		Issues struct {
			ExcludeRules []any `yaml:"exclude-rules"`
		} `yaml:"issues"`
	}
	if err := yaml.Unmarshal(b, &cfg); err != nil {
		return []Violation{{File: golangciFile, Subject: golangciFile, Message: "cannot parse YAML: " + err.Error()}}
	}

	var vs []Violation
	add := func(subject, format string, args ...any) {
		vs = append(vs, Violation{File: golangciFile, Subject: subject, Message: fmt.Sprintf(format, args...)})
	}
	for _, l := range requiredLinters {
		if !slices.Contains(cfg.Linters.Enable, l) {
			add(l, "linter is not in linters.enable")
		}
		if slices.Contains(cfg.Linters.Disable, l) {
			add(l, "linter is in linters.disable")
		}
	}
	if c, ok := cfg.Linters.Settings.Custom["frozenanalyzer"]; !ok {
		add("frozenanalyzer", "not configured under linters.settings.custom")
	} else if c.Type != "module" {
		add("frozenanalyzer", "linters.settings.custom type = %q, want \"module\"", c.Type)
	}
	for _, set := range []struct {
		key   string
		rules []any
	}{{"linters.exclusions.rules", cfg.Linters.Exclusions.Rules}, {"issues.exclude-rules", cfg.Issues.ExcludeRules}} {
		for i, r := range set.rules {
			text, _ := yaml.Marshal(r)
			if strings.Contains(string(text), "frozenanalyzer") || strings.Contains(string(text), "frozen-analyzer") {
				add("frozenanalyzer", "%s[%d] excludes frozen-analyzer findings", set.key, i)
			}
		}
	}
	return vs
}

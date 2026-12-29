package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/installer"
)

func writeInstallHelp(w io.Writer) {
	_, _ = fmt.Fprintln(w, "usage: threads-instagram-mcp install <client> [flags]")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Clients:")
	_, _ = fmt.Fprintln(w, "  claude-desktop   Claude Desktop (claude_desktop_config.json)")
	_, _ = fmt.Fprintln(w, "  claude-code      Claude Code (~/.claude.json)")
	_, _ = fmt.Fprintln(w, "  cursor           Cursor (~/.cursor/mcp.json)")
	_, _ = fmt.Fprintln(w, "  vscode           VS Code (User/mcp.json)")
	_, _ = fmt.Fprintln(w, "  codex            Codex CLI (~/.codex/config.toml)")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Flags:")
	_, _ = fmt.Fprintln(w, "  --tools=LIST         Comma-separated tool allowlist passed to serve")
	_, _ = fmt.Fprintln(w, "  --toolsets=LIST      Comma-separated enabled toolsets passed to serve")
	_, _ = fmt.Fprintln(w, "  --readonly           Pass --readonly to serve")
	_, _ = fmt.Fprintln(w, "  --enable-ig-dm       Pass --enable-ig-dm to serve")
	_, _ = fmt.Fprintln(w, "  --dry-run            Preview unified diff without writing any files")
	_, _ = fmt.Fprintln(w, "  --config-path=PATH   Override target client config file path")
	_, _ = fmt.Fprintln(w, "  --binary=CMD         Override server executable command (default: threads-instagram-mcp)")
	_, _ = fmt.Fprintln(w, "  --help, -h           Show help")
}

func runInstall(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if err := ctx.Err(); err != nil {
		_, _ = fmt.Fprintf(stderr, "install: %v\n", err)
		return 1
	}

	opts, showHelp, err := parseInstallArgs(args)
	if showHelp {
		writeInstallHelp(stdout)
		return 0
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "install: %v\n", err)
		return 2
	}

	res, err := installer.Install(opts)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "install: %v\n", err)
		if errors.Is(err, installer.ErrUnsupportedClient) || errors.Is(err, installer.ErrInvalidConfig) {
			return 2
		}
		return 1
	}

	if res.DryRun {
		_, _ = fmt.Fprintf(stdout, "dry-run: %s (%s)\n", res.Client, res.ConfigPath)
		if res.Diff != "" {
			_, _ = fmt.Fprint(stdout, res.Diff)
		} else {
			_, _ = fmt.Fprintln(stdout, "(no changes)")
		}
		return 0
	}

	if !res.Changed {
		_, _ = fmt.Fprintf(stdout, "up to date: %s (%s)\n", res.Client, res.ConfigPath)
		return 0
	}

	_, _ = fmt.Fprintf(stdout, "installed %s config: %s\n", res.Client, res.ConfigPath)
	if res.BackupPath != "" {
		_, _ = fmt.Fprintf(stdout, "backup: %s\n", res.BackupPath)
	}
	return 0
}

func parseInstallArgs(args []string) (installer.Options, bool, error) {
	var opts installer.Options
	var positional []string

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if isHelpFlag(arg) {
			return installer.Options{}, true, nil
		}
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}

		if val, next, matched, err := matchValueFlag(args, i, "tools"); matched {
			if err != nil {
				return opts, false, err
			}
			opts.Tools = val
			i = next
			continue
		}
		if val, next, matched, err := matchValueFlag(args, i, "toolsets"); matched {
			if err != nil {
				return opts, false, err
			}
			opts.Toolsets = val
			i = next
			continue
		}
		if val, next, matched, err := matchValueFlag(args, i, "config-path", "config_path"); matched {
			if err != nil {
				return opts, false, err
			}
			opts.ConfigPath = val
			i = next
			continue
		}
		if val, next, matched, err := matchValueFlag(args, i, "binary"); matched {
			if err != nil {
				return opts, false, err
			}
			opts.BinaryPath = val
			i = next
			continue
		}

		if matched, val, err := matchBoolFlag(arg, "readonly"); matched {
			if err != nil {
				return opts, false, err
			}
			opts.ReadOnly = val
			continue
		}
		if matched, val, err := matchBoolFlag(arg, "enable-ig-dm", "enable_ig_dm"); matched {
			if err != nil {
				return opts, false, err
			}
			opts.EnableIGDM = val
			continue
		}
		if matched, val, err := matchBoolFlag(arg, "dry-run", "dry_run"); matched {
			if err != nil {
				return opts, false, err
			}
			opts.DryRun = val
			continue
		}

		if strings.HasPrefix(arg, "-") {
			return opts, false, fmt.Errorf("unknown flag %q", arg)
		}
		positional = append(positional, arg)
	}

	if len(positional) == 0 {
		return opts, false, fmt.Errorf("missing client name (supported: %s)", strings.Join(installer.SupportedClients(), ", "))
	}
	if len(positional) > 1 {
		return opts, false, fmt.Errorf("unexpected extra argument %q", positional[1])
	}
	opts.Client = positional[0]
	if !installer.IsValidClient(opts.Client) {
		return opts, false, fmt.Errorf("%w %q (supported: %s)", installer.ErrUnsupportedClient, opts.Client, strings.Join(installer.SupportedClients(), ", "))
	}
	return opts, false, nil
}

func matchBoolFlag(arg string, names ...string) (matched bool, val bool, err error) {
	for _, name := range names {
		for _, prefix := range []string{"--", "-"} {
			exact := prefix + name
			if arg == exact {
				return true, true, nil
			}
			eq := exact + "="
			if strings.HasPrefix(arg, eq) {
				raw := strings.TrimPrefix(arg, eq)
				b, ok := parseSimpleBool(raw)
				if !ok {
					return true, false, fmt.Errorf("invalid boolean value %q for --%s", raw, name)
				}
				return true, b, nil
			}
		}
	}
	return false, false, nil
}

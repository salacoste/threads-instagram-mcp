package tools

import (
	"fmt"
	"sort"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
)

// Availability describes whether one Instagram tool is callable for an account's
// auth profile and granted scopes (STORY-16-03 AC5..6).
type Availability struct {
	Available bool
	Reason    errs.Code
	Hint      string
}

// IGAvailability evaluates availability of every Instagram tool (Wave 4 + Wave 5) for auth
// profile p and granted scopes. Unknown profiles mark every IG tool unavailable
// with errs.CodeInvalidArgument; tools listed in prof.UnsupportedTools or absent
// from prof.ToolScopes are marked unavailable with errs.CodeUnsupportedProfile;
// missing scopes mark the affected tool(s) unavailable with errs.CodeMissingScope
// and a hint naming the missing scope(s).
func IGAvailability(p domain.AuthProfile, scopes []string) map[string]Availability {
	prof, ok := instagram.ProfileFor(p)
	if !ok {
		out := make(map[string]Availability, len(instagram.AllTools))
		hint := fmt.Sprintf("unknown Instagram auth profile %q; use unified, fb_login_page, or ig_login", p)
		for _, tool := range instagram.AllTools {
			out[tool] = Availability{
				Available: false,
				Reason:    errs.CodeInvalidArgument,
				Hint:      hint,
			}
		}
		return out
	}
	return IGAvailabilityForProfile(prof, instagram.AllTools, scopes)
}

// IGAvailabilityForProfile evaluates availability of toolNames against an explicit
// instagram.Profile and granted scopes (STORY-24-01).
func IGAvailabilityForProfile(prof instagram.Profile, toolNames, scopes []string) map[string]Availability {
	out := make(map[string]Availability, len(toolNames))
	have := make(map[string]struct{}, len(scopes))
	for _, sc := range scopes {
		if trimmed := strings.ToLower(strings.TrimSpace(sc)); trimmed != "" {
			have[trimmed] = struct{}{}
		}
	}

	for _, tool := range toolNames {
		if reason, unsupported := prof.UnsupportedTools[tool]; unsupported {
			hint := strings.TrimSpace(reason)
			if hint == "" {
				hint = fmt.Sprintf("tool %s is not supported on Instagram auth profile %s", tool, prof.Name)
			}
			out[tool] = Availability{
				Available: false,
				Reason:    errs.CodeUnsupportedProfile,
				Hint:      hint,
			}
			continue
		}
		req, listed := prof.ToolScopes[tool]
		if !listed {
			out[tool] = Availability{
				Available: false,
				Reason:    errs.CodeUnsupportedProfile,
				Hint:      fmt.Sprintf("tool %s is not supported on Instagram auth profile %s", tool, prof.Name),
			}
			continue
		}
		var missing []string
		for _, sc := range req {
			if _, ok := have[strings.ToLower(strings.TrimSpace(sc))]; !ok {
				missing = append(missing, sc)
			}
		}
		if len(missing) == 0 {
			out[tool] = Availability{Available: true}
			continue
		}
		sort.Strings(missing)
		out[tool] = Availability{
			Available: false,
			Reason:    errs.CodeMissingScope,
			Hint:      fmt.Sprintf("grant missing scope(s): %s", strings.Join(missing, ", ")),
		}
	}
	return out
}

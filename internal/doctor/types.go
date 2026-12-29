// Package doctor implements the full health-check engine for threads-instagram-mcp
// (STORY-15-04, FR-101 AC1, FR-054 AC3, NFR-OBS-3, NFR-SEC-2).
package doctor

import (
	"fmt"
	"net/http"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/config"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
	"github.com/salacoste/threads-instagram-mcp/internal/media/transcode"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

// Status is the severity/outcome of a single doctor check.
type Status string

const (
	// StatusOK indicates the check passed with no issues.
	StatusOK Status = "ok"
	// StatusWarn indicates a non-fatal warning (exit code stays 0).
	StatusWarn Status = "warn"
	// StatusFail indicates a fatal health check failure (exit code 1).
	StatusFail Status = "fail"
	// StatusSkip indicates the check was skipped because it does not apply or a prerequisite failed.
	StatusSkip Status = "skip"
)

// ReportVersion is the schema version emitted in JSON doctor reports.
const ReportVersion = 1

// Check is one structured diagnostic entry in a doctor Report.
type Check struct {
	Name    string         `json:"name"`
	Status  Status         `json:"status"`
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Hint    string         `json:"hint,omitempty"`
	Details map[string]any `json:"details,omitempty"`
}

// CodeInfo documents a stable doctor check code in Catalog().
type CodeInfo struct {
	Code        string `json:"code"`
	Check       string `json:"check"`
	Severity    Status `json:"severity"`
	FixTemplate string `json:"fix_template"`
}

// Report is the aggregated output of Runner.Run.
type Report struct {
	Version     int     `json:"version"`
	Mode        string  `json:"mode,omitempty"`
	OK          bool    `json:"ok"`
	HasWarnings bool    `json:"has_warnings"`
	Checks      []Check `json:"checks"`
}

// ExitCode returns 0 when no check failed (warnings and skips allowed) and 1 if any check failed.
func (r Report) ExitCode() int {
	for _, c := range r.Checks {
		if c.Status == StatusFail {
			return 1
		}
	}
	if !r.OK && len(r.Checks) > 0 {
		return 1
	}
	return 0
}

// Lines renders the human-readable text output of the report, with one summary line per check
// and an indented hint line beneath each non-ok check that carries a hint.
func (r Report) Lines() []string {
	lines := make([]string, 0, len(r.Checks)*2)
	for _, c := range r.Checks {
		lines = append(lines, fmt.Sprintf("[%s] %s (%s): %s", c.Status, c.Name, c.Code, c.Message))
		if c.Status != StatusOK && c.Hint != "" {
			lines = append(lines, fmt.Sprintf("  hint: %s", c.Hint))
		}
	}
	return lines
}

// HTTPDoer is the minimal HTTP client interface used for remote reachability checks.
// Callers must inject an explicit client (never http.DefaultClient).
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// Deps supplies all injected dependencies for Runner.
type Deps struct {
	Clock                   clock.Clock
	Config                  config.Config
	ConfigErr               error
	ConfigFile              string
	KEK                     secrets.KEKProvider
	KEKFilePath             string
	DB                      *store.DB
	DBErr                   error
	PrincipalID             string
	MediaHost               media.MediaHost
	MediaURL                string
	MediaProber             *media.Prober
	MediaReport             *media.DoctorReport
	Transcoder              transcode.Transcoder
	HTTPClient              HTTPDoer
	CheckPublicURLReachable bool
	AllowInsecurePublicURL  bool
	BreakerConfig           quota.BreakerConfig
	Secrets                 *obs.SecretRegistry
}

// Package cicheck holds the L0 checkers for CI configuration, CODEOWNERS, agent deny rules, the
// golangci config and the TCR template (STORY-01-05). Frozen lane.
//
// Every checker takes a repository root and returns the violations it found: an empty slice means the
// configuration is correct. The same checkers run on the real repository (spec/ci_test.go) and on the
// planted violations in spec/testdata/cibad/.
//
// Each rule is owned by exactly one checker, so a planted violation is reported once, by the checker
// that owns it: the -race/-json/check-ran pipe and continue-on-error of the unit and spec jobs belong to
// UnitSpecPipeIntoCheckRan, not to BlockingJobs.
package cicheck

// Violation is one problem found by a checker.
type Violation struct {
	File    string // path relative to the root
	Subject string // job, glob or heading the problem is about
	Message string
}

func (v Violation) String() string { return v.File + ": " + v.Subject + ": " + v.Message }

// BlockingJobs checks .github/workflows/ci.yml (parsed with gopkg.in/yaml.v3):
//   - it runs on pull_request, and on push to main;
//   - the jobs freeze, lint, unit, spec, expect-red, build and vuln exist;
//   - each job's run steps contain the commands of STORY-01-05 Scope:
//     freeze: "go run ./tools/freeze verify" and "go run ./tools/freeze apisnap -check";
//     lint: "golangci-lint run"; unit and spec: "go test" (the "-race", "-json" and "freeze check-ran"
//     pipe is checked by UnitSpecPipeIntoCheckRan);
//     expect-red: "freeze expect-red"; build: "goreleaser", "--snapshot" and "CGO_ENABLED=0";
//     vuln: "govulncheck ./...";
//   - no blocking job uses paths-ignore (in the pull_request or push trigger);
//   - the blocking jobs other than unit and spec set no continue-on-error and no "if: always()"
//     (unit and spec are covered by UnitSpecPipeIntoCheckRan).
func BlockingJobs(root string) []Violation { return blockingJobs(root) }

// UnitSpecPipeIntoCheckRan checks that the unit and spec jobs each have a run step that pipes
// "go test ... -race ... -json ..." into "freeze check-ran --lock spec/FROZEN.lock", and that neither
// the job nor any step sets continue-on-error (any value other than false), nor uses "if: always()".
func UnitSpecPipeIntoCheckRan(root string) []Violation { return unitSpecPipe(root) }

// ExpectRed checks the expect-red job: it is gated on a change of spec/FROZEN.lock (the file is named
// in a job-level or step-level `if`, or in a step that computes the gate), it checks out a ref of the
// form freeze/skeleton-wave-${N}, and it runs "freeze expect-red" with --base-lock, "--new-lock
// spec/FROZEN.lock" and "--exempt spec/expect-red.exempt", fed by "go test -json".
func ExpectRed(root string) []Violation { return expectRed(root) }

// Nightly checks .github/workflows/nightly.yml: triggers schedule and workflow_dispatch; job flaky
// runs go test with -race, -count=100 and -shuffle=on; job fuzz names FuzzParsePost, FuzzRequestState,
// FuzzWebhookSignature and FuzzGraphErrorDecode, each with -fuzztime=5m; job mutation runs
// "gremlins unleash" over internal/ops, internal/confirm, internal/publish, internal/quota and
// internal/tools; a vuln job exists. No nightly job is required to block merges (no continue-on-error is needed).
func Nightly(root string) []Violation { return nightly(root) }

// Codeowners checks CODEOWNERS against spec/OWNER (one line, the owner handle): every policy path
// (spec/**, metafake/**, testdata/**, contracts/**, internal/testkit/**, tools/freeze/**, .github/**,
// CODEOWNERS, .golangci.yml, internal/**/*_test.go) has a pattern whose only owner is that handle, and no
// later line gives any policy path to another owner (the last matching line wins in CODEOWNERS).
// A .github/CODEOWNERS file would shadow the root one, so it is reported too.
func Codeowners(root string) []Violation { return codeowners(root) }

// DenyRules checks .claude/settings.json: for every glob in spec/frozen.globs and for
// spec/FROZEN.lock there is a permissions.deny entry Edit(<glob>) and Write(<glob>) (a leading "/" or "./"
// on the path is ignored), plus a deny entry Bash(git commit... or Bash(git add... that names spec/FROZEN.lock.
func DenyRules(root string) []Violation { return denyRules(root) }

// Golangci checks .golangci.yml: linters.enable holds govet, staticcheck, errcheck, exhaustive,
// gochecksumtype, nilaway, depguard, forbidigo, gosec and frozenanalyzer, and linters.disable holds none
// of them; frozenanalyzer is configured under linters.settings.custom with type "module"; no exclusion
// rule (linters.exclusions.rules or issues.exclude-rules) names frozenanalyzer or its "frozen-analyzer:"
// diagnostics.
func Golangci(root string) []Violation { return golangci(root) }

// TCRTemplate checks docs/test-change-requests/TEMPLATE.md has the headings Test ID, Problem,
// Evidence, Proposed diff and Status.
func TCRTemplate(root string) []Violation { return tcrTemplate(root) }

package cicheck

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	ciFile      = ".github/workflows/ci.yml"
	nightlyFile = ".github/workflows/nightly.yml"
	frozenLock  = "spec/FROZEN.lock"
)

// workflow is the subset of a GitHub Actions workflow the checkers read.
type workflow struct {
	On   any            `yaml:"on"`
	Jobs map[string]job `yaml:"jobs"`
}

type job struct {
	If              any    `yaml:"if"`
	ContinueOnError any    `yaml:"continue-on-error"`
	Steps           []step `yaml:"steps"`
}

type step struct {
	ID              string         `yaml:"id"`
	Name            string         `yaml:"name"`
	If              any            `yaml:"if"`
	Uses            string         `yaml:"uses"`
	Run             string         `yaml:"run"`
	With            map[string]any `yaml:"with"`
	ContinueOnError any            `yaml:"continue-on-error"`
}

// loadWorkflow reads and parses root/rel. On failure it returns nil and one violation.
func loadWorkflow(root, rel string) (*workflow, []Violation) {
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return nil, []Violation{{File: rel, Subject: rel, Message: "cannot read: " + err.Error()}}
	}
	var w workflow
	if err := yaml.Unmarshal(b, &w); err != nil {
		return nil, []Violation{{File: rel, Subject: rel, Message: "cannot parse YAML: " + err.Error()}}
	}
	return &w, nil
}

// str renders a scalar YAML value (string, bool, number) as text; nil gives "".
func str(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

// isFalse reports whether a continue-on-error value is absent or literally false.
func isFalse(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case bool:
		return !x
	case string:
		return strings.TrimSpace(x) == "false"
	}
	return false
}

// hidesFailure reports whether an `if:` expression runs the job or step even after a failure.
func hidesFailure(cond any) bool {
	return strings.Contains(strings.ReplaceAll(str(cond), " ", ""), "always()")
}

// runText joins every run step of j, with shell quotes removed (see unquote).
func (j job) runText() string {
	var b strings.Builder
	for _, s := range j.Steps {
		if s.Run != "" {
			b.WriteString(unquote(s.Run))
			b.WriteString("\n")
		}
	}
	return b.String()
}

// unquote drops shell quote characters, so that `"$RUNNER_TEMP/freeze" expect-red` reads as
// `$RUNNER_TEMP/freeze expect-red` and command checks do not depend on quoting style.
func unquote(s string) string { return strings.NewReplacer(`"`, "", "'", "").Replace(s) }

// logicalLines splits a shell script into lines, joining backslash continuations and dropping quotes.
func logicalLines(script string) []string {
	script = unquote(script)
	var out []string
	var cur strings.Builder
	for _, l := range strings.Split(script, "\n") {
		t := strings.TrimRight(l, " \t\r")
		if strings.HasSuffix(t, "\\") {
			cur.WriteString(strings.TrimSuffix(t, "\\"))
			cur.WriteString(" ")
			continue
		}
		cur.WriteString(t)
		out = append(out, strings.TrimSpace(cur.String()))
		cur.Reset()
	}
	if cur.Len() > 0 {
		out = append(out, strings.TrimSpace(cur.String()))
	}
	return out
}

var shellWord = regexp.MustCompile(`[^\s|;&()]+`)

// commandAt returns the byte offset in line where the words of cmd occur in sequence, or -1.
// The first word names a program: it also matches a path ending in it (./bin/golangci-lint,
// "$RUNNER_TEMP/freeze") or a module path with a version (golang.org/x/vuln/cmd/govulncheck@latest).
// The other words must match exactly. A single word with "=" or a leading "-" (an env assignment or a
// flag) is matched as a plain word.
func commandAt(line, cmd string) int {
	want := strings.Fields(cmd)
	locs := shellWord.FindAllStringIndex(line, -1)
	words := make([]string, len(locs))
	for i, l := range locs {
		words[i] = line[l[0]:l[1]]
	}
	for i := 0; i+len(want) <= len(words); i++ {
		if !programIs(words[i], want[0]) {
			continue
		}
		ok := true
		for k := 1; k < len(want); k++ {
			if words[i+k] != want[k] {
				ok = false
				break
			}
		}
		if ok {
			return locs[i][0]
		}
	}
	return -1
}

func programIs(word, prog string) bool {
	if word == prog {
		return true
	}
	if strings.HasPrefix(prog, "-") || strings.Contains(prog, "=") || strings.Contains(prog, "/") {
		return false
	}
	if i := strings.LastIndex(word, "@"); i > 0 {
		word = word[:i]
	}
	return word == prog || strings.HasSuffix(word, "/"+prog)
}

// hasFlag reports whether the shell words of s contain flag as a word, or flag=true.
func hasFlag(s, flag string) bool {
	for _, w := range strings.Fields(s) {
		w = strings.Trim(w, `"'`)
		if w == flag || w == flag+"=true" {
			return true
		}
	}
	return false
}

// triggers returns the event names of an `on:` value and, for map form, each event's settings.
func triggers(on any) map[string]map[string]any {
	out := map[string]map[string]any{}
	switch x := on.(type) {
	case string:
		out[x] = nil
	case []any:
		for _, e := range x {
			out[str(e)] = nil
		}
	case map[string]any:
		for k, v := range x {
			m, _ := v.(map[string]any)
			out[k] = m
		}
	}
	return out
}

func stringList(v any) []string {
	switch x := v.(type) {
	case string:
		return []string{x}
	case []any:
		out := make([]string, 0, len(x))
		for _, e := range x {
			out = append(out, str(e))
		}
		return out
	}
	return nil
}

// pushCoversMain reports whether a push trigger's settings include the main branch.
func pushCoversMain(settings map[string]any) bool {
	if settings == nil {
		return true
	}
	for _, b := range stringList(settings["branches-ignore"]) {
		if ok, _ := matchGlob(b, "main"); ok {
			return false
		}
	}
	branches, ok := settings["branches"]
	if !ok {
		_, onlyTags := settings["tags"]
		return !onlyTags
	}
	for _, b := range stringList(branches) {
		if strings.HasPrefix(b, "!") {
			continue
		}
		if ok, _ := matchGlob(b, "main"); ok {
			return true
		}
	}
	return false
}

var blockingJobNames = []string{"freeze", "lint", "unit", "spec", "expect-red", "build", "vuln"}

var requiredCommands = map[string][]string{
	"freeze":     {"go run ./tools/freeze verify", "go run ./tools/freeze apisnap -check"},
	"lint":       {"golangci-lint run"},
	"unit":       {"go test"},
	"spec":       {"go test"},
	"expect-red": {"freeze expect-red"},
	"build":      {"goreleaser", "--snapshot", "CGO_ENABLED=0"},
	"vuln":       {"govulncheck ./..."},
}

func blockingJobs(root string) []Violation {
	w, vs := loadWorkflow(root, ciFile)
	if w == nil {
		return vs
	}
	add := func(subject, format string, args ...any) {
		vs = append(vs, Violation{File: ciFile, Subject: subject, Message: fmt.Sprintf(format, args...)})
	}

	trig := triggers(w.On)
	if _, ok := trig["pull_request"]; !ok {
		add("on", "workflow does not run on pull_request")
	}
	if push, ok := trig["push"]; !ok {
		add("on", "workflow does not run on push to main")
	} else if !pushCoversMain(push) {
		add("on.push", "push trigger does not include branch main")
	}
	for _, ev := range []string{"pull_request", "push"} {
		if s := trig[ev]; s != nil {
			if _, ok := s["paths-ignore"]; ok {
				add("on."+ev, "paths-ignore skips blocking jobs for some changes")
			}
		}
	}

	for _, name := range blockingJobNames {
		j, ok := w.Jobs[name]
		if !ok {
			add(name, "blocking job is missing")
			continue
		}
		lines := logicalLines(j.runText())
		for _, cmd := range requiredCommands[name] {
			found := false
			for _, l := range lines {
				if commandAt(l, cmd) >= 0 {
					found = true
				}
			}
			if !found {
				add(name, "run steps do not contain %q", cmd)
			}
		}
		if name == "unit" || name == "spec" {
			continue // UnitSpecPipeIntoCheckRan owns continue-on-error and if: always() for these
		}
		if !isFalse(j.ContinueOnError) {
			add(name, "job sets continue-on-error: %v", j.ContinueOnError)
		}
		if hidesFailure(j.If) {
			add(name, "job if: %q hides a failure", str(j.If))
		}
		for i, s := range j.Steps {
			if !isFalse(s.ContinueOnError) {
				add(name, "step %s sets continue-on-error: %v", stepLabel(i, s), s.ContinueOnError)
			}
			if hidesFailure(s.If) {
				add(name, "step %s if: %q hides a failure", stepLabel(i, s), str(s.If))
			}
		}
	}
	return vs
}

func stepLabel(i int, s step) string {
	if s.Name != "" {
		return fmt.Sprintf("#%d %q", i+1, s.Name)
	}
	return fmt.Sprintf("#%d", i+1)
}

// pipesIntoCheckRan reports whether line pipes `go test -race -json` into
// `freeze check-ran --lock spec/FROZEN.lock`.
func pipesIntoCheckRan(line string) bool {
	idx := commandAt(line, "freeze check-ran")
	if idx < 0 {
		return false
	}
	left, right := line[:idx], line[idx:]
	pipe := lastPipe(left)
	if pipe < 0 {
		return false
	}
	producer := left[:pipe]
	gt := strings.LastIndex(producer, "go test")
	if gt < 0 {
		return false
	}
	producer = producer[gt:]
	if !hasFlag(producer, "-race") || !hasFlag(producer, "-json") {
		return false
	}
	return regexp.MustCompile(`--lock[ =]+spec/FROZEN\.lock(\s|$)`).MatchString(right)
}

// lastPipe returns the index of the last single "|" (not "||") in s, or -1.
func lastPipe(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] != '|' {
			continue
		}
		if (i > 0 && s[i-1] == '|') || (i+1 < len(s) && s[i+1] == '|') {
			i-- // skip the other half of "||"
			continue
		}
		return i
	}
	return -1
}

func unitSpecPipe(root string) []Violation {
	w, vs := loadWorkflow(root, ciFile)
	if w == nil {
		return vs
	}
	add := func(subject, format string, args ...any) {
		vs = append(vs, Violation{File: ciFile, Subject: subject, Message: fmt.Sprintf(format, args...)})
	}
	for _, name := range []string{"unit", "spec"} {
		j, ok := w.Jobs[name]
		if !ok {
			add(name, "job is missing")
			continue
		}
		if !isFalse(j.ContinueOnError) {
			add(name, "job sets continue-on-error: %v", j.ContinueOnError)
		}
		if hidesFailure(j.If) {
			add(name, "job if: %q hides a failure", str(j.If))
		}
		piped := false
		for i, s := range j.Steps {
			if !isFalse(s.ContinueOnError) {
				add(name, "step %s sets continue-on-error: %v", stepLabel(i, s), s.ContinueOnError)
			}
			if hidesFailure(s.If) {
				add(name, "step %s if: %q hides a failure", stepLabel(i, s), str(s.If))
			}
			for _, l := range logicalLines(s.Run) {
				if pipesIntoCheckRan(l) {
					piped = true
				}
			}
		}
		if !piped {
			add(name, "no run step pipes `go test -race -json` into `freeze check-ran --lock %s`", frozenLock)
		}
	}
	return vs
}

var skeletonRef = regexp.MustCompile(`freeze/skeleton-wave-(\$\{?[A-Za-z_][A-Za-z0-9_]*\}?|\$\{\{[^}]+\}\})`)

func expectRed(root string) []Violation {
	w, vs := loadWorkflow(root, ciFile)
	if w == nil {
		return vs
	}
	const name = "expect-red"
	add := func(format string, args ...any) {
		vs = append(vs, Violation{File: ciFile, Subject: name, Message: fmt.Sprintf(format, args...)})
	}
	j, ok := w.Jobs[name]
	if !ok {
		add("job is missing")
		return vs
	}

	// Steps that compute the gate: they have an id and name spec/FROZEN.lock in their script or inputs.
	gateIDs := map[string]bool{}
	for _, s := range j.Steps {
		if s.ID == "" {
			continue
		}
		inputs, _ := yaml.Marshal(s.With)
		if strings.Contains(s.Run, frozenLock) || strings.Contains(string(inputs), frozenLock) {
			gateIDs[s.ID] = true
		}
	}
	gatedBy := func(cond any) bool {
		c := str(cond)
		if strings.Contains(c, frozenLock) {
			return true
		}
		for id := range gateIDs {
			if strings.Contains(c, "steps."+id+".") {
				return true
			}
		}
		return false
	}

	checkedOut, ran, gated := false, false, gatedBy(j.If)
	for _, s := range j.Steps {
		if strings.HasPrefix(s.Uses, "actions/checkout") && skeletonRef.MatchString(str(s.With["ref"])) {
			checkedOut = true
		}
		stepRuns := false
		for _, l := range logicalLines(s.Run) {
			if (strings.Contains(l, "git checkout") || strings.Contains(l, "git switch")) && skeletonRef.MatchString(l) {
				checkedOut = true
			}
			if expectRedCommand(l) {
				stepRuns = true
			}
		}
		if stepRuns {
			ran = true
			if gatedBy(s.If) {
				gated = true
			}
		}
	}
	if !gated {
		add("not gated on a change of %s (no job or step if: names it or a step that computes it)", frozenLock)
	}
	if !checkedOut {
		add("does not check out a ref freeze/skeleton-wave-${N}")
	}
	if !ran {
		add("no run step pipes `go test -json` into `freeze expect-red --base-lock <lock> --new-lock %s --exempt spec/expect-red.exempt`", frozenLock)
	}
	return vs
}

var (
	baseLockFlag = regexp.MustCompile(`--base-lock[ =]+\S+`)
	newLockFlag  = regexp.MustCompile(`--new-lock[ =]+spec/FROZEN\.lock(\s|$)`)
	exemptFlag   = regexp.MustCompile(`--exempt[ =]+spec/expect-red\.exempt(\s|$)`)
)

func expectRedCommand(line string) bool {
	idx := commandAt(line, "freeze expect-red")
	if idx < 0 {
		return false
	}
	left, right := line[:idx], line[idx:]
	pipe := lastPipe(left)
	if pipe < 0 {
		return false
	}
	producer := left[:pipe]
	gt := strings.LastIndex(producer, "go test")
	if gt < 0 || !hasFlag(producer[gt:], "-json") {
		return false
	}
	return baseLockFlag.MatchString(right) && newLockFlag.MatchString(right) && exemptFlag.MatchString(right)
}

var (
	fuzzTargets    = []string{"FuzzParsePost", "FuzzRequestState", "FuzzWebhookSignature", "FuzzGraphErrorDecode"}
	mutationPkgs   = []string{"ops", "confirm", "publish", "quota", "tools"}
	forLoop        = regexp.MustCompile(`for\s+([A-Za-z_][A-Za-z0-9_]*)\s+in\s+([^;\n]+)`)
	fuzztimeFiveMn = "-fuzztime=5m"
)

func nightly(root string) []Violation {
	w, vs := loadWorkflow(root, nightlyFile)
	if w == nil {
		return vs
	}
	add := func(subject, format string, args ...any) {
		vs = append(vs, Violation{File: nightlyFile, Subject: subject, Message: fmt.Sprintf(format, args...)})
	}
	trig := triggers(w.On)
	for _, ev := range []string{"schedule", "workflow_dispatch"} {
		if _, ok := trig[ev]; !ok {
			add("on", "nightly workflow has no %s trigger", ev)
		}
	}

	if j, ok := w.Jobs["flaky"]; !ok {
		add("flaky", "job is missing")
	} else {
		found := false
		for _, l := range logicalLines(j.runText()) {
			if strings.Contains(l, "go test") && hasFlag(l, "-race") && hasFlag(l, "-count=100") && hasFlag(l, "-shuffle=on") {
				found = true
			}
		}
		if !found {
			add("flaky", "no run line has go test with -race, -count=100 and -shuffle=on")
		}
	}

	if j, ok := w.Jobs["fuzz"]; !ok {
		add("fuzz", "job is missing")
	} else {
		lines := logicalLines(j.runText())
		for _, target := range fuzzTargets {
			re := regexp.MustCompile(`(^|[^A-Za-z0-9_])` + target + `([^A-Za-z0-9_]|$)`)
			found := false
			for _, l := range lines {
				if re.MatchString(l) && hasFlag(l, fuzztimeFiveMn) {
					found = true
				}
			}
			if !found {
				add("fuzz", "%s is not fuzzed with %s", target, fuzztimeFiveMn)
			}
		}
	}

	if j, ok := w.Jobs["mutation"]; !ok {
		add("mutation", "job is missing")
	} else {
		text := j.runText()
		if !strings.Contains(text, "gremlins unleash") {
			add("mutation", "run steps do not contain %q", "gremlins unleash")
		}
		for _, p := range mutationPkgs {
			if !mutatesPackage(text, p) {
				add("mutation", "package internal/%s is not mutated", p)
			}
		}
	}

	if _, ok := w.Jobs["vuln"]; !ok {
		add("vuln", "job is missing")
	}
	return vs
}

// mutatesPackage reports whether text names internal/<p> literally, or through a shell
// `for v in ... p ...` loop whose body names internal/$v or internal/${v}.
func mutatesPackage(text, p string) bool {
	if regexp.MustCompile(`internal/` + regexp.QuoteMeta(p) + `([^A-Za-z0-9_]|$)`).MatchString(text) {
		return true
	}
	for _, m := range forLoop.FindAllStringSubmatch(text, -1) {
		v := m[1]
		inList := false
		for _, w := range strings.Fields(m[2]) {
			if strings.Trim(w, `"'`) == p {
				inList = true
			}
		}
		if inList && (strings.Contains(text, "internal/${"+v+"}") ||
			regexp.MustCompile(`internal/\$`+v+`([^A-Za-z0-9_]|$)`).MatchString(text)) {
			return true
		}
	}
	return false
}

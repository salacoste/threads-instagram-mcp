// Package gotestjson parses the `go test -json` event stream (cmd/test2json).
//
// Lines that do not start with '{' (for example "go: downloading ..." when stderr is merged into
// stdout) are ignored. A line that starts with '{' but is not valid JSON is an error.
//
// When a test appears more than once (go test -count=N), the results are merged: the final action
// is fail if any run failed, else skip if any run skipped, else pass, and Ran is true only if every
// final event was preceded by its own run event. A run event left open at the end of the stream
// (the test binary died) turns a recorded final action into fail.
package gotestjson

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
)

// ErrUnimplemented was returned by the skeleton. It is kept so the package API does not shrink.
var ErrUnimplemented = errors.New("gotestjson: unimplemented")

// Action is the final outcome of a test.
type Action string

const (
	Pass Action = "pass"
	Fail Action = "fail"
	Skip Action = "skip"
)

// TestResult is what the stream says about one test. The zero value means "no events".
type TestResult struct {
	Ran   bool   // a "run" event was seen before the final event
	Final Action // "" if the stream has no pass/fail/skip event for the test
}

type testKey struct{ pkg, name string }

type testState struct {
	open     bool // a run event without its final event yet
	sawRun   bool
	norun    bool // a final event arrived with no run event before it
	final    Action
	hasFinal bool
}

type pkgState struct {
	final       Action
	buildFailed bool
	tests       bool // at least one event carried a Test name
}

// Stream is a parsed event stream.
type Stream struct {
	tests map[testKey]*testState
	pkgs  map[string]*pkgState
}

type event struct {
	Action      string
	Package     string
	Test        string
	ImportPath  string
	FailedBuild string
}

// Parse reads newline-delimited JSON test events.
func Parse(r io.Reader) (*Stream, error) {
	s := &Stream{tests: map[testKey]*testState{}, pkgs: map[string]*pkgState{}}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 64*1024*1024)
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var ev event
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			return nil, fmt.Errorf("gotestjson: line %d: %w", n, err)
		}
		s.add(ev)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("gotestjson: %w", err)
	}
	for _, t := range s.tests {
		if t.open && t.hasFinal {
			t.final = Fail
		}
	}
	return s, nil
}

func (s *Stream) pkg(p string) *pkgState {
	ps := s.pkgs[p]
	if ps == nil {
		ps = &pkgState{}
		s.pkgs[p] = ps
	}
	return ps
}

func (s *Stream) add(ev event) {
	if ev.Action == "build-fail" || ev.Action == "build-output" {
		if p := buildTarget(ev.ImportPath); p != "" {
			ps := s.pkg(p)
			if ev.Action == "build-fail" {
				ps.buildFailed = true
			}
		}
		return
	}
	if ev.Package == "" {
		return
	}
	ps := s.pkg(ev.Package)
	if ev.Test == "" {
		switch Action(ev.Action) {
		case Pass, Fail, Skip:
			ps.final = worse(ps.final, Action(ev.Action))
		}
		if ev.FailedBuild != "" {
			ps.buildFailed = true
		}
		return
	}
	ps.tests = true
	k := testKey{ev.Package, ev.Test}
	t := s.tests[k]
	if t == nil {
		t = &testState{}
		s.tests[k] = t
	}
	switch Action(ev.Action) {
	case "run":
		t.open, t.sawRun = true, true
	case Pass, Fail, Skip:
		if !t.open {
			t.norun = true
		}
		t.open = false
		t.final = worse(t.final, Action(ev.Action))
		t.hasFinal = true
	}
}

// buildTarget maps the ImportPath of a build event to the package under test:
// "m/p_test [m/p.test]" and "m/p [m/p.test]" give "m/p"; "m/p.test" gives "m/p".
// A plain import path (a dependency that failed to build) gives "".
func buildTarget(ip string) string {
	if i := strings.Index(ip, " ["); i >= 0 && strings.HasSuffix(ip, "]") {
		return strings.TrimSuffix(ip[i+2:len(ip)-1], ".test")
	}
	if strings.HasSuffix(ip, ".test") {
		return strings.TrimSuffix(ip, ".test")
	}
	return ""
}

// worse merges two outcomes of the same test: fail beats skip beats pass.
func worse(a, b Action) Action {
	rank := map[Action]int{"": 0, Pass: 1, Skip: 2, Fail: 3}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

// Test returns the result for test name in package pkg (full import path), for example "TestB/x".
// The name must match exactly.
func (s *Stream) Test(pkg, name string) TestResult {
	t := s.tests[testKey{pkg, name}]
	if t == nil {
		return TestResult{}
	}
	return TestResult{Ran: t.sawRun && !t.norun, Final: t.final}
}

// PackageResult returns the package-level final action ("" if none).
func (s *Stream) PackageResult(pkg string) Action {
	if ps := s.pkgs[pkg]; ps != nil {
		return ps.final
	}
	return ""
}

// BuildFailed reports whether the stream has a build failure for pkg: a build-fail event for its
// test binary, or a package-level event with a FailedBuild field.
func (s *Stream) BuildFailed(pkg string) bool {
	ps := s.pkgs[pkg]
	return ps != nil && ps.buildFailed
}

// HasPackage reports whether the stream has any event for pkg.
func (s *Stream) HasPackage(pkg string) bool { return s.pkgs[pkg] != nil }

// HasTestEvents reports whether the stream has at least one test-level event for pkg.
func (s *Stream) HasTestEvents(pkg string) bool {
	ps := s.pkgs[pkg]
	return ps != nil && ps.tests
}

// TestID identifies one test in one package.
type TestID struct {
	Package string
	Name    string
}

// PassingTests returns all tests in the stream that ran and passed, sorted by Package then Name.
func (s *Stream) PassingTests() []TestID {
	var out []TestID
	for k, t := range s.tests {
		if t.sawRun && !t.norun && t.final == Pass {
			out = append(out, TestID{Package: k.pkg, Name: k.name})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Package != out[j].Package {
			return out[i].Package < out[j].Package
		}
		return out[i].Name < out[j].Name
	})
	return out
}

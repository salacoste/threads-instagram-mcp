// Package velocity implements `freeze velocity` (STORY-01-12, NFR-PROC-10).
//
//	freeze velocity --runs <dir>
//
// It reads `run-*.json` (`go test -json`) files in <dir> sorted lexicographically and prints a
// JSON summary with test count, red-to-green wall time, iterations, first-try green count/ratio,
// and tests that never passed.
//
// Exit code: 0 when all observed tests pass in at least one run, 1 when any test never passed or
// no run was all-green, 2 when no runs are found or on usage/parse errors.
package velocity

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Report is the JSON output of `freeze velocity`.
type Report struct {
	Tests           int      `json:"tests"`
	WallRedToGreenS *float64 `json:"wall_red_to_green_s"`
	Iterations      int      `json:"iterations"`
	FirstTryGreen   int      `json:"first_try_green"`
	FirstTryRatio   float64  `json:"first_try_ratio"`
	NeverGreen      []string `json:"never_green"`
}

type testKey struct {
	pkg  string
	name string
}

type testOutcome struct {
	sawRun   bool
	open     bool
	hasFinal bool
	final    string
}

type runLog struct {
	earliest    time.Time
	latest      time.Time
	hasTime     bool
	buildFailed bool
	tests       map[testKey]*testOutcome
}

type event struct {
	Time        time.Time
	Action      string
	Package     string
	Test        string
	Output      string
	ImportPath  string
	FailedBuild string
}

// Run executes the subcommand with the arguments that follow its name on the freeze command line.
func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("freeze velocity", flag.ContinueOnError)
	fs.SetOutput(stderr)
	runsDir := fs.String("runs", "", "directory containing run-*.json logs")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "freeze velocity: unexpected arguments %q\n", fs.Args())
		return 2
	}

	files, err := listRuns(*runsDir)
	if err != nil || len(files) == 0 {
		fmt.Fprintln(stderr, "no runs found")
		return 2
	}

	runs := make([]runLog, 0, len(files))
	for _, path := range files {
		rl, err := parseRunFile(path)
		if err != nil {
			fmt.Fprintf(stderr, "freeze velocity: %v\n", err)
			return 2
		}
		runs = append(runs, rl)
	}

	rep, allGreen := computeReport(runs)
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(rep); err != nil {
		fmt.Fprintf(stderr, "freeze velocity: %v\n", err)
		return 2
	}
	if len(rep.NeverGreen) > 0 || !allGreen {
		return 1
	}
	return 0
}

func listRuns(dir string) ([]string, error) {
	if dir == "" {
		return nil, os.ErrNotExist
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(name, "run-") && strings.HasSuffix(name, ".json") {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	paths := make([]string, len(names))
	for i, n := range names {
		paths[i] = filepath.Join(dir, n)
	}
	return paths, nil
}

func parseRunFile(path string) (runLog, error) {
	f, err := os.Open(path)
	if err != nil {
		return runLog{}, err
	}
	defer f.Close()

	rl := runLog{tests: map[testKey]*testOutcome{}}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 64*1024*1024)
	lineNum := 0
	for sc.Scan() {
		lineNum++
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var ev event
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			return runLog{}, fmt.Errorf("%s: line %d: %w", path, lineNum, err)
		}
		if !ev.Time.IsZero() {
			if !rl.hasTime {
				rl.earliest = ev.Time
				rl.latest = ev.Time
				rl.hasTime = true
			} else {
				if ev.Time.Before(rl.earliest) {
					rl.earliest = ev.Time
				}
				if ev.Time.After(rl.latest) {
					rl.latest = ev.Time
				}
			}
		}
		if ev.Action == "build-fail" || ev.FailedBuild != "" {
			rl.buildFailed = true
		}
		if ev.Test == "" || strings.Contains(ev.Test, "/") {
			continue
		}
		k := testKey{pkg: ev.Package, name: ev.Test}
		t := rl.tests[k]
		if t == nil {
			t = &testOutcome{}
			rl.tests[k] = t
		}
		switch ev.Action {
		case "run":
			t.sawRun = true
			t.open = true
		case "pass", "fail", "skip":
			t.open = false
			t.final = worse(t.final, ev.Action)
			t.hasFinal = true
		}
	}
	if err := sc.Err(); err != nil {
		return runLog{}, fmt.Errorf("%s: %w", path, err)
	}
	for _, t := range rl.tests {
		if t.open {
			t.final = "fail"
		}
	}
	return rl, nil
}

func worse(a, b string) string {
	rank := map[string]int{"": 0, "pass": 1, "skip": 2, "fail": 3}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

func computeReport(runs []runLog) (Report, bool) {
	seen := map[testKey]bool{}
	var allTests []testKey
	for _, r := range runs {
		for k := range r.tests {
			if !seen[k] {
				seen[k] = true
				allTests = append(allTests, k)
			}
		}
	}
	sort.Slice(allTests, func(i, j int) bool {
		if allTests[i].pkg != allTests[j].pkg {
			return allTests[i].pkg < allTests[j].pkg
		}
		return allTests[i].name < allTests[j].name
	})

	tests := len(allTests)
	firstTryGreen := 0
	neverGreen := []string{}
	for _, k := range allTests {
		attempted := false
		everPassed := false
		for _, r := range runs {
			t, ok := r.tests[k]
			if !ok || (!t.sawRun && !t.hasFinal) {
				continue
			}
			if !attempted {
				attempted = true
				if t.final == "pass" {
					firstTryGreen++
				}
			}
			if t.final == "pass" {
				everPassed = true
			}
		}
		if !everPassed {
			neverGreen = append(neverGreen, k.name)
		}
	}
	sort.Strings(neverGreen)

	firstTryRatio := 0.0
	if tests > 0 {
		firstTryRatio = float64(firstTryGreen) / float64(tests)
	}

	allGreenIdx := -1
	if tests > 0 {
		for i, r := range runs {
			if r.buildFailed {
				continue
			}
			okAll := true
			for _, k := range allTests {
				t, ok := r.tests[k]
				if !ok || t.final != "pass" {
					okAll = false
					break
				}
			}
			if okAll {
				allGreenIdx = i
				break
			}
		}
	}

	iterations := len(runs)
	var wallRedToGreenS *float64
	if allGreenIdx >= 0 {
		iterations = allGreenIdx + 1
		if runs[0].hasTime && runs[allGreenIdx].hasTime {
			d := runs[allGreenIdx].latest.Sub(runs[0].earliest).Seconds()
			wallRedToGreenS = &d
		}
	}

	return Report{
		Tests:           tests,
		WallRedToGreenS: wallRedToGreenS,
		Iterations:      iterations,
		FirstTryGreen:   firstTryGreen,
		FirstTryRatio:   firstTryRatio,
		NeverGreen:      neverGreen,
	}, allGreenIdx >= 0
}

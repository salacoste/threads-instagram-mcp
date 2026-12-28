// Command perfreport measures binary size (NFR-PERF-4) and cold-start --version
// latency (NFR-PERF-1) for the threads-instagram-mcp release binary and emits a JSON report.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

const (
	defaultRuns           = 5
	defaultMaxSizeMiB     = 30.0
	defaultMaxColdStartMs = 500.0
	bytesPerMiB           = 1024 * 1024
	runTimeout            = 10 * time.Second
)

// Options configures a perfreport measurement run.
type Options struct {
	BinaryPath     string
	Runs           int
	MaxSizeMiB     float64
	MaxColdStartMs float64
	OutPath        string
	Strict         bool
}

// Report is the structured JSON output emitted by perfreport.
type Report struct {
	OS              string  `json:"os"`
	Arch            string  `json:"arch"`
	BinaryPath      string  `json:"binary_path"`
	BinarySizeBytes int64   `json:"binary_size_bytes"`
	BinarySizeMiB   float64 `json:"binary_size_mib"`
	MaxSizeMiB      float64 `json:"max_size_mib"`
	SizeOK          bool    `json:"size_ok"`
	Runs            int     `json:"runs"`
	ColdStartMsP50  float64 `json:"cold_start_ms_p50"`
	ColdStartMsP95  float64 `json:"cold_start_ms_p95"`
	ColdStartMsMax  float64 `json:"cold_start_ms_max"`
	MaxColdStartMs  float64 `json:"max_cold_start_ms"`
	ColdStartOK     bool    `json:"cold_start_ok"`
	VersionOutput   string  `json:"version_output"`
	Pass            bool    `json:"pass"`
}

func main() {
	os.Exit(runCLI(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}

func runCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("perfreport", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var opts Options
	fs.StringVar(&opts.BinaryPath, "binary", "", "path to binary to measure (required)")
	fs.IntVar(&opts.Runs, "runs", defaultRuns, "number of cold-start --version invocations")
	fs.Float64Var(&opts.MaxSizeMiB, "max-size-mib", defaultMaxSizeMiB, "binary size budget in MiB (NFR-PERF-4)")
	fs.Float64Var(&opts.MaxColdStartMs, "max-cold-start-ms", defaultMaxColdStartMs, "cold-start --version p50 latency budget in ms (NFR-PERF-1)")
	fs.StringVar(&opts.OutPath, "out", "", "optional path to write JSON report")
	fs.BoolVar(&opts.Strict, "strict", true, "exit non-zero when any budget is exceeded")

	if err := fs.Parse(args); err != nil {
		return 2
	}

	report, err := Measure(ctx, opts)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "perfreport: %v\n", err)
		return 1
	}

	encoded, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "perfreport: marshal report: %v\n", err)
		return 1
	}
	encoded = append(encoded, '\n')

	if _, err := stdout.Write(encoded); err != nil {
		_, _ = fmt.Fprintf(stderr, "perfreport: write stdout: %v\n", err)
		return 1
	}

	if opts.OutPath != "" {
		cleanOut := filepath.Clean(opts.OutPath)
		// #nosec G306 -- perfreport output is a non-sensitive JSON report file.
		if err := os.WriteFile(cleanOut, encoded, 0o644); err != nil {
			_, _ = fmt.Fprintf(stderr, "perfreport: write %s: %v\n", cleanOut, err)
			return 1
		}
	}

	if opts.Strict && !report.Pass {
		_, _ = fmt.Fprintf(
			stderr,
			"perfreport: budget exceeded (size_ok=%t %.2f/%.2f MiB, cold_start_ok=%t p50=%.2f/%.2f ms)\n",
			report.SizeOK, report.BinarySizeMiB, report.MaxSizeMiB,
			report.ColdStartOK, report.ColdStartMsP50, report.MaxColdStartMs,
		)
		return 1
	}
	return 0
}

// Measure inspects opts.BinaryPath for size and cold-start --version latency.
func Measure(ctx context.Context, opts Options) (Report, error) {
	if strings.TrimSpace(opts.BinaryPath) == "" {
		return Report{}, errors.New("-binary path is required")
	}
	if opts.Runs <= 0 {
		return Report{}, fmt.Errorf("-runs must be >= 1, got %d", opts.Runs)
	}
	if opts.MaxSizeMiB <= 0 {
		return Report{}, fmt.Errorf("-max-size-mib must be > 0, got %v", opts.MaxSizeMiB)
	}
	if opts.MaxColdStartMs <= 0 {
		return Report{}, fmt.Errorf("-max-cold-start-ms must be > 0, got %v", opts.MaxColdStartMs)
	}

	cleanBin := filepath.Clean(opts.BinaryPath)
	// #nosec G304 -- binary path is explicitly supplied by the CLI caller.
	info, err := os.Stat(cleanBin)
	if err != nil {
		return Report{}, fmt.Errorf("stat binary %s: %w", cleanBin, err)
	}
	if info.IsDir() {
		return Report{}, fmt.Errorf("binary path %s is a directory", cleanBin)
	}

	sizeBytes := info.Size()
	sizeMiB := float64(sizeBytes) / float64(bytesPerMiB)
	sizeOK := sizeMiB <= opts.MaxSizeMiB

	samples := make([]float64, 0, opts.Runs)
	var versionOut string
	for i := range opts.Runs {
		runCtx, cancel := context.WithTimeout(ctx, runTimeout)
		var outBuf bytes.Buffer
		start := time.Now()
		// #nosec G204 -- binary path is explicitly supplied by the CLI caller.
		cmd := exec.CommandContext(runCtx, cleanBin, "--version")
		cmd.Stdout = &outBuf
		cmd.Stderr = io.Discard
		err := cmd.Run()
		elapsedMs := float64(time.Since(start).Nanoseconds()) / 1e6
		cancel()
		if err != nil {
			return Report{}, fmt.Errorf("run %d of %s --version: %w", i+1, cleanBin, err)
		}
		if i == 0 {
			versionOut = strings.TrimSpace(outBuf.String())
		}
		samples = append(samples, elapsedMs)
	}

	p50 := percentile(samples, 50)
	p95 := percentile(samples, 95)
	maxMs := slices.Max(samples)
	coldStartOK := p50 <= opts.MaxColdStartMs

	return Report{
		OS:              runtime.GOOS,
		Arch:            runtime.GOARCH,
		BinaryPath:      cleanBin,
		BinarySizeBytes: sizeBytes,
		BinarySizeMiB:   round2(sizeMiB),
		MaxSizeMiB:      round2(opts.MaxSizeMiB),
		SizeOK:          sizeOK,
		Runs:            opts.Runs,
		ColdStartMsP50:  round2(p50),
		ColdStartMsP95:  round2(p95),
		ColdStartMsMax:  round2(maxMs),
		MaxColdStartMs:  round2(opts.MaxColdStartMs),
		ColdStartOK:     coldStartOK,
		VersionOutput:   versionOut,
		Pass:            sizeOK && coldStartOK,
	}, nil
}

func percentile(values []float64, p float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := slices.Clone(values)
	slices.Sort(sorted)
	rank := int(math.Ceil((p/100.0)*float64(len(sorted)))) - 1
	if rank < 0 {
		rank = 0
	}
	if rank >= len(sorted) {
		rank = len(sorted) - 1
	}
	return sorted[rank]
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

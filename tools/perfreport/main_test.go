package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func buildHelperBinary(t *testing.T, sleepMs int) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	code := `package main
import (
	"fmt"
	"time"
)
func main() {
	if ` + itoa(sleepMs) + ` > 0 {
		time.Sleep(` + itoa(sleepMs) + ` * time.Millisecond)
	}
	fmt.Println("threads-instagram-mcp 1.0.0-test")
}
`
	if err := os.WriteFile(src, []byte(code), 0o600); err != nil {
		t.Fatalf("write helper main.go: %v", err)
	}
	bin := filepath.Join(dir, "helper")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", bin, src)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build helper binary: %v\n%s", err, out)
	}
	return bin
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

// T-15-03-10
// FR-100 AC2
// NFR-PERF-1
// NFR-PERF-4
func TestPerfReport_MeasureValidBinary(t *testing.T) {
	bin := buildHelperBinary(t, 0)
	outFile := filepath.Join(t.TempDir(), "report.json")

	var stdout, stderr bytes.Buffer
	code := runCLI(context.Background(), []string{
		"-binary", bin,
		"-runs", "3",
		"-max-size-mib", "30",
		"-max-cold-start-ms", "5000",
		"-out", outFile,
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("runCLI exit %d, want 0; stderr=%s", code, stderr.String())
	}

	var rep Report
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal stdout JSON: %v\n%s", err, stdout.String())
	}
	if !rep.Pass || !rep.SizeOK || !rep.ColdStartOK {
		t.Fatalf("expected Pass/SizeOK/ColdStartOK true, got %+v", rep)
	}
	if rep.BinarySizeBytes <= 0 {
		t.Fatalf("expected positive BinarySizeBytes, got %d", rep.BinarySizeBytes)
	}
	if rep.VersionOutput != "threads-instagram-mcp 1.0.0-test" {
		t.Fatalf("unexpected VersionOutput: %q", rep.VersionOutput)
	}
	if rep.Runs != 3 {
		t.Fatalf("expected Runs=3, got %d", rep.Runs)
	}

	diskBytes, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("read outFile: %v", err)
	}
	if !bytes.Equal(diskBytes, stdout.Bytes()) {
		t.Fatalf("outFile contents differ from stdout")
	}
}

// T-15-03-11
// NFR-PERF-4
func TestPerfReport_FailsSizeBudget(t *testing.T) {
	bin := buildHelperBinary(t, 0)
	var stdout, stderr bytes.Buffer
	code := runCLI(context.Background(), []string{
		"-binary", bin,
		"-runs", "1",
		"-max-size-mib", "0.0001",
		"-max-cold-start-ms", "5000",
		"-strict=true",
	}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("runCLI exit %d, want 1 when size budget exceeded", code)
	}
	var rep Report
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal stdout JSON: %v", err)
	}
	if rep.SizeOK || rep.Pass {
		t.Fatalf("expected SizeOK=false and Pass=false, got %+v", rep)
	}
}

// T-15-03-12
// NFR-PERF-1
func TestPerfReport_FailsColdStartBudget(t *testing.T) {
	bin := buildHelperBinary(t, 30)
	var stdout, stderr bytes.Buffer
	code := runCLI(context.Background(), []string{
		"-binary", bin,
		"-runs", "2",
		"-max-size-mib", "30",
		"-max-cold-start-ms", "5",
		"-strict=true",
	}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("runCLI exit %d, want 1 when cold-start budget exceeded", code)
	}
	var rep Report
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal stdout JSON: %v", err)
	}
	if rep.ColdStartOK || rep.Pass {
		t.Fatalf("expected ColdStartOK=false and Pass=false, got %+v", rep)
	}
}

// T-15-03-13
// NFR-PERF-1
func TestPerfReport_PercentileCalculation(t *testing.T) {
	samples := []float64{50, 10, 40, 20, 30}
	if got := percentile(samples, 50); got != 30 {
		t.Fatalf("p50 = %v, want 30", got)
	}
	if got := percentile(samples, 95); got != 50 {
		t.Fatalf("p95 = %v, want 50", got)
	}
	if got := percentile(nil, 50); got != 0 {
		t.Fatalf("p50(nil) = %v, want 0", got)
	}
}

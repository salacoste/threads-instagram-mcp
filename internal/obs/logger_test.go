package obs_test

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/obs"
)

// T-01-09-6
// NFR-OBS-1
func TestLogger_JSONLinesToWriter(t *testing.T) {
	var buf bytes.Buffer
	logger := obs.NewLogger(&buf, slog.LevelInfo)

	logger.Debug("dropped", "op_id", "op_0002") // below the level: must not be written
	logger.Info("x", "op_id", "op_0001", "account_id", "acc_1")

	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != 1 || lines[0] == "" {
		t.Fatalf("buffer holds %d lines, want exactly 1 (debug record dropped):\n%s", len(lines), buf.String())
	}

	var rec map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &rec); err != nil {
		t.Fatalf("line is not a JSON object: %v\n%s", err, lines[0])
	}
	for _, key := range []string{"time", "level", "msg"} {
		if _, ok := rec[key]; !ok {
			t.Errorf("record has no %q key: %v", key, rec)
		}
	}
	if rec["msg"] != "x" {
		t.Errorf("msg = %v, want x", rec["msg"])
	}
	if rec["level"] != "INFO" {
		t.Errorf("level = %v, want INFO", rec["level"])
	}
	if rec["op_id"] != "op_0001" {
		t.Errorf("op_id = %v, want op_0001", rec["op_id"])
	}
	if rec["account_id"] != "acc_1" {
		t.Errorf("account_id = %v, want acc_1", rec["account_id"])
	}
}

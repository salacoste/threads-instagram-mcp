package audit_test

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
)

func goldenEntryOrderA() audit.Entry {
	return audit.Entry{
		At:          time.Date(2026, 12, 1, 0, 0, 0, 123456789, time.UTC),
		PrincipalID: "pr_owner",
		Actor:       "principal:pr_owner",
		Action:      audit.ActGateDecision,
		Target:      "op_0001",
		OpID:        "op_0001",
		Detail: map[string]any{
			"reason":   "ok",
			"decision": "allow",
			"channel":  "mrtr",
			"class":    "write",
			"count":    3,
			"meta": map[string]any{
				"b": []any{1, "caf\u00e9"}, // NFC
				"a": true,
			},
		},
	}
}

func goldenEntryOrderB() audit.Entry {
	detail := make(map[string]any)
	detail["class"] = "write"
	detail["meta"] = map[string]any{
		"a": true,
		"b": []any{json.Number("1"), "cafe\u0301"}, // NFD
	}
	detail["channel"] = "mrtr"
	detail["count"] = float64(3)
	detail["reason"] = "ok"
	detail["decision"] = "allow"

	return audit.Entry{
		At:          time.Date(2026, 12, 1, 2, 0, 0, 123456789, time.FixedZone("UTC+2", 2*3600)),
		PrincipalID: "pr_owner",
		Actor:       "principal:pr_owner",
		Action:      audit.ActGateDecision,
		Target:      "op_0001",
		OpID:        "op_0001",
		Detail:      detail,
	}
}

// T-09-01-1
// FR-070 AC2
func TestCanonical_DeterministicAndGolden(t *testing.T) {
	t.Parallel()

	goldenPath := filepath.Join("testdata", "canonical.golden")
	golden, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("reading golden %s: %v", goldenPath, err)
	}
	golden = bytes.TrimRight(golden, "\r\n")

	t.Run("map-order-and-golden", func(t *testing.T) {
		gotA, err := audit.Canonical(1, goldenEntryOrderA())
		if err != nil {
			t.Fatalf("Canonical(orderA) = %v", err)
		}
		gotB, err := audit.Canonical(1, goldenEntryOrderB())
		if err != nil {
			t.Fatalf("Canonical(orderB) = %v", err)
		}
		if !bytes.Equal(gotA, gotB) {
			t.Fatalf("Canonical differs across map orders:\nA: %s\nB: %s", gotA, gotB)
		}
		if !bytes.Equal(gotA, golden) {
			t.Fatalf("Canonical does not match golden:\ngot:  %s\nwant: %s", gotA, golden)
		}
	})

	t.Run("unicode-nfc-nfd-keys-and-values", func(t *testing.T) {
		eNFC := audit.Entry{
			At:          time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
			PrincipalID: "pr_\u00e9",
			Actor:       "actor_\u00f1",
			Action:      audit.ActOpTransition,
			Target:      "op_\u00fc",
			OpID:        "op_1",
			Detail: map[string]any{
				"caf\u00e9": map[string]any{
					"na\u00efve": "r\u00e9sum\u00e9",
				},
			},
		}
		eNFD := audit.Entry{
			At:          time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
			PrincipalID: "pr_e\u0301",
			Actor:       "actor_n\u0303",
			Action:      audit.ActOpTransition,
			Target:      "op_u\u0308",
			OpID:        "op_1",
			Detail: map[string]any{
				"cafe\u0301": map[string]any{
					"nai\u0308ve": "re\u0301sume\u0301",
				},
			},
		}

		bNFC, err := audit.Canonical(7, eNFC)
		if err != nil {
			t.Fatalf("Canonical(NFC) = %v", err)
		}
		bNFD, err := audit.Canonical(7, eNFD)
		if err != nil {
			t.Fatalf("Canonical(NFD) = %v", err)
		}
		if !bytes.Equal(bNFC, bNFD) {
			t.Fatalf("NFC and NFD produced different canonical bytes:\nNFC: %s\nNFD: %s", bNFC, bNFD)
		}
	})

	t.Run("nested-detail-and-numbers", func(t *testing.T) {
		negZero := math.Copysign(0, -1)
		e1 := audit.Entry{
			At:     time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
			Action: audit.ActKeysRotate,
			Detail: map[string]any{
				"z": negZero,
				"a": map[string]any{
					"y": []any{1, 2.5, "x<y>&z"},
					"x": nil,
				},
			},
		}
		e2 := audit.Entry{
			At:     time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
			Action: audit.ActKeysRotate,
			Detail: map[string]any{
				"a": map[string]any{
					"x": nil,
					"y": []any{json.Number("1"), json.Number("2.50"), "x<y>&z"},
				},
				"z": 0,
			},
		}

		b1, err := audit.Canonical(2, e1)
		if err != nil {
			t.Fatalf("Canonical(e1) = %v", err)
		}
		b2, err := audit.Canonical(2, e2)
		if err != nil {
			t.Fatalf("Canonical(e2) = %v", err)
		}
		if !bytes.Equal(b1, b2) {
			t.Fatalf("Canonical mismatch:\nb1: %s\nb2: %s", b1, b2)
		}
		if !json.Valid(b1) {
			t.Fatalf("Canonical output is not valid JSON: %s", b1)
		}
	})
}

// T-09-01-8
// FR-070 AC2
func FuzzCanonical_RoundTripStable(f *testing.F) {
	f.Add(int64(1), "pr_owner", "principal:pr_owner", audit.ActGateDecision, "op_0001", "op_0001", "reason", "caf\u00e9", "cafe\u0301", 3.0)
	f.Add(int64(42), "pr_2", "system:expirer", audit.ActOpTransition, "op_9", "op_9", "k\"\\<>&\n\t", "v\x00\x1f", "e\u0301", math.Copysign(0, -1))
	f.Add(int64(999), "", "cli", audit.ActKeysRotate, "kek", "", "num", "plain", "nested", 1e-7)

	f.Fuzz(func(t *testing.T, seq int64, principalID, actor, action, target, opID, k, v1, v2 string, num float64) {
		if math.IsNaN(num) || math.IsInf(num, 0) {
			return
		}
		entry := audit.Entry{
			At:          time.Date(2026, 12, 1, 0, 0, 0, 123456789, time.UTC),
			PrincipalID: principalID,
			Actor:       actor,
			Action:      action,
			Target:      target,
			OpID:        opID,
			Detail: map[string]any{
				k:        v1,
				"nested": map[string]any{"s": v2, "n": num, "ok": true},
			},
		}

		b1, err := audit.Canonical(seq, entry)
		if err != nil {
			// Duplicate key after NFC normalization (e.g., k == "nested") is a valid rejection.
			return
		}
		if !json.Valid(b1) {
			t.Fatalf("Canonical produced invalid JSON: %q", b1)
		}

		dec := json.NewDecoder(bytes.NewReader(b1))
		dec.UseNumber()
		var obj map[string]any
		if err := dec.Decode(&obj); err != nil {
			t.Fatalf("decoding canonical JSON: %v (raw=%q)", err, b1)
		}

		atStr, _ := obj["at"].(string)
		parsedAt, err := time.Parse(time.RFC3339Nano, atStr)
		if err != nil {
			t.Fatalf("parsing canonical at %q: %v", atStr, err)
		}
		seqNum, _ := obj["seq"].(json.Number)
		parsedSeq, err := seqNum.Int64()
		if err != nil {
			t.Fatalf("parsing canonical seq %q: %v", seqNum, err)
		}
		detailMap, _ := obj["detail"].(map[string]any)

		reconstructed := audit.Entry{
			At:          parsedAt.UTC(),
			PrincipalID: strField(obj["principal_id"]),
			Actor:       strField(obj["actor"]),
			Action:      strField(obj["action"]),
			Target:      strField(obj["target"]),
			OpID:        strField(obj["op_id"]),
			Detail:      detailMap,
		}

		b2, err := audit.Canonical(parsedSeq, reconstructed)
		if err != nil {
			t.Fatalf("second Canonical() failed: %v", err)
		}
		if !bytes.Equal(b1, b2) {
			t.Fatalf("Canonical not round-trip stable:\nb1: %s\nb2: %s", b1, b2)
		}
	})
}

func strField(v any) string {
	s, _ := v.(string)
	return s
}

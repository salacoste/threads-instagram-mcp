package webhook_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/inbox"
	"github.com/salacoste/threads-instagram-mcp/internal/webhook"
)

func loadFixtureBody(t *testing.T, name string) []byte {
	t.Helper()
	p := filepath.Join("..", "..", "testdata", "fixtures", "threads", name+".json")
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read fixture %s: %v", p, err)
	}
	var env struct {
		Body json.RawMessage `json:"body"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("unmarshal fixture %s: %v", name, err)
	}
	return env.Body
}

// T-13-04-1
// FR-092 AC2
func TestParseThreads_Fields(t *testing.T) {
	fixtureCases := []struct {
		fixture  string
		wantKind inbox.Kind
		wantRef  string
	}{
		{fixture: "webhook_replies", wantKind: inbox.KindReply, wantRef: "8901234"},
		{fixture: "webhook_mentions", wantKind: inbox.KindMention, wantRef: "8901234"},
		{fixture: "webhook_publish", wantKind: inbox.KindPublish, wantRef: "8901235"},
		{fixture: "webhook_delete", wantKind: inbox.KindDelete, wantRef: "8901236"},
	}

	for _, tc := range fixtureCases {
		t.Run(tc.fixture, func(t *testing.T) {
			body := loadFixtureBody(t, tc.fixture)
			evs, err := webhook.ParseThreads(body)
			if err != nil {
				t.Fatalf("ParseThreads(%s): %v", tc.fixture, err)
			}
			if len(evs) != 1 {
				t.Fatalf("len(evs) = %d, want 1", len(evs))
			}
			if evs[0].Kind != tc.wantKind {
				t.Errorf("Kind = %q, want %q", evs[0].Kind, tc.wantKind)
			}
			if evs[0].RefID != tc.wantRef {
				t.Errorf("RefID = %q, want %q", evs[0].RefID, tc.wantRef)
			}
			if evs[0].TargetID != "78901" {
				t.Errorf("TargetID = %q, want 78901", evs[0].TargetID)
			}
			if evs[0].At.IsZero() {
				t.Errorf("At is zero, want parsed timestamp")
			}
		})
	}

	t.Run("legacy_entry_changes_envelope", func(t *testing.T) {
		raw := []byte(`{"object":"threads","entry":[{"id":"78901","time":1723226877,"changes":[{"field":"replies","value":{"id":"r_99","text":"hi","username":"bob"}}]}]}`)
		evs, err := webhook.ParseThreads(raw)
		if err != nil {
			t.Fatalf("ParseThreads legacy: %v", err)
		}
		if len(evs) != 1 || evs[0].Kind != inbox.KindReply || evs[0].RefID != "r_99" || evs[0].TargetID != "78901" {
			t.Fatalf("legacy parsed = %+v", evs)
		}
	})

	t.Run("unknown_field_quotes", func(t *testing.T) {
		raw := []byte(`{"app_id":"1","target_id":"78901","time":1723226877,"values":{"field":"quotes","value":{"id":"q1"}}}`)
		evs, err := webhook.ParseThreads(raw)
		if err != nil {
			t.Fatalf("unknown field returned error: %v", err)
		}
		if len(evs) != 0 {
			t.Errorf("unknown field events = %+v, want empty", evs)
		}
	})

	t.Run("truncated_json", func(t *testing.T) {
		if _, err := webhook.ParseThreads([]byte(`{"entry":`)); err == nil {
			t.Errorf("expected error for truncated JSON")
		}
	})

	t.Run("no_entry_and_no_values", func(t *testing.T) {
		if _, err := webhook.ParseThreads([]byte(`{"object":"threads"}`)); err == nil {
			t.Errorf("expected error for envelope without entry or values")
		}
	})
}

// T-13-04-2
// FR-092 AC2
func FuzzParseThreads(f *testing.F) {
	f.Add([]byte(`{"app_id":"1","target_id":"78901","time":1723226877,"values":{"field":"replies","value":{"id":"1","text":"hi","username":"u"}}}`))
	f.Add([]byte(`{"app_id":"1","target_id":"78901","time":1723226877,"values":{"field":"mentions","value":{"id":"2","text":"@u"}}}`))
	f.Add([]byte(`{"app_id":"1","target_id":"78901","time":1723226877,"values":{"field":"publish","value":{"id":"3"}}}`))
	f.Add([]byte(`{"app_id":"1","target_id":"78901","time":1723226877,"values":{"field":"delete","value":{"id":"4"}}}`))
	f.Add([]byte(`{"object":"threads","entry":[{"id":"78901","changes":[{"field":"replies","value":{"id":"5"}}]}]}`))
	f.Add([]byte(`{"entry":`))

	f.Fuzz(func(t *testing.T, data []byte) {
		evs, err := webhook.ParseThreads(data)
		if err != nil {
			return
		}
		for _, ev := range evs {
			switch ev.Kind {
			case inbox.KindReply, inbox.KindMention, inbox.KindPublish, inbox.KindDelete:
			case inbox.KindDM:
				t.Fatalf("unexpected DM kind from Threads parser: %q", ev.Kind)
			default:
				t.Fatalf("unexpected parsed kind %q", ev.Kind)
			}
		}
	})
}

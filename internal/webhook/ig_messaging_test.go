package webhook_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/webhook"
)

func loadIGFixtureBody(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "fixtures", "instagram", "messaging", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	var env struct {
		Body json.RawMessage `json:"body"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("unmarshal fixture %s: %v", name, err)
	}
	return env.Body
}

// T-20-04-1
// FR-123 AC3
func TestParseIGMessaging_Events(t *testing.T) {
	t.Run("text-message", func(t *testing.T) {
		body := loadIGFixtureBody(t, "webhook_messages.json")
		msgs, err := webhook.ParseIGMessaging(body)
		if err != nil {
			t.Fatalf("ParseIGMessaging: %v", err)
		}
		if len(msgs) != 1 {
			t.Fatalf("len(msgs) = %d, want 1", len(msgs))
		}
		got := msgs[0]
		if got.AccountIGID != "igb_1" {
			t.Errorf("AccountIGID = %q, want igb_1", got.AccountIGID)
		}
		if got.SenderIGSID != "igsid_100" {
			t.Errorf("SenderIGSID = %q, want igsid_100", got.SenderIGSID)
		}
		if got.MID != "mid_wh_0001" {
			t.Errorf("MID = %q, want mid_wh_0001", got.MID)
		}
		if got.Text != "Hi, do you ship to Berlin?" {
			t.Errorf("Text = %q, want %q", got.Text, "Hi, do you ship to Berlin?")
		}
		wantAt := time.UnixMilli(1796126100000).UTC()
		if !got.At.Equal(wantAt) {
			t.Errorf("At = %v, want %v", got.At, wantAt)
		}
		if got.Echo {
			t.Errorf("Echo = true, want false")
		}
	})

	t.Run("echo-ignored", func(t *testing.T) {
		body := loadIGFixtureBody(t, "webhook_messages_echo.json")
		msgs, err := webhook.ParseIGMessaging(body)
		if err != nil {
			t.Fatalf("ParseIGMessaging(echo): %v", err)
		}
		if len(msgs) != 0 {
			t.Fatalf("len(msgs) = %d, want 0 for echo event: %+v", len(msgs), msgs)
		}
	})

	t.Run("unknown-field-ignored", func(t *testing.T) {
		raw := []byte(`{
			"object": "instagram",
			"entry": [
				{
					"id": "igb_1",
					"time": 1796126100,
					"messaging": [
						{"sender": {"id": "igsid_100"}, "recipient": {"id": "igb_1"}, "timestamp": 1796126100000, "reaction": {"mid": "m1", "action": "react"}},
						{"sender": {"id": "igsid_100"}, "recipient": {"id": "igb_1"}, "timestamp": 1796126101000, "read": {"mid": "m1"}}
					]
				},
				{
					"id": "igb_1",
					"time": 1796126102,
					"changes": [{"field": "comments", "value": {"id": "c1"}}]
				}
			]
		}`)
		msgs, err := webhook.ParseIGMessaging(raw)
		if err != nil {
			t.Fatalf("ParseIGMessaging(unknown fields): %v", err)
		}
		if len(msgs) != 0 {
			t.Fatalf("len(msgs) = %d, want 0: %+v", len(msgs), msgs)
		}
	})

	t.Run("multiple-entries", func(t *testing.T) {
		raw := []byte(`{
			"object": "instagram",
			"entry": [
				{
					"id": "igb_1",
					"time": 1796126100,
					"messaging": [
						{"sender": {"id": "igsid_101"}, "recipient": {"id": "igb_1"}, "timestamp": 1796126100000, "message": {"mid": "mid_a", "text": "First"}},
						{"sender": {"id": "igb_1"}, "recipient": {"id": "igsid_101"}, "timestamp": 1796126105000, "message": {"mid": "mid_echo", "text": "Echo", "is_echo": true}}
					]
				},
				{
					"id": "",
					"time": 1796126200,
					"messaging": [
						{"sender": {"id": "igsid_102"}, "recipient": {"id": "igb_2"}, "timestamp": 1796126200000, "message": {"mid": "mid_b", "text": "Second"}}
					]
				}
			]
		}`)
		msgs, err := webhook.ParseIGMessaging(raw)
		if err != nil {
			t.Fatalf("ParseIGMessaging(multiple): %v", err)
		}
		if len(msgs) != 2 {
			t.Fatalf("len(msgs) = %d, want 2: %+v", len(msgs), msgs)
		}
		if msgs[0].MID != "mid_a" || msgs[0].AccountIGID != "igb_1" || msgs[0].Text != "First" {
			t.Errorf("msgs[0] = %+v", msgs[0])
		}
		if msgs[1].MID != "mid_b" || msgs[1].AccountIGID != "igb_2" || msgs[1].Text != "Second" {
			t.Errorf("msgs[1] = %+v", msgs[1])
		}
	})
}

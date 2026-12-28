package metafake

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// IGMessageEvent configures an Instagram messaging webhook delivered by EmitIGMessage.
type IGMessageEvent struct {
	From string
	To   string
	Text string
	MID  string
	At   time.Time
	Echo bool
}

// EmitIGMessage POSTs a signed Instagram messaging webhook (normal or echo) to url.
func (f *Fake) EmitIGMessage(url string, ev IGMessageEvent) error {
	body, err := f.igMessageWebhookBody(ev)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("metafake: ig message webhook request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Hub-Signature-256", sign(f.cfg.appSecret, body))
	resp, err := f.mediaClient().Do(req)
	if err != nil {
		return fmt.Errorf("metafake: ig message webhook post: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("metafake: ig message webhook HTTP %d", resp.StatusCode)
	}
	return nil
}

func (f *Fake) igMessageWebhookBody(ev IGMessageEvent) ([]byte, error) {
	fxName := "ig/messaging/webhook_messages"
	if ev.Echo {
		fxName = "ig/messaging/webhook_messages_echo"
	}

	f.c.mu.Lock()
	fx := f.c.fx[fxName]
	at := ev.At
	if at.IsZero() {
		at = f.c.now()
	}
	mid := ev.MID
	if mid == "" {
		f.c.nIGMessage++
		mid = fmt.Sprintf("mid_wh_%04d", f.c.nIGMessage)
	}
	entryID := ev.To
	if ev.Echo {
		entryID = ev.From
		if f.c.igAccounts[ev.From] == nil && f.c.igAccounts[ev.To] != nil {
			entryID = ev.To
		}
	}
	if entryID == "" {
		entryID = IGBusinessAccountID
	}
	f.c.mu.Unlock()

	if fx == nil {
		return nil, fmt.Errorf("metafake: missing fixture %s", fxName)
	}
	env := cloneMap(fx.body)
	entries, _ := env["entry"].([]any)
	if len(entries) == 0 {
		return nil, fmt.Errorf("metafake: fixture %s has empty entry array", fxName)
	}
	entry0, _ := entries[0].(map[string]any)
	if entry0 == nil {
		return nil, fmt.Errorf("metafake: fixture %s entry[0] is not an object", fxName)
	}
	set(entry0, "id", entryID)
	set(entry0, "time", at.Unix())

	messaging, _ := entry0["messaging"].([]any)
	if len(messaging) == 0 {
		return nil, fmt.Errorf("metafake: fixture %s has empty messaging array", fxName)
	}
	item, _ := messaging[0].(map[string]any)
	if item == nil {
		return nil, fmt.Errorf("metafake: fixture %s messaging[0] is not an object", fxName)
	}
	if sender := obj(item, "sender"); sender != nil {
		set(sender, "id", ev.From)
	}
	if recipient := obj(item, "recipient"); recipient != nil {
		set(recipient, "id", ev.To)
	}
	set(item, "timestamp", at.UnixMilli())
	if msg := obj(item, "message"); msg != nil {
		set(msg, "mid", mid)
		set(msg, "text", ev.Text)
		if ev.Echo {
			msg["is_echo"] = true
		} else {
			delete(msg, "is_echo")
		}
	}
	return encodeJSON(env), nil
}

// webhookFields are the supported Threads webhook fields.
var webhookFields = map[string]bool{
	"replies":  true,
	"mentions": true,
	"publish":  true,
	"delete":   true,
}

// EmitWebhook POSTs a signed Meta webhook ("replies", "mentions", "publish", or "delete") to url.
//
// The body is the documented Threads notification taken from the webhook_<field> fixture
// ({app_id, topic, target_id, time, subscription_id, has_uid_field, values:{value, field}}) with
// the keys of payload merged into values.value. X-Hub-Signature-256 is "sha256=" + hex HMAC-SHA256
// of the exact body bytes with the app secret. Delivery uses the WithMediaClient client.
func (f *Fake) EmitWebhook(url, field string, payload any) (*http.Response, error) {
	if !webhookFields[field] {
		return nil, fmt.Errorf("metafake: unsupported webhook field %q (want replies, mentions, publish, or delete)", field)
	}
	body, err := f.webhookBody(field, payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("metafake: webhook request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Hub-Signature-256", sign(f.cfg.appSecret, body))
	return f.mediaClient().Do(req)
}

func (f *Fake) webhookBody(field string, payload any) ([]byte, error) {
	env := cloneMap(f.c.fx["webhook_"+field].body)
	values := obj(env, "values")
	if values == nil {
		return nil, fmt.Errorf("metafake: fixture webhook_%s has no values object", field)
	}
	value := obj(values, "value")
	if value == nil {
		value = map[string]any{}
		values["value"] = value
	}
	if payload != nil {
		raw, ok := payload.(json.RawMessage)
		if !ok {
			b, err := json.Marshal(payload)
			if err != nil {
				return nil, fmt.Errorf("metafake: webhook payload: %w", err)
			}
			raw = b
		}
		extra, err := decodeObject(raw)
		if err != nil {
			return nil, fmt.Errorf("metafake: webhook payload must be a JSON object: %w", err)
		}
		for k, v := range extra {
			value[k] = v
		}
	}
	values["field"] = field
	return encodeJSON(env), nil
}

func sign(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

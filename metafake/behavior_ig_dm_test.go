package metafake_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/metafake"
)

func igSendDMJSON(t testing.TB, a *api, igUserID, tok, recipientID, text, tag string) reply {
	t.Helper()
	payload := map[string]any{
		"recipient": map[string]any{"id": recipientID},
		"message":   map[string]any{"text": text},
	}
	if tag != "" {
		payload["tag"] = tag
	}
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal send DM: %v", err)
	}
	return postWithBody(t, a, "/"+igUserID+"/messages", "application/json", b, tok)
}

func assertDMSendOK(t *testing.T, label string, r reply, sendOKFx fixture, wantRecipient string) string {
	t.Helper()
	if r.status != sendOKFx.Status {
		t.Fatalf("%s: HTTP %d, want %d: %s", label, r.status, sendOKFx.Status, r.body)
	}
	m := r.json(t)
	assertKeySetEqual(t, label, m, sendOKFx.Body)
	if m["recipient_id"] != wantRecipient {
		t.Errorf("%s: recipient_id = %v, want %s", label, m["recipient_id"], wantRecipient)
	}
	mid, _ := m["message_id"].(string)
	if mid == "" {
		t.Errorf("%s: message_id is empty", label)
	}
	return mid
}

// T-20-01-1
// FR-123 AC2
func TestBehavior_IGDM_ListConversationsAndThread(t *testing.T) {
	f := metafake.New(t)
	if err := f.ApplySeed("ig-dm-three-threads"); err != nil {
		t.Fatalf("ApplySeed(ig-dm-three-threads): %v", err)
	}
	a := igRTFacebook(t, f)
	tok := metafake.IGUnifiedToken

	convsFx := loadIGFixture(t, "messaging/conversations_page1.json")
	threadFx := loadIGFixture(t, "messaging/conversation_messages.json")

	// Page 1: limit=2 on 3 threads -> 2 items + cursor + paging.next.
	r1 := a.do("GET", "/"+metafake.IGBusinessAccountID+"/conversations", url.Values{
		"platform": {"instagram"},
		"fields":   {"id,updated_time,participants"},
		"limit":    {"2"},
	}, tok)
	if r1.status != convsFx.Status {
		t.Fatalf("GET conversations page 1: HTTP %d: %s", r1.status, r1.body)
	}
	b1 := r1.json(t)
	assertKeySetEqual(t, "conversations_page1", b1, convsFx.Body)
	data1, _ := b1["data"].([]any)
	if len(data1) != 2 {
		t.Fatalf("page 1 len = %d, want 2", len(data1))
	}
	fxConvItem := convsFx.Body["data"].([]any)[0].(map[string]any)
	for i, raw := range data1 {
		row := raw.(map[string]any)
		assertKeySetEqual(t, "conv_item", row, fxConvItem)
		if i == 0 && row["id"] == "" {
			t.Errorf("first conversation id is empty")
		}
	}

	paging1, _ := b1["paging"].(map[string]any)
	if nextURL, _ := paging1["next"].(string); nextURL == "" {
		t.Fatalf("page 1 missing paging.next")
	}
	cursors1, _ := paging1["cursors"].(map[string]any)
	after, _ := cursors1["after"].(string)
	if after == "" {
		t.Fatalf("page 1 missing paging.cursors.after")
	}

	// Page 2: remaining 1 conversation, no paging.next.
	r2 := a.do("GET", "/"+metafake.IGBusinessAccountID+"/conversations", url.Values{
		"platform": {"instagram"},
		"fields":   {"id,updated_time,participants"},
		"limit":    {"2"},
		"after":    {after},
	}, tok)
	if r2.status != http.StatusOK {
		t.Fatalf("GET conversations page 2: HTTP %d: %s", r2.status, r2.body)
	}
	b2 := r2.json(t)
	data2, _ := b2["data"].([]any)
	if len(data2) != 1 {
		t.Fatalf("page 2 len = %d, want 1", len(data2))
	}
	if paging2, _ := b2["paging"].(map[string]any); paging2 != nil {
		if _, hasNext := paging2["next"]; hasNext {
			t.Errorf("page 2 unexpectedly has paging.next: %v", paging2["next"])
		}
	}

	// Read first thread: 12 messages in fixture shape, newest first.
	firstConvID, _ := data1[0].(map[string]any)["id"].(string)
	rThread := a.do("GET", "/"+firstConvID, url.Values{
		"fields": {"messages{id,created_time,from,to,message}"},
	}, tok)
	if rThread.status != threadFx.Status {
		t.Fatalf("GET thread %s: HTTP %d: %s", firstConvID, rThread.status, rThread.body)
	}
	bt := rThread.json(t)
	assertKeySetEqual(t, "conversation_messages", bt, threadFx.Body)
	msgsObj, _ := bt["messages"].(map[string]any)
	fxMsgsObj := threadFx.Body["messages"].(map[string]any)
	assertKeySetEqual(t, "conversation_messages.messages", msgsObj, fxMsgsObj)
	msgs, _ := msgsObj["data"].([]any)
	if len(msgs) != 12 {
		t.Fatalf("thread %s messages len = %d, want 12", firstConvID, len(msgs))
	}
	fxMsgItem := fxMsgsObj["data"].([]any)[0].(map[string]any)
	var prevAt time.Time
	for i, raw := range msgs {
		row := raw.(map[string]any)
		assertKeySetEqual(t, "msg_item", row, fxMsgItem)
		tsStr, _ := row["created_time"].(string)
		ts, err := time.Parse("2006-01-02T15:04:05-0700", tsStr)
		if err != nil {
			t.Fatalf("message[%d] invalid created_time %q: %v", i, tsStr, err)
		}
		if i > 0 && ts.After(prevAt) {
			t.Errorf("messages not newest first at index %d: %v > %v", i, ts, prevAt)
		}
		prevAt = ts
	}

	calls := f.Inspect().Calls()
	if len(calls) != 3 ||
		calls[0].Endpoint != metafake.EndpointIGDMConversations ||
		calls[1].Endpoint != metafake.EndpointIGDMConversations ||
		calls[2].Endpoint != metafake.EndpointIGDMThread {
		t.Errorf("unexpected recorded calls: %+v", calls)
	}
}

// T-20-01-2
// FR-123 AC2
// NFR-COMP-4
func TestBehavior_IGDM_StandardWindowBoundary(t *testing.T) {
	f := metafake.New(t)
	f.Seed("ig-dm-user-wrote-1h-ago")
	a := igRTFacebook(t, f)
	tok := metafake.IGUnifiedToken

	sendOKFx := loadIGFixture(t, "messaging/send_ok.json")
	outsideFx := loadIGFixture(t, "messaging/error_dm_outside_window.json")

	// Initial send at T0 (1h after user message).
	r0 := igSendDMJSON(t, a, metafake.IGBusinessAccountID, tok, metafake.IGDMUserID, "Initial reply", "")
	mid0 := assertDMSendOK(t, "initial-1h", r0, sendOKFx, metafake.IGDMUserID)

	stored := f.Inspect().IGMessages(metafake.IGBusinessAccountID, metafake.IGDMConversationID)
	if len(stored) != 2 || stored[1].ID != mid0 || !stored[1].Echo || stored[1].Text != "Initial reply" {
		t.Fatalf("unexpected inspected messages after initial send: %+v", stored)
	}

	t.Run("23h59m-ok", func(t *testing.T) {
		f.Clock().Advance(22*time.Hour + 59*time.Minute)
		r := igSendDMJSON(t, a, metafake.IGBusinessAccountID, tok, metafake.IGDMUserID, "Still inside 24h", "")
		assertDMSendOK(t, "23h59m-ok", r, sendOKFx, metafake.IGDMUserID)
	})

	t.Run("24h01m-outside", func(t *testing.T) {
		before := len(f.Inspect().IGMessages(metafake.IGBusinessAccountID, metafake.IGDMConversationID))
		f.Clock().Advance(2 * time.Minute)
		r := igSendDMJSON(t, a, metafake.IGBusinessAccountID, tok, metafake.IGDMUserID, "Outside 24h", "")
		assertIGErrorMatch(t, "24h01m-outside", r, outsideFx)
		if after := len(f.Inspect().IGMessages(metafake.IGBusinessAccountID, metafake.IGDMConversationID)); after != before {
			t.Errorf("rejected outside-window send stored a message: %d -> %d", before, after)
		}
	})
}

// T-20-01-3
// FR-123 AC2
// NFR-COMP-4
func TestBehavior_IGDM_HumanAgentWindowBoundary(t *testing.T) {
	f := metafake.New(t)
	f.Seed("ig-dm-user-wrote-6d-ago")
	a := igRTFacebook(t, f)
	tok := metafake.IGUnifiedToken

	sendOKFx := loadIGFixture(t, "messaging/send_ok.json")
	outsideFx := loadIGFixture(t, "messaging/error_dm_outside_window.json")

	t.Run("no-tag-6d-outside", func(t *testing.T) {
		r := igSendDMJSON(t, a, metafake.IGBusinessAccountID, tok, metafake.IGDMUserID, "No tag at 6d", "")
		assertIGErrorMatch(t, "no-tag-6d-outside", r, outsideFx)
	})

	t.Run("tag-6d23h-ok", func(t *testing.T) {
		f.Clock().Advance(23 * time.Hour)
		r := igSendDMJSON(t, a, metafake.IGBusinessAccountID, tok, metafake.IGDMUserID, "Human agent at 6d23h", "HUMAN_AGENT")
		mid := assertDMSendOK(t, "tag-6d23h-ok", r, sendOKFx, metafake.IGDMUserID)
		msgs := f.Inspect().IGMessages(metafake.IGBusinessAccountID, metafake.IGDMConversationID)
		last := msgs[len(msgs)-1]
		if last.ID != mid || last.Tag != "HUMAN_AGENT" {
			t.Errorf("stored message = %+v, want id=%s tag=HUMAN_AGENT", last, mid)
		}
	})

	t.Run("tag-7d01m-outside", func(t *testing.T) {
		f.Clock().Advance(1*time.Hour + 1*time.Minute)
		r := igSendDMJSON(t, a, metafake.IGBusinessAccountID, tok, metafake.IGDMUserID, "Human agent at 7d01m", "HUMAN_AGENT")
		assertIGErrorMatch(t, "tag-7d01m-outside", r, outsideFx)
	})
}

// T-20-01-4
// FR-123 AC2
// NFR-COMP-4
func TestBehavior_IGDM_NoUserMessageAndAccessDisabled(t *testing.T) {
	noUserFx := loadIGFixture(t, "messaging/error_dm_no_user_message.json")
	disabledFx := loadIGFixture(t, "messaging/error_dm_access_disabled.json")
	outsideFx := loadIGFixture(t, "messaging/error_dm_outside_window.json")
	sendOKFx := loadIGFixture(t, "messaging/send_ok.json")
	tok := metafake.IGUnifiedToken

	t.Run("no-user-message", func(t *testing.T) {
		f := metafake.New(t)
		f.Seed("ig-dm-no-user-message")
		a := igRTFacebook(t, f)

		rNoTag := igSendDMJSON(t, a, metafake.IGBusinessAccountID, tok, metafake.IGDMUserID, "Hello stranger", "")
		assertIGErrorMatch(t, "no-user-message", rNoTag, noUserFx)

		rTag := igSendDMJSON(t, a, metafake.IGBusinessAccountID, tok, metafake.IGDMUserID, "Hello stranger", "HUMAN_AGENT")
		assertIGErrorMatch(t, "no-user-message-human-agent", rTag, noUserFx)
	})

	t.Run("access-disabled", func(t *testing.T) {
		f := metafake.New(t)
		f.Seed("ig-dm-access-disabled")
		a := igRTFacebook(t, f)

		rList := a.do("GET", "/"+metafake.IGBusinessAccountID+"/conversations", url.Values{"platform": {"instagram"}}, tok)
		assertIGErrorMatch(t, "list-access-disabled", rList, disabledFx)

		rThread := a.do("GET", "/"+metafake.IGDMConversationID, url.Values{"fields": {"messages{id,created_time,from,to,message}"}}, tok)
		assertIGErrorMatch(t, "thread-access-disabled", rThread, disabledFx)

		rSend := igSendDMJSON(t, a, metafake.IGBusinessAccountID, tok, metafake.IGDMUserID, "Cannot send", "")
		assertIGErrorMatch(t, "send-access-disabled", rSend, disabledFx)

		// Verify token also omits messaging scopes for STORY-20-02 diagnostics.
		rDbg := a.do("GET", "/debug_token", url.Values{"input_token": {tok}}, tok)
		if rDbg.status != http.StatusOK {
			t.Fatalf("debug_token HTTP %d: %s", rDbg.status, rDbg.body)
		}
		scopesRaw, _ := rDbg.json(t)["data"].(map[string]any)["scopes"].([]any)
		for _, s := range scopesRaw {
			if s == "instagram_manage_messages" || s == "instagram_business_manage_messages" {
				t.Errorf("ig-dm-access-disabled token unexpectedly includes messaging scope %v", s)
			}
		}
	})

	t.Run("user-wrote-25h-ago", func(t *testing.T) {
		f := metafake.New(t)
		f.Seed("ig-dm-user-wrote-25h-ago")
		a := igRTFacebook(t, f)

		rNoTag := igSendDMJSON(t, a, metafake.IGBusinessAccountID, tok, metafake.IGDMUserID, "Too late for standard", "")
		assertIGErrorMatch(t, "25h-no-tag", rNoTag, outsideFx)

		rTag := igSendDMJSON(t, a, metafake.IGBusinessAccountID, tok, metafake.IGDMUserID, "OK with human agent", "HUMAN_AGENT")
		assertDMSendOK(t, "25h-human-agent", rTag, sendOKFx, metafake.IGDMUserID)
	})

	t.Run("faults-and-drop-after-commit", func(t *testing.T) {
		f := metafake.New(t)
		f.Seed("ig-dm-user-wrote-1h-ago")
		a := igRTFacebook(t, f)

		f.Faults().Add(metafake.Fault{Kind: metafake.Status5xx, Endpoint: metafake.EndpointIGDMConversations, Times: 1})
		if r := a.do("GET", "/"+metafake.IGBusinessAccountID+"/conversations", url.Values{"platform": {"instagram"}}, tok); r.status < 500 {
			t.Errorf("conversations Status5xx = %d, want 5xx", r.status)
		}

		f.Faults().Add(metafake.Fault{Kind: metafake.Status5xx, Endpoint: metafake.EndpointIGDMThread, Times: 1})
		if r := a.do("GET", "/"+metafake.IGDMConversationID, url.Values{"fields": {"messages{id}"}}, tok); r.status < 500 {
			t.Errorf("thread Status5xx = %d, want 5xx", r.status)
		}

		f.Faults().Add(metafake.Fault{Kind: metafake.DropAfterCommit, Endpoint: metafake.EndpointIGDMSend, Times: 1})
		bodyBytes, _ := json.Marshal(map[string]any{
			"recipient": map[string]any{"id": metafake.IGDMUserID},
			"message":   map[string]any{"text": "Committed before drop"},
		})
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, a.base+"/"+metafake.IGBusinessAccountID+"/messages", bytes.NewReader(bodyBytes))
		if err != nil {
			t.Fatalf("build request: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tok)
		if _, err := a.c.Do(req); err == nil {
			t.Fatalf("expected transport error on DropAfterCommit@ig_dm_send, got nil")
		}
		msgs := f.Inspect().IGMessages(metafake.IGBusinessAccountID, metafake.IGDMConversationID)
		if len(msgs) != 2 || msgs[1].Text != "Committed before drop" {
			t.Errorf("DropAfterCommit did not persist outbound message: %+v", msgs)
		}
	})

	// Verify KnownSeeds lists all 6 DM seeds.
	known := metafake.KnownSeeds()
	for _, s := range []string{
		"ig-dm-user-wrote-1h-ago",
		"ig-dm-user-wrote-25h-ago",
		"ig-dm-user-wrote-6d-ago",
		"ig-dm-no-user-message",
		"ig-dm-access-disabled",
		"ig-dm-three-threads",
	} {
		if !slices.Contains(known, s) {
			t.Errorf("KnownSeeds() missing %q", s)
		}
	}
}

// T-20-01-5
// FR-123 AC2
// NFR-COMP-4
func TestBehavior_IGDM_SendRatePerAccount(t *testing.T) {
	f := metafake.New(t)
	f.Seed("ig-dm-user-wrote-1h-ago")
	a := igRTFacebook(t, f)
	tok := metafake.IGUnifiedToken

	sendOKFx := loadIGFixture(t, "messaging/send_ok.json")
	rateFx := loadIGFixture(t, "messaging/error_dm_rate_limited.json")

	r1 := igSendDMJSON(t, a, metafake.IGBusinessAccountID, tok, metafake.IGDMUserID, "First in 1s", "")
	assertDMSendOK(t, "send-1", r1, sendOKFx, metafake.IGDMUserID)

	f.Clock().Advance(200 * time.Millisecond)
	r2 := igSendDMJSON(t, a, metafake.IGBusinessAccountID, tok, metafake.IGDMUserID, "Second in 1s", "")
	assertDMSendOK(t, "send-2", r2, sendOKFx, metafake.IGDMUserID)

	f.Clock().Advance(200 * time.Millisecond)
	r3 := igSendDMJSON(t, a, metafake.IGBusinessAccountID, tok, metafake.IGDMUserID, "Third in 1s (rate limited)", "")
	assertIGErrorMatch(t, "send-3-rate-limited", r3, rateFx)

	f.Clock().Advance(1 * time.Second)
	r4 := igSendDMJSON(t, a, metafake.IGBusinessAccountID, tok, metafake.IGDMUserID, "Fourth after 1s", "")
	assertDMSendOK(t, "send-4-after-1s", r4, sendOKFx, metafake.IGDMUserID)
}

// T-20-01-6
// FR-123 AC3
func TestBehavior_IGDM_EmitMessagesWebhookSigned(t *testing.T) {
	msgFx := loadIGFixture(t, "messaging/webhook_messages.json")
	echoFx := loadIGFixture(t, "messaging/webhook_messages_echo.json")

	for _, tc := range []struct {
		name   string
		secret string
		opts   func(*webhookReceiver) []metafake.Option
	}{
		{"default-secret", metafake.TestAppSecret, func(r *webhookReceiver) []metafake.Option {
			return []metafake.Option{metafake.WithMediaClient(r.Client())}
		}},
		{"custom-secret", "custom-ig-dm-secret", func(r *webhookReceiver) []metafake.Option {
			return []metafake.Option{metafake.WithMediaClient(r.Client()), metafake.WithAppSecret("custom-ig-dm-secret")}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recv := newWebhookReceiver(t)
			f := metafake.New(t, tc.opts(recv)...)
			f.Seed("ig-dm-user-wrote-1h-ago")
			at := f.Clock().Now()

			// Normal inbound DM event.
			if err := f.EmitIGMessage(recv.URL, metafake.IGMessageEvent{
				From: metafake.IGDMUserID,
				To:   metafake.IGBusinessAccountID,
				Text: "Hi, do you ship to Berlin?",
				MID:  "mid_live_001",
				At:   at,
				Echo: false,
			}); err != nil {
				t.Fatalf("EmitIGMessage normal: %v", err)
			}
			body, hdr := recv.next(t)
			if got, want := hdr.Get("X-Hub-Signature-256"), hubSignature(tc.secret, body); got != want {
				t.Errorf("X-Hub-Signature-256 = %q, want %q", got, want)
			}
			var gotEnv map[string]any
			if err := json.Unmarshal(body, &gotEnv); err != nil {
				t.Fatalf("unmarshal webhook body: %v", err)
			}
			assertKeySetEqual(t, "webhook_messages", gotEnv, msgFx.Body)
			if gotEnv["object"] != "instagram" {
				t.Errorf("object = %v, want instagram", gotEnv["object"])
			}
			entry0 := gotEnv["entry"].([]any)[0].(map[string]any)
			msgItem := entry0["messaging"].([]any)[0].(map[string]any)
			fxMsgItem := msgFx.Body["entry"].([]any)[0].(map[string]any)["messaging"].([]any)[0].(map[string]any)
			assertKeySetEqual(t, "webhook_messages.messaging[0]", msgItem, fxMsgItem)
			msgObj := msgItem["message"].(map[string]any)
			assertKeySetEqual(t, "webhook_messages.message", msgObj, fxMsgItem["message"].(map[string]any))
			if msgObj["mid"] != "mid_live_001" || msgObj["text"] != "Hi, do you ship to Berlin?" {
				t.Errorf("unexpected message fields: %+v", msgObj)
			}
			if _, hasEcho := msgObj["is_echo"]; hasEcho {
				t.Errorf("non-echo webhook unexpectedly has is_echo")
			}

			// Echo DM event.
			if err := f.EmitIGMessage(recv.URL, metafake.IGMessageEvent{
				From: metafake.IGBusinessAccountID,
				To:   metafake.IGDMUserID,
				Text: "Yes, we ship to Berlin!",
				MID:  "mid_echo_001",
				At:   at.Add(time.Minute),
				Echo: true,
			}); err != nil {
				t.Fatalf("EmitIGMessage echo: %v", err)
			}
			echoBody, echoHdr := recv.next(t)
			if got, want := echoHdr.Get("X-Hub-Signature-256"), hubSignature(tc.secret, echoBody); got != want {
				t.Errorf("echo X-Hub-Signature-256 = %q, want %q", got, want)
			}
			var gotEcho map[string]any
			if err := json.Unmarshal(echoBody, &gotEcho); err != nil {
				t.Fatalf("unmarshal echo webhook body: %v", err)
			}
			echoMsgItem := gotEcho["entry"].([]any)[0].(map[string]any)["messaging"].([]any)[0].(map[string]any)
			fxEchoMsgItem := echoFx.Body["entry"].([]any)[0].(map[string]any)["messaging"].([]any)[0].(map[string]any)
			assertKeySetEqual(t, "webhook_messages_echo.messaging[0]", echoMsgItem, fxEchoMsgItem)
			echoMsgObj := echoMsgItem["message"].(map[string]any)
			assertKeySetEqual(t, "webhook_messages_echo.message", echoMsgObj, fxEchoMsgItem["message"].(map[string]any))
			if echoMsgObj["is_echo"] != true {
				t.Errorf("echo message.is_echo = %v, want true", echoMsgObj["is_echo"])
			}
		})
	}

	t.Run("server-control-emit_ig_message", func(t *testing.T) {
		recv := newWebhookReceiver(t)
		f := metafake.New(t, metafake.WithMediaClient(recv.Client()))
		f.Seed("ig-dm-user-wrote-1h-ago")
		a := igSrvAPI(t, f)

		ctrlPayload, _ := json.Marshal(map[string]any{
			"url":  recv.URL,
			"from": metafake.IGDMUserID,
			"to":   metafake.IGBusinessAccountID,
			"text": "Via control endpoint",
			"mid":  "mid_ctrl_001",
			"at":   f.Clock().Now().Format(time.RFC3339),
			"echo": false,
		})
		req, err := http.NewRequest(http.MethodPost, a.root+"/__control/emit_ig_message", bytes.NewReader(ctrlPayload))
		if err != nil {
			t.Fatalf("build control request: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := a.c.Do(req)
		if err != nil {
			t.Fatalf("POST /__control/emit_ig_message: %v", err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST /__control/emit_ig_message HTTP %d", resp.StatusCode)
		}
		body, hdr := recv.next(t)
		if got, want := hdr.Get("X-Hub-Signature-256"), hubSignature(metafake.TestAppSecret, body); got != want {
			t.Errorf("control X-Hub-Signature-256 = %q, want %q", got, want)
		}
		var env map[string]any
		if err := json.Unmarshal(body, &env); err != nil {
			t.Fatalf("unmarshal control webhook: %v", err)
		}
		msgObj := env["entry"].([]any)[0].(map[string]any)["messaging"].([]any)[0].(map[string]any)["message"].(map[string]any)
		if !reflect.DeepEqual(msgObj["mid"], "mid_ctrl_001") || !reflect.DeepEqual(msgObj["text"], "Via control endpoint") {
			t.Errorf("unexpected control message payload: %+v", msgObj)
		}
	})
}

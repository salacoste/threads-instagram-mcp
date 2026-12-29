package instagram_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
)

func TestFlow_DMRich_SetAndDeleteMessengerProfile(t *testing.T) {
	ctx := context.Background()
	prof, ok := instagram.ProfileFor(domain.AuthUnified)
	if !ok {
		t.Fatal("missing unified profile")
	}

	t.Run("set-ice-breakers-and-persistent-menu", func(t *testing.T) {
		var (
			gotMethod string
			gotPath   string
			gotQuery  string
			gotAuth   string
			gotBody   map[string]any
		)
		doer := dmRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotMethod = r.Method
			gotPath = r.URL.Path
			gotQuery = r.URL.RawQuery
			gotAuth = r.Header.Get("Authorization")
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotBody)
			return dmJSONResponse(http.StatusOK, `{"result":"success"}`), nil
		})

		client := instagram.NewClient(instagram.ClientConfig{
			Doer:     &http.Client{Transport: doer},
			Profile:  prof,
			Token:    "tok_default",
			IGUserID: "igb_1",
		})

		err := client.SetMessengerProfile(ctx, "tok_override", "igb_1", instagram.MessengerProfileRequest{
			IceBreakers: []instagram.IceBreaker{
				{Question: "Shipping?", Payload: "SHIP"},
			},
			PersistentMenu: []instagram.PersistentMenuItem{
				{Type: "postback", Title: "Help", Payload: "HELP"},
				{Type: "web_url", Title: "Site", URL: "https://example.com"},
			},
		})
		if err != nil {
			t.Fatalf("SetMessengerProfile: %v", err)
		}
		if gotMethod != http.MethodPost {
			t.Errorf("method = %q, want POST", gotMethod)
		}
		if !strings.HasSuffix(gotPath, "/igb_1/messenger_profile") {
			t.Errorf("path = %q, want suffix /igb_1/messenger_profile", gotPath)
		}
		if !strings.Contains(gotQuery, "platform=instagram") {
			t.Errorf("query = %q, want platform=instagram", gotQuery)
		}
		if gotAuth != "Bearer tok_override" {
			t.Errorf("Authorization = %q, want Bearer tok_override", gotAuth)
		}
		if gotBody["platform"] != "instagram" {
			t.Errorf("body.platform = %v, want instagram", gotBody["platform"])
		}
		if _, ok := gotBody["ice_breakers"]; !ok {
			t.Errorf("body missing ice_breakers: %+v", gotBody)
		}
		if _, ok := gotBody["persistent_menu"]; !ok {
			t.Errorf("body missing persistent_menu: %+v", gotBody)
		}
	})

	t.Run("delete-messenger-profile-fields", func(t *testing.T) {
		var (
			gotMethod string
			gotPath   string
			gotQuery  string
		)
		doer := dmRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotMethod = r.Method
			gotPath = r.URL.Path
			gotQuery = r.URL.RawQuery
			return dmJSONResponse(http.StatusOK, `{"result":"success"}`), nil
		})

		client := instagram.NewClient(instagram.ClientConfig{
			Doer:     &http.Client{Transport: doer},
			Profile:  prof,
			Token:    "tok_default",
			IGUserID: "igb_1",
		})

		if err := client.DeleteMessengerProfile(ctx, "", "igb_1", []string{"ice_breakers", "persistent_menu"}); err != nil {
			t.Fatalf("DeleteMessengerProfile: %v", err)
		}
		if gotMethod != http.MethodDelete {
			t.Errorf("method = %q, want DELETE", gotMethod)
		}
		if !strings.HasSuffix(gotPath, "/igb_1/messenger_profile") {
			t.Errorf("path = %q, want suffix /igb_1/messenger_profile", gotPath)
		}
		if !strings.Contains(gotQuery, "platform=instagram") || !strings.Contains(gotQuery, "fields=") {
			t.Errorf("query = %q, want platform=instagram and fields=", gotQuery)
		}
	})

	t.Run("delete-invalid-field-rejected", func(t *testing.T) {
		client := instagram.NewClient(instagram.ClientConfig{
			Doer:     &http.Client{Transport: dmRoundTripFunc(func(r *http.Request) (*http.Response, error) { t.Fatal("unexpected HTTP call"); return nil, nil })},
			Profile:  prof,
			Token:    "tok_default",
			IGUserID: "igb_1",
		})
		err := client.DeleteMessengerProfile(ctx, "", "igb_1", []string{"unknown_field"})
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument {
			t.Fatalf("err = %v, want invalid_argument", err)
		}
	})
}

func TestFlow_DMRich_SendRichDM(t *testing.T) {
	ctx := context.Background()
	prof, ok := instagram.ProfileFor(domain.AuthUnified)
	if !ok {
		t.Fatal("missing unified profile")
	}

	t.Run("quick-replies-and-reply-to-and-attachment", func(t *testing.T) {
		var gotBody map[string]any
		doer := dmRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/igb_1/messages") {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotBody)
			return dmJSONResponse(http.StatusOK, `{"recipient_id":"igsid_1","message_id":"mid_rich_1"}`), nil
		})

		client := instagram.NewClient(instagram.ClientConfig{
			Doer:     &http.Client{Transport: doer},
			Profile:  prof,
			Token:    "tok_default",
			IGUserID: "igb_1",
		})

		res, err := client.SendRichDM(ctx, "", "igb_1", instagram.RichDMRequest{
			RecipientIGSID: "igsid_1",
			Text:           "Pick an option",
			Tag:            "HUMAN_AGENT",
			ReplyToMID:     "mid_orig",
			QuickReplies: []instagram.QuickReply{
				{Title: "Yes", Payload: "YES"},
				{Title: "No", Payload: "NO"},
			},
			MediaAttachment: &instagram.DMMediaAttachment{
				Type: "image",
				URL:  "https://cdn.example.com/pic.jpg",
			},
		})
		if err != nil {
			t.Fatalf("SendRichDM: %v", err)
		}
		if res.MessageID != "mid_rich_1" || res.RecipientID != "igsid_1" {
			t.Fatalf("res = %+v", res)
		}
		if gotBody["messaging_type"] != "MESSAGE_TAG" || gotBody["tag"] != "HUMAN_AGENT" {
			t.Errorf("messaging_type/tag = %v / %v", gotBody["messaging_type"], gotBody["tag"])
		}
		replyTo, _ := gotBody["reply_to"].(map[string]any)
		if replyTo["mid"] != "mid_orig" {
			t.Errorf("reply_to = %+v, want mid=mid_orig", replyTo)
		}
		msg, _ := gotBody["message"].(map[string]any)
		if msg["text"] != "Pick an option" {
			t.Errorf("message.text = %v", msg["text"])
		}
		qrs, _ := msg["quick_replies"].([]any)
		if len(qrs) != 2 {
			t.Fatalf("quick_replies len = %d, want 2", len(qrs))
		}
		qr0, _ := qrs[0].(map[string]any)
		if qr0["content_type"] != "text" || qr0["title"] != "Yes" || qr0["payload"] != "YES" {
			t.Errorf("quick_replies[0] = %+v", qr0)
		}
		att, _ := msg["attachment"].(map[string]any)
		if att["type"] != "image" {
			t.Errorf("attachment.type = %v, want image", att["type"])
		}
	})

	t.Run("reaction-react-and-unreact", func(t *testing.T) {
		var gotBody map[string]any
		doer := dmRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotBody)
			return dmJSONResponse(http.StatusOK, `{"recipient_id":"igsid_1"}`), nil
		})

		client := instagram.NewClient(instagram.ClientConfig{
			Doer:     &http.Client{Transport: doer},
			Profile:  prof,
			Token:    "tok_default",
			IGUserID: "igb_1",
		})

		res, err := client.SendRichDM(ctx, "", "igb_1", instagram.RichDMRequest{
			RecipientIGSID: "igsid_1",
			Reaction: &instagram.DMReaction{
				Action: "react",
				MID:    "mid_target",
				Emoji:  "❤️",
			},
		})
		if err != nil {
			t.Fatalf("SendRichDM(react): %v", err)
		}
		if res.RecipientID != "igsid_1" {
			t.Errorf("RecipientID = %q, want igsid_1", res.RecipientID)
		}
		if gotBody["sender_action"] != "react" {
			t.Errorf("sender_action = %v, want react", gotBody["sender_action"])
		}
		pl, _ := gotBody["payload"].(map[string]any)
		if pl["message_id"] != "mid_target" || pl["reaction"] != "❤️" {
			t.Errorf("payload = %+v", pl)
		}

		// Unreact does not require emoji.
		gotBody = nil
		_, err = client.SendRichDM(ctx, "", "igb_1", instagram.RichDMRequest{
			RecipientIGSID: "igsid_1",
			Reaction: &instagram.DMReaction{
				Action: "unreact",
				MID:    "mid_target",
			},
		})
		if err != nil {
			t.Fatalf("SendRichDM(unreact): %v", err)
		}
		if gotBody["sender_action"] != "unreact" {
			t.Errorf("sender_action = %v, want unreact", gotBody["sender_action"])
		}
	})
}

package instagram_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
)

func loadEngagementFixtureBody(t *testing.T, relPath string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "fixtures", "instagram", relPath))
	if err != nil {
		t.Fatalf("read fixture %s: %v", relPath, err)
	}
	var env struct {
		Body json.RawMessage `json:"body"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("unmarshal fixture %s: %v", relPath, err)
	}
	return env.Body
}

func TestEngagementClient_SendPrivateReply(t *testing.T) {
	okBody := loadEngagementFixtureBody(t, filepath.Join("messaging", "private_reply_ok.json"))

	var gotPath, gotMethod string
	var gotPayload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotMethod = r.Method
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &gotPayload)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(okBody)
	}))
	defer srv.Close()

	prof, _ := instagram.ProfileFor(domain.AuthUnified)
	client := instagram.NewClient(instagram.ClientConfig{
		Doer:     srv.Client(),
		Profile:  prof,
		Token:    "tok_test",
		IGUserID: "igb_1",
		BaseURL:  srv.URL,
	})

	msgID, err := client.SendPrivateReply(context.Background(), "igb_1", "igc_999", "Thanks for commenting!")
	if err != nil {
		t.Fatalf("SendPrivateReply: %v", err)
	}
	if msgID != "mid_priv_reply_0001" {
		t.Errorf("msgID = %q, want mid_priv_reply_0001", msgID)
	}
	if gotMethod != http.MethodPost || gotPath != "/v22.0/igb_1/messages" {
		t.Errorf("request = %s %s, want POST /v22.0/igb_1/messages", gotMethod, gotPath)
	}
	recip, _ := gotPayload["recipient"].(map[string]any)
	msg, _ := gotPayload["message"].(map[string]any)
	if recip["comment_id"] != "igc_999" {
		t.Errorf("recipient.comment_id = %v, want igc_999", recip["comment_id"])
	}
	if msg["text"] != "Thanks for commenting!" {
		t.Errorf("message.text = %v, want 'Thanks for commenting!'", msg["text"])
	}

	// Validation: > 1000 UTF-8 bytes fails before calling Meta.
	if _, err := client.SendPrivateReply(context.Background(), "igb_1", "igc_999", strings.Repeat("é", 501)); err == nil {
		t.Fatalf("expected error for 1002 UTF-8 byte text")
	} else if e, ok := errs.As(err); !ok || e.Code != errs.CodeInvalidArgument {
		t.Errorf("err = %v, want invalid_argument", err)
	}
}

func TestEngagementClient_SetCommentsEnabled(t *testing.T) {
	var gotMethod, gotPath, gotEnabled string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotEnabled = r.URL.Query().Get("comment_enabled")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer srv.Close()

	prof, _ := instagram.ProfileFor(domain.AuthUnified)
	client := instagram.NewClient(instagram.ClientConfig{
		Doer:     srv.Client(),
		Profile:  prof,
		Token:    "tok_test",
		IGUserID: "igb_1",
		BaseURL:  srv.URL,
	})

	if err := client.SetCommentsEnabled(context.Background(), "igm_123", false); err != nil {
		t.Fatalf("SetCommentsEnabled(false): %v", err)
	}
	if gotMethod != http.MethodPost || gotPath != "/v22.0/igm_123" || gotEnabled != "false" {
		t.Errorf("got %s %s?comment_enabled=%s, want POST /v22.0/igm_123?comment_enabled=false", gotMethod, gotPath, gotEnabled)
	}
}

func TestEngagementClient_DeleteMediaAndGetSummary(t *testing.T) {
	okBody := loadEngagementFixtureBody(t, "media_delete_ok.json")

	var methods []string
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodDelete {
			_, _ = w.Write(okBody)
			return
		}
		if r.URL.Path == "/v22.0/igm_absent" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"message":"Unsupported get request. Object with ID 'igm_absent' does not exist","type":"GraphMethodException","code":100,"error_subcode":33}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"igm_555","media_type":"IMAGE","caption":"hello","permalink":"https://www.instagram.com/p/abc/","timestamp":"2026-12-28T10:00:00+0000"}`))
	}))
	defer srv.Close()

	prof, _ := instagram.ProfileFor(domain.AuthUnified)
	client := instagram.NewClient(instagram.ClientConfig{
		Doer:     srv.Client(),
		Profile:  prof,
		Token:    "tok_test",
		IGUserID: "igb_1",
		BaseURL:  srv.URL,
	})

	m, err := client.GetMediaSummary(context.Background(), "igm_555")
	if err != nil {
		t.Fatalf("GetMediaSummary: %v", err)
	}
	if m.ID != "igm_555" || m.MediaType != "IMAGE" || m.Caption != "hello" {
		t.Errorf("unexpected media summary: %+v", m)
	}

	if err := client.DeleteMedia(context.Background(), "igm_555"); err != nil {
		t.Fatalf("DeleteMedia: %v", err)
	}
	if len(methods) != 2 || methods[1] != http.MethodDelete || paths[1] != "/v22.0/igm_555" {
		t.Errorf("unexpected requests: methods=%v paths=%v", methods, paths)
	}

	if _, err := client.GetMediaSummary(context.Background(), "igm_absent"); err == nil {
		t.Fatalf("expected not_found error for absent media")
	} else if e, ok := errs.As(err); !ok || e.Code != errs.CodeNotFound {
		t.Errorf("err = %v, want errs.CodeNotFound", err)
	}
}

func TestEngagementClient_CollabInvites(t *testing.T) {
	listBody := loadEngagementFixtureBody(t, "collab_invites_ok.json")

	var gotRespondPayload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && r.URL.Path == "/v22.0/igb_1/collaboration_invites" {
			_, _ = w.Write(listBody)
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/v22.0/igb_1/collaboration_invites" {
			body, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(body, &gotRespondPayload)
			_, _ = w.Write([]byte(`{"success":true}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	prof, _ := instagram.ProfileFor(domain.AuthUnified)
	client := instagram.NewClient(instagram.ClientConfig{
		Doer:     srv.Client(),
		Profile:  prof,
		Token:    "tok_test",
		IGUserID: "igb_1",
		BaseURL:  srv.URL,
	})

	page, err := client.ListCollabInvites(context.Background(), "igb_1", 10, "")
	if err != nil {
		t.Fatalf("ListCollabInvites: %v", err)
	}
	if len(page.Items) != 2 {
		t.Fatalf("len(Items) = %d, want 2", len(page.Items))
	}
	if page.Items[0].MediaID != "igm_collab_001" || page.Items[0].MediaOwnerUsername != "brand_partner" {
		t.Errorf("unexpected item[0]: %+v", page.Items[0])
	}
	if page.After != "CUR_COLLAB_NEXT_1" {
		t.Errorf("After = %q, want CUR_COLLAB_NEXT_1", page.After)
	}
	if strings.Contains(page.After, "access_token") || strings.Contains(page.After, "http") {
		t.Errorf("cursor leaked raw paging.next URL: %q", page.After)
	}

	if err := client.RespondCollabInvite(context.Background(), "igb_1", "igm_collab_001", true); err != nil {
		t.Fatalf("RespondCollabInvite: %v", err)
	}
	if gotRespondPayload["media_id"] != "igm_collab_001" || gotRespondPayload["accept"] != true {
		t.Errorf("respond payload = %+v, want media_id=igm_collab_001 accept=true", gotRespondPayload)
	}
}

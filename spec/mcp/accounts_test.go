package mcp_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/mcpserver"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

// T-03-07-7
// FR-016 AC1
func TestMCP_Both_AccountsList_GrantWarning(t *testing.T) {
	now := time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			ts := newServer(t, withNow(now), withMetafakeSeed("two-accounts"))
			ts.seedAccount("local", metafake.OneAccountID, "alice", metafake.OneAccountToken, now.Add(10*24*time.Hour), allThreadsScopes())
			ts.seedAccount("local", metafake.SecondAccountID, "bob", metafake.SecondAccountToken, now.Add(60*24*time.Hour), allThreadsScopes())

			c := connect(t, ts, era, tpStdio)
			res := c.call("accounts_list", map[string]any{})
			if res.IsError {
				t.Fatalf("accounts_list returned isError: %+v", res.StructuredContent)
			}

			items, _ := structured(t, res)["items"].([]any)
			if len(items) != 2 {
				t.Fatalf("accounts_list items = %d, want 2", len(items))
			}

			hasGrantExpiring := func(item map[string]any) bool {
				ws, _ := item["warnings"].([]any)
				for _, raw := range ws {
					w, _ := raw.(map[string]any)
					if w["code"] == accounts.WarningGrantExpiring {
						return true
					}
				}
				return false
			}

			byHandle := map[string]map[string]any{}
			for _, raw := range items {
				m, _ := raw.(map[string]any)
				h, _ := m["handle"].(string)
				byHandle[h] = m
			}
			if !hasGrantExpiring(byHandle["alice"]) {
				t.Errorf("alice warnings = %+v, want grant_expiring", byHandle["alice"]["warnings"])
			}
			if hasGrantExpiring(byHandle["bob"]) {
				t.Errorf("bob warnings = %+v, want no grant_expiring", byHandle["bob"]["warnings"])
			}
		})
	}
}

// T-03-08-1
// FR-017 AC1
func TestMCP_Both_AccountsList_FieldsNoTokens(t *testing.T) {
	markers := testkit.MarkerSecrets()
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			ts := newServer(t, withMarkerSecrets(), withMetafakeSeed("two-accounts"))
			alice := ts.seedAccount("local", metafake.OneAccountID, "alice", markers.MetaToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())
			ts.seedAccount("local", metafake.SecondAccountID, "bob", markers.MetaTokenB, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())
			if _, err := ts.accounts.SetDefault(context.Background(), "local", alice.Handle); err != nil {
				t.Fatalf("SetDefault(alice): %v", err)
			}

			c := connect(t, ts, era, tpStdio)
			res := c.call("accounts_list", map[string]any{})
			if res.IsError {
				t.Fatalf("accounts_list returned isError: %+v", res.StructuredContent)
			}

			raw, err := json.Marshal(res.StructuredContent)
			if err != nil {
				t.Fatalf("marshal structuredContent: %v", err)
			}
			testkit.ScanForMarkers(t, "accounts_list structuredContent", raw)
			for _, block := range res.Content {
				if tc, ok := block.(*mcp.TextContent); ok {
					testkit.ScanForMarkers(t, "accounts_list textContent", []byte(tc.Text))
				}
			}

			items, _ := structured(t, res)["items"].([]any)
			if len(items) != 2 {
				t.Fatalf("accounts_list items = %d, want 2", len(items))
			}

			byHandle := map[string]map[string]any{}
			for _, rawItem := range items {
				m, _ := rawItem.(map[string]any)
				h, _ := m["handle"].(string)
				byHandle[h] = m
				for _, reqField := range []string{"account_id", "handle", "platform", "auth_profile", "status", "is_default", "token_expires_at", "grant_expires_at", "missing_scopes", "warnings"} {
					if _, ok := m[reqField]; !ok {
						t.Errorf("account %q missing field %q: %+v", h, reqField, m)
					}
				}
				if _, leaked := m["kek_id"]; leaked {
					t.Errorf("account %q leaked kek_id", h)
				}
			}
			if byHandle["alice"]["is_default"] != true {
				t.Errorf("alice is_default = %v, want true", byHandle["alice"]["is_default"])
			}
			if byHandle["bob"]["is_default"] != false {
				t.Errorf("bob is_default = %v, want false", byHandle["bob"]["is_default"])
			}
		})
	}
}

// T-03-08-2
// FR-017 AC2
func TestMCP_Both_AccountsSetDefault_ResourceAndNotification(t *testing.T) {
	cases := []struct {
		name           string
		era            string
		kind           transportKind
		expectNotified bool
	}{
		{"modern-stdio", eraModern, tpStdio, true},
		{"legacy-httpStateful", eraLegacy, tpHTTPStateful, true},
		{"modern-httpStateless", eraModern, tpHTTPStateless, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts := newServer(t, withMetafakeSeed("two-accounts"))
			ts.seedAccount("local", metafake.OneAccountID, "alice", metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())
			ts.seedAccount("local", metafake.SecondAccountID, "bob", metafake.SecondAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())
			if _, err := ts.accounts.SetDefault(context.Background(), "local", "alice"); err != nil {
				t.Fatalf("SetDefault(alice): %v", err)
			}

			notifCh := make(chan string, 4)
			var copts []connOpt
			if tc.expectNotified {
				copts = append(copts, withResourceUpdatedHandler(func(uri string) {
					notifCh <- uri
				}))
			}
			c := connect(t, ts, tc.era, tc.kind, copts...)

			if tc.expectNotified {
				if err := c.cs.Subscribe(opCtx(t), &mcp.SubscribeParams{URI: mcpserver.AccountsResourceURI}); err != nil {
					t.Fatalf("Subscribe(accounts): %v", err)
				}
			}

			setRes := c.call("accounts_set_default", map[string]any{"account": "bob"})
			if setRes.IsError {
				t.Fatalf("accounts_set_default returned isError: %+v", setRes.StructuredContent)
			}
			setBody := structured(t, setRes)
			if setBody["handle"] != "bob" || setBody["is_default"] != true {
				t.Fatalf("accounts_set_default = %+v, want handle=bob is_default=true", setBody)
			}

			// accounts_list reflects only bob as default.
			listRes := c.call("accounts_list", map[string]any{})
			if listRes.IsError {
				t.Fatalf("accounts_list returned isError: %+v", listRes.StructuredContent)
			}
			for _, rawItem := range structured(t, listRes)["items"].([]any) {
				m := rawItem.(map[string]any)
				wantDef := m["handle"] == "bob"
				if m["is_default"] != wantDef {
					t.Errorf("accounts_list %v is_default = %v, want %v", m["handle"], m["is_default"], wantDef)
				}
			}

			// resources/read of threads-instagram-mcp://accounts matches.
			readRes, err := c.cs.ReadResource(opCtx(t), &mcp.ReadResourceParams{URI: mcpserver.AccountsResourceURI})
			if err != nil || len(readRes.Contents) != 1 {
				t.Fatalf("ReadResource(accounts): err=%v res=%+v", err, readRes)
			}
			var fromRes map[string]any
			if err := json.Unmarshal([]byte(readRes.Contents[0].Text), &fromRes); err != nil {
				t.Fatalf("unmarshal resource: %v", err)
			}
			for _, rawItem := range fromRes["items"].([]any) {
				m := rawItem.(map[string]any)
				wantDef := m["handle"] == "bob"
				if m["is_default"] != wantDef {
					t.Errorf("resource %v is_default = %v, want %v", m["handle"], m["is_default"], wantDef)
				}
			}

			if tc.expectNotified {
				select {
				case uri := <-notifCh:
					if uri != mcpserver.AccountsResourceURI {
						t.Errorf("notification URI = %q, want %q", uri, mcpserver.AccountsResourceURI)
					}
				case <-time.After(2 * time.Second):
					t.Errorf("timed out waiting for notifications/resources/updated for %s", mcpserver.AccountsResourceURI)
				}
			}
		})
	}
}

// T-03-08-3
// FR-017 AC2
func TestMCP_Both_AccountsSetDefault_Unknown_NotFound(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			ts := newServer(t, withMetafakeSeed("one-account"))
			ts.seedAccount("local", metafake.OneAccountID, "alice", metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())
			if _, err := ts.accounts.SetDefault(context.Background(), "local", "alice"); err != nil {
				t.Fatalf("SetDefault(alice): %v", err)
			}

			c := connect(t, ts, era, tpStdio)
			res := c.call("accounts_set_default", map[string]any{"account": "nobody"})
			if !res.IsError {
				t.Fatalf("expected isError for unknown account, got %+v", res.StructuredContent)
			}
			errObj, _ := structured(t, res)["error"].(map[string]any)
			if errObj["kind"] != "not_found" {
				t.Errorf("error.kind = %v, want not_found", errObj["kind"])
			}

			// Default remains alice.
			listRes := c.call("accounts_list", map[string]any{})
			items := structured(t, listRes)["items"].([]any)
			if len(items) != 1 || items[0].(map[string]any)["is_default"] != true {
				t.Errorf("default changed unexpectedly: %+v", items)
			}
		})
	}
}

// T-03-08-7
// FR-017 AC1
func TestMCP_Both_AccountsConnect_URLAndLegacyResult(t *testing.T) {
	t.Run("legacy-returns-authorize-url", func(t *testing.T) {
		ts := newServer(t, withMetafakeSeed("one-account"))
		c := connect(t, ts, eraLegacy, tpStdio)
		res := c.call("accounts_connect", map[string]any{})
		if res.IsError {
			t.Fatalf("accounts_connect returned isError: %+v", res.StructuredContent)
		}
		body := structured(t, res)
		authURL, _ := body["authorize_url"].(string)
		if !strings.Contains(authURL, "/oauth/authorize") {
			t.Errorf("authorize_url = %q, want /oauth/authorize", authURL)
		}
		if body["expires_at"] == "" {
			t.Errorf("expires_at is empty")
		}
	})

	t.Run("modern-url-capable-returns-url-elicitation", func(t *testing.T) {
		ts := newServer(t, withMetafakeSeed("one-account"))
		c := connect(t, ts, eraModern, tpStdio, withManualRoundTrips(), withURLCapability())
		res := c.call("accounts_connect", map[string]any{})
		if !res.NeedsInput() {
			t.Fatalf("expected NeedsInput for modern URL-capable client, got %+v", res)
		}
		urlReq, ok := res.InputRequests["url"].(*mcp.ElicitParams)
		if !ok || urlReq.Mode != "url" || !strings.Contains(urlReq.URL, "/oauth/authorize") {
			t.Fatalf("unexpected URL elicit params: %+v", res.InputRequests)
		}
	})
}

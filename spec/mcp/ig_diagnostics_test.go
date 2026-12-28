package mcp_test

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

func seedIGAccountDirect(
	t *testing.T,
	ts *testServer,
	igUserID, username string,
	profile domain.AuthProfile,
	token string,
	scopes []string,
) accounts.Account {
	t.Helper()
	ctx := context.Background()
	acct, err := ts.accounts.UpsertAccount(ctx, accounts.UpsertAccountParams{
		PrincipalID: "local",
		Platform:    accounts.PlatformInstagram,
		MetaUserID:  igUserID,
		Handle:      username,
		AuthProfile: string(profile),
		Status:      accounts.StatusActive,
	})
	if err != nil {
		t.Fatalf("UpsertAccount(%s): %v", username, err)
	}
	if err := ts.tokens.Put(ctx, accounts.Token{
		AccountID:   acct.ID,
		Kind:        accounts.TokenKindLongLived,
		Value:       token,
		RefreshedAt: ts.clk.Now().UTC(),
		Scopes:      scopes,
		Source:      accounts.TokenSourceImported,
	}); err != nil {
		t.Fatalf("tokens.Put(%s): %v", username, err)
	}
	return acct
}

// T-16-03-9
// FR-110 AC2
func TestMCP_Both_ServerDiagnostics_IGProfiles(t *testing.T) {
	raw, err := os.ReadFile("testdata/server_diagnostics/ig_profiles.golden.json")
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	var want any
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatalf("unmarshal golden: %v", err)
	}

	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			ts := newServer(t,
				withWave1(),
				withVersion("v0.0.0-test", "0000000"),
				withMode("local"),
				withToolsets("ops", "ig.read", "ig.write"),
			)

			// Account 1: unified with full scopes.
			ts.mf.SeedIGAccount(metafake.IGAccount{
				IGUserID:    metafake.IGUnifiedAccountID,
				Username:    "ig_full_biz",
				Name:        "Full Scope Biz",
				AccountType: "BUSINESS",
				Profile:     metafake.IGProfileUnified,
				Token:       metafake.IGUnifiedToken,
				Scopes:      []string{"instagram_basic", "instagram_content_publish", "pages_show_list", "business_management"},
			})
			seedIGAccountDirect(t, ts,
				metafake.IGUnifiedAccountID,
				"ig_full_biz",
				domain.AuthUnified,
				metafake.IGUnifiedToken,
				[]string{"instagram_basic", "instagram_content_publish", "pages_show_list", "business_management"},
			)

			// Account 2: unified without publish scope (ig-no-publish-scope semantics).
			const noPubID = "17841400000010009"
			const noPubTok = "FAKE_SUAT_NOPUB_0009"
			ts.mf.SeedIGAccount(metafake.IGAccount{
				IGUserID:    noPubID,
				Username:    "ig_read_only_biz",
				Name:        "No Publish Scope Biz",
				AccountType: "BUSINESS",
				Profile:     metafake.IGProfileUnified,
				Token:       noPubTok,
				Scopes:      []string{"instagram_basic", "pages_show_list"},
			})
			seedIGAccountDirect(t, ts,
				noPubID,
				"ig_read_only_biz",
				domain.AuthUnified,
				noPubTok,
				[]string{"instagram_basic", "pages_show_list"},
			)

			c := connect(t, ts, era, tpStdio)
			res := c.call("server_diagnostics", map[string]any{})
			if res.IsError {
				t.Fatalf("server_diagnostics returned isError: %+v", res.StructuredContent)
			}

			got := normalize(t, res.StructuredContent)
			// Normalize era to golden's sentinel / current era check.
			if m, ok := got.(map[string]any); ok {
				if m["era"] != era {
					t.Errorf("era = %v, want %q", m["era"], era)
				}
				m["era"] = "<non-empty>"
			}
			got = substituteSentinels(t, "$", got, want)
			if !reflect.DeepEqual(got, want) {
				gb, _ := json.MarshalIndent(got, "", "  ")
				wb, _ := json.MarshalIndent(want, "", "  ")
				t.Errorf("server_diagnostics differs from golden\n--- got ---\n%s\n--- want ---\n%s", gb, wb)
			}
		})
	}
}

// T-16-03-10
// FR-110 AC2
func TestMCP_Both_IgPublish_MissingScope(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			ts := newServer(t,
				withWave1(),
				withMetafakeSeed("ig-no-publish-scope"),
				withToolsets("ops", "ig.read", "ig.write"),
			)
			seedIGAccountDirect(t, ts,
				metafake.IGUnifiedAccountID,
				metafake.IGUnifiedUsername,
				domain.AuthUnified,
				metafake.IGUnifiedToken,
				[]string{"instagram_basic", "pages_show_list"},
			)

			c := connect(t, ts, era, tpStdio)
			res := c.call("ig_publish", map[string]any{
				"kind":  "image",
				"media": []map[string]any{{"url": "https://cdn.example.com/photo.jpg"}},
			})
			if !res.IsError {
				t.Fatalf("ig_publish returned isError=false, want true")
			}

			errObj, _ := structured(t, res)["error"].(map[string]any)
			if errObj == nil {
				t.Fatalf("missing error object: %+v", res.StructuredContent)
			}
			if errObj["kind"] != "missing_scope" {
				t.Errorf("error.kind = %v, want missing_scope", errObj["kind"])
			}
			// Verify missing_scope metadata in errs.Codes() has category=permission, retryable=false.
			foundCode := false
			for _, ci := range errs.Codes() {
				if ci.Code == errs.CodeMissingScope {
					foundCode = true
					if ci.Category != errs.CategoryPermission || ci.Retryable {
						t.Errorf("CodeMissingScope info = %+v, want category=permission retryable=false", ci)
					}
				}
			}
			if !foundCode {
				t.Errorf("CodeMissingScope not found in errs.Codes()")
			}
			if retryable, _ := errObj["retryable"].(bool); retryable {
				t.Errorf("error.retryable = true, want false")
			}
			if hint, _ := errObj["hint"].(string); !strings.Contains(hint, "instagram_content_publish") {
				t.Errorf("error.hint = %q, want to mention instagram_content_publish", hint)
			}
			if calls := ts.mf.Inspect().Calls(); len(calls) != 0 {
				t.Errorf("metafake recorded %d calls, want 0 before missing_scope check", len(calls))
			}
		})
	}
}

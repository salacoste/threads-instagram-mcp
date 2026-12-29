package instagram_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/graph"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
)

type pageRoundTripFunc func(*http.Request) (*http.Response, error)

func (f pageRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func pageJSONResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

// T-24-05-2
// FR-220 AC2
func TestPages_BusinessManagerDiscoveryAndDedupe(t *testing.T) {
	ctx := context.Background()
	prof, ok := instagram.ProfileFor(domain.AuthFBLoginPage)
	if !ok {
		t.Fatal("missing fb_login_page profile")
	}

	// Verify the synthesized fixture exists and decodes cleanly.
	fixBytes, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "fixtures", "instagram", "businesses_pages.json"))
	if err != nil {
		t.Fatalf("read businesses_pages.json: %v", err)
	}
	var fix struct {
		Body struct {
			Businesses  json.RawMessage `json:"businesses"`
			OwnedPages  json.RawMessage `json:"owned_pages"`
			ClientPages json.RawMessage `json:"client_pages"`
		} `json:"body"`
	}
	if err := json.Unmarshal(fixBytes, &fix); err != nil {
		t.Fatalf("unmarshal businesses_pages.json: %v", err)
	}

	t.Run("with-business_management-paginates-merges-dedupes-warns", func(t *testing.T) {
		var paths []string
		client := instagram.NewClient(instagram.ClientConfig{
			Doer: &http.Client{Transport: pageRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				p := strings.TrimPrefix(r.URL.Path, "/v22.0/")
				after := r.URL.Query().Get("after")
				paths = append(paths, p+"?after="+after)

				switch p {
				case "me/accounts":
					if after == "" {
						return pageJSONResponse(http.StatusOK, `{
							"data": [
								{"id": "page_me_1", "name": "Personal Page 1", "access_token": "tok_me_1", "instagram_business_account": {"id": "ig_shared_1"}}
							],
							"paging": {"cursors": {"after": "cur_me_2"}, "next": "https://graph.facebook.com/v22.0/me/accounts?after=cur_me_2"}
						}`), nil
					}
					return pageJSONResponse(http.StatusOK, `{
						"data": [
							{"id": "page_me_2", "name": "Personal Page 2", "access_token": "tok_me_2"}
						]
					}`), nil
				case "page_me_2":
					return pageJSONResponse(http.StatusOK, `{
						"id": "page_me_2",
						"instagram_business_account": {"id": "ig_me_2"}
					}`), nil
				case "me/businesses":
					if after == "" {
						return pageJSONResponse(http.StatusOK, `{
							"data": [{"id": "biz_1", "name": "Agency One"}],
							"paging": {"cursors": {"after": "cur_biz_2"}, "next": "https://graph.facebook.com/v22.0/me/businesses?after=cur_biz_2"}
						}`), nil
					}
					return pageJSONResponse(http.StatusOK, string(fix.Body.Businesses)), nil
				case "biz_1/owned_pages":
					return pageJSONResponse(http.StatusOK, `{
						"data": [
							{"id": "page_me_1", "name": "Personal Page 1", "instagram_business_account": {"id": "ig_shared_1"}},
							{"id": "page_owned_2", "name": "Owned Page 2", "access_token": "tok_owned_2", "instagram_business_account": {"id": "ig_owned_2"}}
						]
					}`), nil
				case "biz_1/client_pages":
					return pageJSONResponse(http.StatusOK, `{
						"data": [
							{"id": "page_client_notok", "name": "Client No Token", "instagram_business_account": {"id": "ig_client_notok"}}
						]
					}`), nil
				case "biz_100001/owned_pages":
					return pageJSONResponse(http.StatusOK, string(fix.Body.OwnedPages)), nil
				case "biz_100001/client_pages":
					return pageJSONResponse(http.StatusOK, string(fix.Body.ClientPages)), nil
				default:
					return pageJSONResponse(http.StatusNotFound, `{"error":{"message":"unexpected path","code":100}}`), nil
				}
			})},
			Profile: prof,
			Token:   "FAKE_USER_TOK",
			Clock:   clock.Real{},
			Policy:  &graph.RetryPolicy{AllowedMethods: []string{http.MethodGet}, MaxAttempts: 1},
		})

		res, err := client.DiscoverPageAccounts(ctx, []string{"instagram_basic", "pages_show_list", "business_management"})
		if err != nil {
			t.Fatalf("DiscoverPageAccounts: %v", err)
		}

		// Expected unique IG user IDs: ig_shared_1 (deduped), ig_me_2, ig_owned_2, ig_client_notok, 17841400000020001, 17841400000020002.
		gotIDs := make([]string, 0, len(res.Accounts))
		for _, a := range res.Accounts {
			gotIDs = append(gotIDs, a.ID)
		}
		wantIDs := []string{"ig_shared_1", "ig_me_2", "ig_owned_2", "ig_client_notok", "17841400000020001", "17841400000020002"}
		if len(gotIDs) != len(wantIDs) {
			t.Fatalf("discovered IG IDs = %v, want %v", gotIDs, wantIDs)
		}
		for i := range wantIDs {
			if gotIDs[i] != wantIDs[i] {
				t.Errorf("account[%d].ID = %q, want %q", i, gotIDs[i], wantIDs[i])
			}
		}

		// page_me_1 had a token in /me/accounts so it must NOT emit a warning;
		// page_client_notok and 109876543210102 lacked tokens so both must emit warnings.
		if len(res.Warnings) != 2 {
			t.Fatalf("len(Warnings) = %d, want 2: %+v", len(res.Warnings), res.Warnings)
		}
		if res.Warnings[0].Code != "missing_page_access_token" || res.Warnings[0].PageID != "page_client_notok" {
			t.Errorf("warning[0] = %+v, want missing_page_access_token for page_client_notok", res.Warnings[0])
		}
		if res.Warnings[1].Code != "missing_page_access_token" || res.Warnings[1].PageID != "109876543210102" {
			t.Errorf("warning[1] = %+v, want missing_page_access_token for 109876543210102", res.Warnings[1])
		}
	})

	t.Run("without-business_management-degrades-silently", func(t *testing.T) {
		var paths []string
		client := instagram.NewClient(instagram.ClientConfig{
			Doer: &http.Client{Transport: pageRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				p := strings.TrimPrefix(r.URL.Path, "/v22.0/")
				paths = append(paths, p)
				if p == "me/accounts" {
					return pageJSONResponse(http.StatusOK, `{
						"data": [{"id": "page_me_1", "name": "Personal Page 1", "access_token": "tok_me_1", "instagram_business_account": {"id": "ig_me_1"}}]
					}`), nil
				}
				t.Fatalf("unexpected call to %q when business_management is not granted", p)
				return nil, nil
			})},
			Profile: prof,
			Token:   "FAKE_USER_TOK",
			Clock:   clock.Real{},
			Policy:  &graph.RetryPolicy{AllowedMethods: []string{http.MethodGet}, MaxAttempts: 1},
		})

		res, err := client.DiscoverPageAccounts(ctx, []string{"instagram_basic", "pages_show_list"})
		if err != nil {
			t.Fatalf("DiscoverPageAccounts without business_management: %v", err)
		}
		if len(res.Accounts) != 1 || res.Accounts[0].ID != "ig_me_1" {
			t.Fatalf("accounts = %+v, want [ig_me_1]", res.Accounts)
		}
		if len(res.Warnings) != 0 {
			t.Errorf("warnings = %+v, want none", res.Warnings)
		}
		if len(paths) != 1 || paths[0] != "me/accounts" {
			t.Errorf("paths = %v, want only [me/accounts]", paths)
		}
	})
}

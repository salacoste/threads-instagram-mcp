package authserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/authserver"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

type tokenPair struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	Scope        string `json:"scope"`
}

func setupTestASWithAudit(t *testing.T) (*authserver.Server, *testkit.DB, *testkit.Clock, *obs.SecretRegistry, *audit.Log) {
	t.Helper()
	ctx := context.Background()
	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	reg := obs.NewSecretRegistry()
	auditLog := audit.NewLog(db.DB, audit.WithClock(clk), audit.WithRegistry(reg))

	if _, err := db.SQL().ExecContext(ctx, `
		INSERT INTO principals (id, kind, subject, created_at)
		VALUES ('pr_0001', 'oauth_subject', 'threads:1001', ?)
	`, testkit.T0.Format(time.RFC3339Nano)); err != nil {
		t.Fatalf("seed principal: %v", err)
	}
	if err := authserver.RegisterStaticClient(ctx, db.DB, clk, authserver.Client{
		ID:           testClientID,
		Name:         "Static Test Client",
		RedirectURIs: []string{testRedirectURI},
	}); err != nil {
		t.Fatalf("RegisterStaticClient: %v", err)
	}

	srv := authserver.New(authserver.Config{
		PublicURL: testPublicURL,
		DB:        db.DB,
		Clock:     clk,
		IDs:       testkit.SeqIDGen(),
		Auth:      &stubAuthenticator{principal: authserver.Principal{ID: "pr_0001", Subject: "threads:1001"}},
		Clients:   authserver.NewClientResolver(nil, db.DB),
		Audit:     auditLog,
		Registry:  reg,
	})
	return srv, db, clk, reg, auditLog
}

func mintInitialPair(t *testing.T, srv *authserver.Server) tokenPair {
	t.Helper()
	code := issueTestCode(t, srv)
	rec := doToken(t, srv, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"client_id":     {testClientID},
		"redirect_uri":  {testRedirectURI},
		"code_verifier": {testVerifier},
		"resource":      {testResourceURL},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("initial exchange status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var pair tokenPair
	if err := json.Unmarshal(rec.Body.Bytes(), &pair); err != nil {
		t.Fatalf("decode pair: %v", err)
	}
	return pair
}

// T-11-04-1
// FR-080 AC3
func TestRefresh_RotationIssuesNewPair(t *testing.T) {
	srv, db, clk, reg, _ := setupTestASWithAudit(t)
	pair1 := mintInitialPair(t, srv)

	rec := doToken(t, srv, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {pair1.RefreshToken},
		"client_id":     {testClientID},
		"resource":      {testResourceURL},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("refresh status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var pair2 tokenPair
	if err := json.Unmarshal(rec.Body.Bytes(), &pair2); err != nil {
		t.Fatalf("decode pair2: %v", err)
	}
	if pair2.AccessToken == "" || pair2.AccessToken == pair1.AccessToken {
		t.Fatalf("expected fresh access token, got %q", pair2.AccessToken)
	}
	if pair2.RefreshToken == "" || pair2.RefreshToken == pair1.RefreshToken {
		t.Fatalf("expected rotated refresh token, got %q", pair2.RefreshToken)
	}

	// New access token A2 works on RS.
	verifier := authserver.NewOpaqueVerifier(db.DB, clk, testResourceURL, reg)
	rs := authserver.RSMiddleware(verifier, authserver.PRMURL(testPublicURL), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+pair2.AccessToken)
	rsRec := httptest.NewRecorder()
	rs.ServeHTTP(rsRec, req)
	if rsRec.Code != http.StatusOK {
		t.Fatalf("RS with rotated access token = %d, want 200", rsRec.Code)
	}
}

// T-11-04-2
// FR-080 AC3
func TestRefresh_ReuseRevokesFamily(t *testing.T) {
	srv, db, clk, reg, _ := setupTestASWithAudit(t)
	pair1 := mintInitialPair(t, srv)

	// Legitimate rotation R1 -> A2/R2.
	rec1 := doToken(t, srv, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {pair1.RefreshToken},
		"client_id":     {testClientID},
	})
	if rec1.Code != http.StatusOK {
		t.Fatalf("first refresh status = %d", rec1.Code)
	}
	var pair2 tokenPair
	_ = json.Unmarshal(rec1.Body.Bytes(), &pair2)

	// Verify rotated_at was recorded alongside used_at on R1 (STORY-30-04).
	var rotatedCount int
	if err := db.SQL().QueryRowContext(context.Background(), `
		SELECT COUNT(*) FROM oauth_tokens WHERE kind = 'refresh' AND rotated_at != '' AND used_at != ''
	`).Scan(&rotatedCount); err != nil {
		t.Fatalf("query rotated_at: %v", err)
	}
	if rotatedCount != 1 {
		t.Fatalf("rotated_at count = %d, want 1", rotatedCount)
	}

	// Reuse R1 -> 400 invalid_grant + revokes entire family (A1, R1, A2, R2).
	recReuse := doToken(t, srv, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {pair1.RefreshToken},
		"client_id":     {testClientID},
	})
	if recReuse.Code != http.StatusBadRequest {
		t.Fatalf("reused refresh status = %d, want 400", recReuse.Code)
	}
	var errBody map[string]string
	_ = json.Unmarshal(recReuse.Body.Bytes(), &errBody)
	if errBody["error"] != "invalid_grant" {
		t.Errorf("error = %q, want invalid_grant", errBody["error"])
	}

	// A2 must now get 401 on RS.
	verifier := authserver.NewOpaqueVerifier(db.DB, clk, testResourceURL, reg)
	rs := authserver.RSMiddleware(verifier, authserver.PRMURL(testPublicURL), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+pair2.AccessToken)
	rsRec := httptest.NewRecorder()
	rs.ServeHTTP(rsRec, req)
	if rsRec.Code != http.StatusUnauthorized {
		t.Fatalf("RS with A2 after family revocation = %d, want 401", rsRec.Code)
	}

	// R2 must now get 400 invalid_grant.
	recR2 := doToken(t, srv, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {pair2.RefreshToken},
		"client_id":     {testClientID},
	})
	if recR2.Code != http.StatusBadRequest {
		t.Fatalf("R2 after family revocation = %d, want 400", recR2.Code)
	}

	// Verify ALL tokens in the family are revoked with revoked_reason = 'refresh_replay'.
	var unrevokedCount, replayReasonCount int
	if err := db.SQL().QueryRowContext(context.Background(), `
		SELECT COUNT(*) FROM oauth_tokens WHERE revoked_at = ''
	`).Scan(&unrevokedCount); err != nil {
		t.Fatalf("query unrevoked tokens: %v", err)
	}
	if unrevokedCount != 0 {
		t.Fatalf("unrevoked tokens in family = %d, want 0", unrevokedCount)
	}
	if err := db.SQL().QueryRowContext(context.Background(), `
		SELECT COUNT(*) FROM oauth_tokens WHERE revoked_reason = 'refresh_replay'
	`).Scan(&replayReasonCount); err != nil {
		t.Fatalf("query revoked_reason: %v", err)
	}
	if replayReasonCount < 4 {
		t.Fatalf("revoked_reason='refresh_replay' count = %d, want >= 4", replayReasonCount)
	}

	// Verify audit row oauth_refresh_replay exists, hash chain is intact, and contains NO token strings (STORY-30-04).
	var action, principalID, detailJSON string
	err := db.SQL().QueryRowContext(context.Background(), `
		SELECT action, principal_id, detail_json
		FROM audit_log
		WHERE action = 'oauth_refresh_replay'
		LIMIT 1
	`).Scan(&action, &principalID, &detailJSON)
	if err != nil {
		t.Fatalf("query oauth_refresh_replay audit row: %v", err)
	}
	if _, firstBad, vErr := audit.Verify(context.Background(), db.DB); vErr != nil || firstBad != 0 {
		t.Fatalf("audit.Verify failed: err=%v firstBad=%d", vErr, firstBad)
	}
	if principalID != "pr_0001" {
		t.Errorf("audit principal_id = %q, want pr_0001", principalID)
	}
	if !strings.Contains(detailJSON, "family_id") {
		t.Errorf("audit detail_json = %q, want family_id", detailJSON)
	}
	for _, secret := range []string{pair1.AccessToken, pair1.RefreshToken, pair2.AccessToken, pair2.RefreshToken} {
		if strings.Contains(detailJSON, secret) {
			t.Errorf("audit detail_json leaked secret token: %s", detailJSON)
		}
	}
}

// T-11-04-3
// FR-080 AC3
func TestRefresh_ConcurrentReuseExactlyOneWins(t *testing.T) {
	srv, db, clk, reg, _ := setupTestASWithAudit(t)
	verifier := authserver.NewOpaqueVerifier(db.DB, clk, testResourceURL, reg)

	const iterations = 25
	for iter := 0; iter < iterations; iter++ {
		pair1 := mintInitialPair(t, srv)

		var (
			wg       sync.WaitGroup
			startCh  = make(chan struct{})
			statuses [2]int
			winners  [2]tokenPair
		)
		for g := 0; g < 2; g++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-startCh
				rec := doToken(t, srv, url.Values{
					"grant_type":    {"refresh_token"},
					"refresh_token": {pair1.RefreshToken},
					"client_id":     {testClientID},
				})
				statuses[idx] = rec.Code
				if rec.Code == http.StatusOK {
					_ = json.Unmarshal(rec.Body.Bytes(), &winners[idx])
				}
			}(g)
		}
		close(startCh)
		wg.Wait()

		okCount := 0
		var wonPair tokenPair
		for i, st := range statuses {
			if st == http.StatusOK {
				okCount++
				wonPair = winners[i]
			}
		}
		if okCount != 1 {
			t.Fatalf("iter %d: statuses = %v, want exactly one 200 and one 400", iter, statuses)
		}

		// The loser's reuse detection must have revoked the entire family, including the winner's new tokens.
		if _, _, err := verifier.Verify(context.Background(), wonPair.AccessToken); err == nil {
			t.Fatalf("iter %d: winner access token is still valid after concurrent reuse", iter)
		}
		recWinnerR := doToken(t, srv, url.Values{
			"grant_type":    {"refresh_token"},
			"refresh_token": {wonPair.RefreshToken},
			"client_id":     {testClientID},
		})
		if recWinnerR.Code != http.StatusBadRequest {
			t.Fatalf("iter %d: winner refresh token status = %d, want 400 after family revocation", iter, recWinnerR.Code)
		}
	}
}

// T-11-04-4
// FR-080 AC3
func TestRefresh_Rejections(t *testing.T) {
	t.Run("other_client_no_revocation", func(t *testing.T) {
		srv, _, _, _, _ := setupTestASWithAudit(t)
		pair := mintInitialPair(t, srv)

		recWrong := doToken(t, srv, url.Values{
			"grant_type":    {"refresh_token"},
			"refresh_token": {pair.RefreshToken},
			"client_id":     {"other_client"},
		})
		if recWrong.Code != http.StatusBadRequest {
			t.Fatalf("other client status = %d, want 400", recWrong.Code)
		}

		// Right client can still use the refresh token (AC4: no revocation on client_id mismatch).
		recRight := doToken(t, srv, url.Values{
			"grant_type":    {"refresh_token"},
			"refresh_token": {pair.RefreshToken},
			"client_id":     {testClientID},
		})
		if recRight.Code != http.StatusOK {
			t.Fatalf("right client after mismatch status = %d, want 200 (body: %s)", recRight.Code, recRight.Body.String())
		}
	})

	t.Run("expired_family_30d_plus_1s", func(t *testing.T) {
		srv, _, clk, _, _ := setupTestASWithAudit(t)
		pair := mintInitialPair(t, srv)

		clk.Advance(30*24*time.Hour + time.Second)
		rec := doToken(t, srv, url.Values{
			"grant_type":    {"refresh_token"},
			"refresh_token": {pair.RefreshToken},
			"client_id":     {testClientID},
		})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expired refresh status = %d, want 400", rec.Code)
		}
		var errBody map[string]string
		_ = json.Unmarshal(rec.Body.Bytes(), &errBody)
		if errBody["error"] != "invalid_grant" {
			t.Errorf("error = %q, want invalid_grant", errBody["error"])
		}
	})

	t.Run("resource_mismatch", func(t *testing.T) {
		srv, _, _, _, _ := setupTestASWithAudit(t)
		pair := mintInitialPair(t, srv)

		rec := doToken(t, srv, url.Values{
			"grant_type":    {"refresh_token"},
			"refresh_token": {pair.RefreshToken},
			"client_id":     {testClientID},
			"resource":      {"https://other.example/mcp"},
		})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("resource mismatch status = %d, want 400", rec.Code)
		}
		var errBody map[string]string
		_ = json.Unmarshal(rec.Body.Bytes(), &errBody)
		if errBody["error"] != "invalid_target" {
			t.Errorf("error = %q, want invalid_target", errBody["error"])
		}
	})
}

// T-30-04-1: Replay detection when rotated_at is set (even if used_at is empty).
func TestRefresh_RotatedAtReplayRevokesFamilyAndWritesAudit(t *testing.T) {
	srv, db, _, _, _ := setupTestASWithAudit(t)
	pair := mintInitialPair(t, srv)

	// Simulate rotated_at already recorded on the refresh token.
	if _, err := db.SQL().ExecContext(context.Background(), `
		UPDATE oauth_tokens SET rotated_at = ? WHERE kind = 'refresh'
	`, testkit.T0.Format(time.RFC3339Nano)); err != nil {
		t.Fatalf("seed rotated_at: %v", err)
	}

	rec := doToken(t, srv, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {pair.RefreshToken},
		"client_id":     {testClientID},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("replay status = %d, want 400", rec.Code)
	}
	var errBody map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &errBody)
	if errBody["error"] != "invalid_grant" {
		t.Fatalf("error = %q, want invalid_grant", errBody["error"])
	}

	var revokedWithReason int
	if err := db.SQL().QueryRowContext(context.Background(), `
		SELECT COUNT(*) FROM oauth_tokens WHERE revoked_at != '' AND revoked_reason = 'refresh_replay'
	`).Scan(&revokedWithReason); err != nil {
		t.Fatalf("query revoked_reason: %v", err)
	}
	if revokedWithReason != 2 {
		t.Fatalf("revoked_with_reason = %d, want 2 (access + refresh)", revokedWithReason)
	}

	var auditCount int
	if err := db.SQL().QueryRowContext(context.Background(), `
		SELECT COUNT(*) FROM audit_log WHERE action = 'oauth_refresh_replay'
	`).Scan(&auditCount); err != nil {
		t.Fatalf("query audit_log: %v", err)
	}
	if auditCount != 1 {
		t.Fatalf("oauth_refresh_replay audit rows = %d, want 1", auditCount)
	}
}

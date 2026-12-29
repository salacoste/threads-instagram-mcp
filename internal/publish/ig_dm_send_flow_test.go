package publish_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram/dmwindow"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/publish"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

type igDMEnvOpts struct {
	seed              string
	humanAgentEnabled bool
}

func newIGDMTestEnv(t testing.TB, opts igDMEnvOpts) *igTestEnv {
	t.Helper()
	clk := clock.Real{}
	db := testkit.NewDB(t, store.WithClock(clk)).DB
	mf := metafake.New(t)
	seed := opts.seed
	if seed == "" {
		seed = "ig-dm-user-wrote-1h-ago"
	}
	mf.Seed(seed)

	igDoer := &http.Client{Transport: mf.RoundTripper()}
	idg := testkit.SeqIDGen()
	key := make([]byte, secrets.KEKSize)
	for i := range key {
		key[i] = 0x6C
	}
	kek := secrets.StaticKEK("", key)
	env := secrets.NewEnvelope(kek)
	secReg := obs.NewSecretRegistry()
	tokenStore := accounts.NewTokenStore(db, env, clk, secReg)
	acctReg := accounts.NewRegistry(db, tokenStore, clk, idg, accounts.WithIGDoer(igDoer))

	ctx := context.Background()
	now := clk.Now().UTC()
	acct, err := acctReg.UpsertAccount(ctx, accounts.UpsertAccountParams{
		PrincipalID:    testPrincipal,
		Platform:       accounts.PlatformInstagram,
		MetaUserID:     metafake.IGBusinessAccountID,
		Handle:         metafake.IGUnifiedUsername,
		AuthProfile:    string(domain.AuthUnified),
		Status:         accounts.StatusActive,
		GrantExpiresAt: now.Add(365 * 24 * time.Hour),
	})
	if err != nil {
		t.Fatalf("UpsertAccount(igb_1): %v", err)
	}
	if err := tokenStore.Put(ctx, accounts.Token{
		AccountID:   acct.ID,
		Kind:        accounts.TokenKindLongLived,
		Value:       metafake.IGUnifiedToken,
		ExpiresAt:   now.Add(365 * 24 * time.Hour),
		RefreshedAt: now,
		Scopes: []string{
			"instagram_basic",
			"instagram_content_publish",
			"instagram_manage_comments",
			"instagram_manage_insights",
			"instagram_manage_messages",
		},
		Source: accounts.TokenSourceImported,
	}); err != nil {
		t.Fatalf("TokenStore.Put(igb_1): %v", err)
	}

	codes := confirm.NewCodes(db, clk, key, secReg)
	ledger := quota.NewLedger(db, clk, idg, quota.DefaultLimits)
	guard := quota.NewGuard(db, ledger, igLimitSource{reg: acctReg}, clk, quota.GuardConfig{})
	notifier := &testkit.RecordingNotifier{}
	opsSvc := ops.New(db, clk, idg, nil, ops.WithCodes(codes), ops.WithNotifier(notifier))

	igFactory := func(callCtx context.Context, accountID string) (instagram.Client, error) {
		client, _, igErr := acctReg.IGClient(callCtx, domain.AccountID(accountID))
		return client, igErr
	}
	exec := publish.NewExecutor(publish.ExecutorDeps{
		DB:                    db,
		Accounts:              acctReg,
		Quota:                 ledger,
		Guard:                 guard,
		Clock:                 clk,
		Notifier:              notifier,
		IGClientFactory:       igFactory,
		IGDMHumanAgentEnabled: opts.humanAgentEnabled,
	})
	rec := publish.NewReconciler(publish.ReconcilerDeps{
		DB:              db,
		Accounts:        acctReg,
		Quota:           ledger,
		Guard:           guard,
		Clock:           clk,
		Notifier:        notifier,
		IGClientFactory: igFactory,
	})

	return &igTestEnv{
		t:        t,
		db:       db,
		clk:      clk,
		mf:       mf,
		idg:      idg,
		tokens:   tokenStore,
		accounts: acctReg,
		acct:     acct,
		codes:    codes,
		ledger:   ledger,
		guard:    guard,
		opsSvc:   opsSvc,
		notifier: notifier,
		exec:     exec,
		rec:      rec,
	}
}

func countIGDMSendCalls(mf *metafake.Fake) int {
	n := 0
	for _, c := range mf.Inspect().Calls() {
		if c.Endpoint == metafake.EndpointIGDMSend {
			n++
		}
	}
	return n
}

// T-20-05-2
// FR-123 AC2
// NFR-COMP-4
func TestFlow_IGDMSend_WindowBoundaries(t *testing.T) {
	t.Run("23h59m-allowed", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newIGDMTestEnv(t, igDMEnvOpts{seed: "ig-dm-user-wrote-1h-ago"})
			// Seed user wrote 1h ago -> advancing 22h59m puts us at T0+23h59m.
			time.Sleep(22*time.Hour + 59*time.Minute)

			_, approval := prepareAndApproveIGIntent(t, e, domain.IGDMSend{
				AccountID:      domain.AccountID(e.acct.ID),
				ThreadID:       metafake.IGDMConversationID,
				RecipientIGSID: metafake.IGDMUserID,
				Text:           "Reply at 23h59m",
			})

			op, err := e.exec.Execute(context.Background(), approval)
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if op.Phase != domain.PUBLISHED {
				t.Fatalf("phase = %s, want PUBLISHED (err=%s)", op.Phase, op.ErrorJSON)
			}
			if countIGDMSendCalls(e.mf) != 1 {
				t.Errorf("ig_dm_send calls = %d, want 1", countIGDMSendCalls(e.mf))
			}
		})
	})

	t.Run("24h01m-denied", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newIGDMTestEnv(t, igDMEnvOpts{seed: "ig-dm-user-wrote-1h-ago"})
			// Seed user wrote 1h ago -> advancing 23h01m puts us at T0+24h01m.
			time.Sleep(23*time.Hour + 1*time.Minute)

			ctx := context.Background()
			client, _, err := e.accounts.IGClient(ctx, domain.AccountID(e.acct.ID))
			if err != nil {
				t.Fatalf("IGClient: %v", err)
			}
			conv, err := client.GetConversation(ctx, metafake.IGDMConversationID, 50)
			if err != nil {
				t.Fatalf("GetConversation: %v", err)
			}
			var lastUser time.Time
			for _, m := range conv.Messages {
				if m.FromID != metafake.IGBusinessAccountID && m.At.After(lastUser) {
					lastUser = m.At
				}
			}
			w := dmwindow.Evaluate(lastUser, e.clk.Now())
			dec, decErr := tools.DecideIGDMSend(w, false, false, "Too late")
			if dec.Allowed || decErr == nil {
				t.Fatalf("expected policy_violation at 24h01m, got dec=%+v err=%v", dec, decErr)
			}
			de, ok := errs.As(decErr)
			if !ok || de.Code != errs.CodePolicyViolation || de.Details["reason"] != "outside_24h_window" {
				t.Fatalf("err = %v, want policy_violation/outside_24h_window", decErr)
			}
			if countIGDMSendCalls(e.mf) != 0 {
				t.Errorf("ig_dm_send calls = %d, want 0", countIGDMSendCalls(e.mf))
			}
		})
	})

	t.Run("human-agent-6d23h-allowed", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newIGDMTestEnv(t, igDMEnvOpts{
				seed:              "ig-dm-user-wrote-6d-ago",
				humanAgentEnabled: true,
			})
			// Seed user wrote 6d ago -> advancing 23h puts us at T0+6d23h.
			time.Sleep(23 * time.Hour)

			_, approval := prepareAndApproveIGIntent(t, e, domain.IGDMSend{
				AccountID:      domain.AccountID(e.acct.ID),
				ThreadID:       metafake.IGDMConversationID,
				RecipientIGSID: metafake.IGDMUserID,
				Text:           "Human agent follow-up at 6d23h",
				HumanAgent:     true,
			})

			op, err := e.exec.Execute(context.Background(), approval)
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if op.Phase != domain.PUBLISHED {
				t.Fatalf("phase = %s, want PUBLISHED (err=%s)", op.Phase, op.ErrorJSON)
			}

			var sent []metafake.IGMessage
			for _, m := range e.mf.Inspect().IGMessages(metafake.IGBusinessAccountID, metafake.IGDMConversationID) {
				if m.Echo {
					sent = append(sent, m)
				}
			}
			if len(sent) != 1 || sent[0].Tag != "HUMAN_AGENT" {
				t.Fatalf("sent outbound messages = %+v, want 1 with Tag=HUMAN_AGENT", sent)
			}
		})
	})

	t.Run("human-agent-7d01m-denied", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newIGDMTestEnv(t, igDMEnvOpts{
				seed:              "ig-dm-user-wrote-6d-ago",
				humanAgentEnabled: true,
			})
			// Seed user wrote 6d ago -> advancing 24h01m puts us at T0+7d01m.
			time.Sleep(24*time.Hour + 1*time.Minute)

			_, approval := prepareAndApproveIGIntent(t, e, domain.IGDMSend{
				AccountID:      domain.AccountID(e.acct.ID),
				ThreadID:       metafake.IGDMConversationID,
				RecipientIGSID: metafake.IGDMUserID,
				Text:           "Too late for human agent",
				HumanAgent:     true,
			})

			op, err := e.exec.Execute(context.Background(), approval)
			if err == nil {
				t.Fatalf("expected error at 7d01m, got nil (phase=%s)", op.Phase)
			}
			de, ok := errs.As(err)
			if !ok || de.Code != errs.CodePolicyViolation || de.Details["reason"] != "outside_human_agent_window" {
				t.Fatalf("err = %v, want policy_violation/outside_human_agent_window", err)
			}
			if op.Phase != domain.FAILED {
				t.Errorf("phase = %s, want FAILED", op.Phase)
			}
			if countIGDMSendCalls(e.mf) != 0 {
				t.Errorf("ig_dm_send calls = %d, want 0", countIGDMSendCalls(e.mf))
			}
		})
	})
}

// T-20-05-3
// FR-123 AC2
// NFR-COMP-4
func TestFlow_IGDMSend_WindowClosesBeforeExecute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newIGDMTestEnv(t, igDMEnvOpts{seed: "ig-dm-user-wrote-1h-ago"})

		// Move to T0+23h50m (standard window still open for 10m).
		time.Sleep(22*time.Hour + 50*time.Minute)

		_, approval := prepareAndApproveIGIntent(t, e, domain.IGDMSend{
			AccountID:      domain.AccountID(e.acct.ID),
			ThreadID:       metafake.IGDMConversationID,
			RecipientIGSID: metafake.IGDMUserID,
			Text:           "Prepared at 23h50m",
		})

		// Approval arrives 15m later (T0+24h05m -> window has closed!).
		time.Sleep(15 * time.Minute)

		op, err := e.exec.Execute(context.Background(), approval)
		if err == nil {
			t.Fatalf("expected policy_violation when window closed during approval, got nil (phase=%s)", op.Phase)
		}
		de, ok := errs.As(err)
		if !ok || de.Code != errs.CodePolicyViolation {
			t.Fatalf("err = %v, want errs.CodePolicyViolation", err)
		}
		if op.Phase != domain.FAILED {
			t.Errorf("phase = %s, want FAILED", op.Phase)
		}
		if gotCalls := countIGDMSendCalls(e.mf); gotCalls != 0 {
			t.Errorf("ig_dm_send calls = %d, want 0", gotCalls)
		}
	})
}

// T-20-05-4
// FR-123 AC2
// NFR-COMP-4
func TestFlow_IGDMSend_RateTwoPerSecond(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newIGDMTestEnv(t, igDMEnvOpts{seed: "ig-dm-user-wrote-1h-ago"})

		approvals := make([]confirm.Approval, 5)
		for i := 0; i < 5; i++ {
			_, approvals[i] = prepareAndApproveIGIntent(t, e, domain.IGDMSend{
				AccountID:      domain.AccountID(e.acct.ID),
				ThreadID:       metafake.IGDMConversationID,
				RecipientIGSID: metafake.IGDMUserID,
				Text:           "Burst message " + string(rune('1'+i)),
			})
		}

		for i, ap := range approvals {
			op, err := e.exec.Execute(context.Background(), ap)
			if err != nil {
				t.Fatalf("Execute #%d failed: %v", i+1, err)
			}
			if op.Phase != domain.PUBLISHED {
				t.Fatalf("Execute #%d phase = %s, want PUBLISHED", i+1, op.Phase)
			}
		}

		var sendTimes []time.Time
		for _, c := range e.mf.Inspect().Calls() {
			if c.Endpoint != metafake.EndpointIGDMSend {
				continue
			}
			if c.Outcome != "ok" {
				t.Errorf("ig_dm_send outcome = %q, want ok (rate limit error must never be returned)", c.Outcome)
			}
			sendTimes = append(sendTimes, c.At)
		}
		if len(sendTimes) != 5 {
			t.Fatalf("ig_dm_send calls = %d, want 5", len(sendTimes))
		}

		// No 1-second sliding window may contain more than 2 sends.
		for i := range sendTimes {
			inWindow := 0
			for j := i; j < len(sendTimes); j++ {
				if sendTimes[j].Sub(sendTimes[i]) < time.Second {
					inWindow++
				}
			}
			if inWindow > 2 {
				t.Errorf("found %d sends in 1s window starting at call %d (%v); times=%v", inWindow, i, sendTimes[i], sendTimes)
			}
		}
	})
}

// T-20-05-5
// FR-123 AC2
// NFR-COMP-4
// NFR-SAFE-2
func TestFlow_IGDMSend_DropAfterCommit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newIGDMTestEnv(t, igDMEnvOpts{seed: "ig-dm-user-wrote-1h-ago"})
		e.mf.Faults().Add(metafake.Fault{
			Kind:     metafake.DropAfterCommit,
			Endpoint: metafake.EndpointIGDMSend,
			Times:    1,
		})

		const msgText = "Yes, we ship to Berlin."
		_, approval := prepareAndApproveIGIntent(t, e, domain.IGDMSend{
			AccountID:      domain.AccountID(e.acct.ID),
			ThreadID:       metafake.IGDMConversationID,
			RecipientIGSID: metafake.IGDMUserID,
			Text:           msgText,
		})

		op, err := e.exec.Execute(context.Background(), approval)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if op.Phase != domain.OUTCOME_UNKNOWN {
			t.Fatalf("phase after DropAfterCommit = %s, want OUTCOME_UNKNOWN", op.Phase)
		}

		reconciled, err := e.rec.ReconcileOne(context.Background(), op.ID)
		if err != nil {
			t.Fatalf("ReconcileOne: %v", err)
		}
		if reconciled.Phase != domain.PUBLISHED {
			t.Fatalf("reconciled phase = %s, want PUBLISHED", reconciled.Phase)
		}
		if reconciled.MediaID == "" {
			t.Errorf("reconciled MediaID (message_id) is empty")
		}

		// Assert exactly one outbound message in metafake and exactly one send call.
		var outbound []metafake.IGMessage
		for _, m := range e.mf.Inspect().IGMessages(metafake.IGBusinessAccountID, metafake.IGDMConversationID) {
			if m.Echo && m.Text == msgText {
				outbound = append(outbound, m)
			}
		}
		if len(outbound) != 1 {
			t.Fatalf("outbound matching messages = %d, want 1", len(outbound))
		}
		if outbound[0].ID != reconciled.MediaID {
			t.Errorf("reconciled message_id = %q, want %q", reconciled.MediaID, outbound[0].ID)
		}
		if gotCalls := countIGDMSendCalls(e.mf); gotCalls != 1 {
			t.Errorf("ig_dm_send calls = %d, want 1 (no blind retry)", gotCalls)
		}
	})
}

// T-20-05-6
// FR-123 AC2
// NFR-COMP-4
func TestFlow_IGDMSend_MetaWindowErrorNoRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newIGDMTestEnv(t, igDMEnvOpts{seed: "ig-dm-user-wrote-1h-ago"})

		_, approval := prepareAndApproveIGIntent(t, e, domain.IGDMSend{
			AccountID:      domain.AccountID(e.acct.ID),
			ThreadID:       metafake.IGDMConversationID,
			RecipientIGSID: metafake.IGDMUserID,
			Text:           "Race with Meta clock",
		})

		// Advance only metafake's clock past the 24h boundary to simulate a clock race
		// where the local window check passes but Meta returns error_dm_outside_window.json.
		e.mf.Clock().Advance(23*time.Hour + 5*time.Minute)

		op, err := e.exec.Execute(context.Background(), approval)
		if err == nil {
			t.Fatalf("expected policy_violation error from Meta, got nil (phase=%s)", op.Phase)
		}
		de, ok := errs.As(err)
		if !ok || de.Code != errs.CodePolicyViolation {
			t.Fatalf("err = %v, want errs.CodePolicyViolation", err)
		}
		if de.Retryable {
			t.Errorf("retryable = true, want false")
		}
		if op.Phase != domain.FAILED {
			t.Errorf("phase = %s, want FAILED", op.Phase)
		}
		if gotCalls := countIGDMSendCalls(e.mf); gotCalls != 1 {
			t.Errorf("ig_dm_send calls = %d, want 1 (no retry)", gotCalls)
		}
	})
}

// STORY-30-01: SSRF guard on media_attachment.url
func TestValidateIGDMMediaURL_SSRFBlocked(t *testing.T) {
	ctx := context.Background()
	blocked := []struct {
		name string
		url  string
	}{
		{"http-loopback", "http://127.0.0.1/secret.png"},
		{"https-loopback", "https://127.0.0.1/secret.png"},
		{"aws-metadata", "https://169.254.169.254/latest/meta-data/"},
		{"rfc1918-10", "https://10.0.0.1/internal.jpg"},
		{"localhost", "https://localhost/media.mp4"},
		{"sub-localhost", "https://api.localhost/media.mp4"},
	}

	for _, tc := range blocked {
		t.Run(tc.name, func(t *testing.T) {
			err := publish.ValidateIGDMMediaURL(ctx, tc.url)
			if err == nil {
				t.Fatalf("expected SSRF block for %q, got nil", tc.url)
			}
			de, ok := errs.As(err)
			if !ok || (de.Code != errs.CodePolicyViolation && de.Code != errs.CodeInvalidArgument) {
				t.Fatalf("err = %v, want policy_violation or invalid_argument", err)
			}
		})
	}

	t.Run("public-https-ip-allowed", func(t *testing.T) {
		if err := publish.ValidateIGDMMediaURL(ctx, "https://93.184.216.34/photo.jpg"); err != nil {
			t.Fatalf("expected public IP URL to pass, got %v", err)
		}
	})
}

type richDMInterceptTransport struct {
	base    http.RoundTripper
	onCall  func(r *http.Request, body []byte) (*http.Response, bool)
}

func (tr *richDMInterceptTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
		r.Body = io.NopCloser(strings.NewReader(string(body)))
	}
	if tr.onCall != nil {
		if resp, handled := tr.onCall(r, body); handled {
			return resp, nil
		}
	}
	return tr.base.RoundTrip(r)
}

// STORY-30-01: ExecuteIGDMRichSend SSRF block, rich payload, and ExecuteIGDMSetProfile.
func TestFlow_IGDMRichSend_AndSetProfile(t *testing.T) {
	t.Run("ssrf-blocked-before-send-zero-meta-calls", func(t *testing.T) {
		e := newIGDMTestEnv(t, igDMEnvOpts{seed: "ig-dm-user-wrote-1h-ago"})

		for _, badURL := range []string{
			"http://127.0.0.1/img.jpg",
			"https://169.254.169.254/latest/meta-data/",
			"https://10.0.0.5/private.png",
		} {
			_, approval := prepareAndApproveIGIntent(t, e, domain.IGDMRichSendIntent{
				AccountID:      domain.AccountID(e.acct.ID),
				ThreadID:       metafake.IGDMConversationID,
				RecipientIGSID: metafake.IGDMUserID,
				MediaAttachment: &domain.IGDMMediaAttachment{
					Type: "image",
					URL:  badURL,
				},
			})

			op, err := e.exec.ExecuteIGDMRichSend(context.Background(), approval)
			if err == nil {
				t.Fatalf("expected SSRF error for %q, got nil", badURL)
			}
			de, ok := errs.As(err)
			if !ok || de.Code != errs.CodePolicyViolation {
				t.Fatalf("err for %q = %v, want policy_violation", badURL, err)
			}
			if op.Phase != domain.FAILED {
				t.Errorf("phase for %q = %s, want FAILED", badURL, op.Phase)
			}
		}

		if gotCalls := countIGDMSendCalls(e.mf); gotCalls != 0 {
			t.Errorf("ig_dm_send calls = %d, want 0", gotCalls)
		}
	})

	t.Run("rich-send-quick-replies-and-media-attachment-published", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newIGDMTestEnv(t, igDMEnvOpts{seed: "ig-dm-user-wrote-1h-ago"})

			var capturedBody map[string]any
			sendCalls := 0
			intercept := &richDMInterceptTransport{
				base: e.mf.RoundTripper(),
				onCall: func(r *http.Request, body []byte) (*http.Response, bool) {
					if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/messages") {
						sendCalls++
						_ = json.Unmarshal(body, &capturedBody)
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(`{"recipient_id":"igsid_1","message_id":"mid_rich_ok"}`)),
						}, true
					}
					return nil, false
				},
			}
			prof, _ := instagram.ProfileFor(domain.AuthUnified)
			e.exec.WithInstagramClientFactory(func(_ context.Context, _ string) (instagram.Client, error) {
				return instagram.NewClient(instagram.ClientConfig{
					Doer:     &http.Client{Transport: intercept},
					Profile:  prof,
					Token:    metafake.IGUnifiedToken,
					IGUserID: metafake.IGBusinessAccountID,
				}), nil
			})

			_, approval := prepareAndApproveIGIntent(t, e, domain.IGDMRichSendIntent{
				AccountID:      domain.AccountID(e.acct.ID),
				ThreadID:       metafake.IGDMConversationID,
				RecipientIGSID: metafake.IGDMUserID,
				Text:           "Pick one",
				ReplyToMID:     "mid_prev_1",
				QuickReplies: []domain.IGDMQuickReply{
					{Title: "Option A", Payload: "OPT_A"},
				},
				MediaAttachment: &domain.IGDMMediaAttachment{
					Type: "image",
					URL:  "https://93.184.216.34/pic.jpg",
				},
			})

			op, err := e.exec.ExecuteIGDMRichSend(context.Background(), approval)
			if err != nil {
				t.Fatalf("ExecuteIGDMRichSend: %v", err)
			}
			if op.Phase != domain.PUBLISHED || op.MediaID != "mid_rich_ok" {
				t.Fatalf("op = phase:%s media_id:%s, want PUBLISHED / mid_rich_ok", op.Phase, op.MediaID)
			}
			if sendCalls != 1 {
				t.Fatalf("sendCalls = %d, want 1", sendCalls)
			}
			msg, _ := capturedBody["message"].(map[string]any)
			if msg["text"] != "Pick one" {
				t.Errorf("message.text = %v, want Pick one", msg["text"])
			}
			if _, ok := msg["quick_replies"]; !ok {
				t.Errorf("missing quick_replies in body: %+v", capturedBody)
			}
			if _, ok := msg["attachment"]; !ok {
				t.Errorf("missing attachment in body: %+v", capturedBody)
			}
		})
	})

	t.Run("rich-send-reaction-without-text-published", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newIGDMTestEnv(t, igDMEnvOpts{seed: "ig-dm-user-wrote-1h-ago"})

			var capturedBody map[string]any
			intercept := &richDMInterceptTransport{
				base: e.mf.RoundTripper(),
				onCall: func(r *http.Request, body []byte) (*http.Response, bool) {
					if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/messages") {
						_ = json.Unmarshal(body, &capturedBody)
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(`{"recipient_id":"igsid_1"}`)),
						}, true
					}
					return nil, false
				},
			}
			prof, _ := instagram.ProfileFor(domain.AuthUnified)
			e.exec.WithInstagramClientFactory(func(_ context.Context, _ string) (instagram.Client, error) {
				return instagram.NewClient(instagram.ClientConfig{
					Doer:     &http.Client{Transport: intercept},
					Profile:  prof,
					Token:    metafake.IGUnifiedToken,
					IGUserID: metafake.IGBusinessAccountID,
				}), nil
			})

			_, approval := prepareAndApproveIGIntent(t, e, domain.IGDMRichSendIntent{
				AccountID:      domain.AccountID(e.acct.ID),
				ThreadID:       metafake.IGDMConversationID,
				RecipientIGSID: metafake.IGDMUserID,
				Reaction: &domain.IGDMReaction{
					Action: "react",
					MID:    "mid_target_1",
					Emoji:  "❤️",
				},
			})

			op, err := e.exec.ExecuteIGDMRichSend(context.Background(), approval)
			if err != nil {
				t.Fatalf("ExecuteIGDMRichSend(reaction): %v", err)
			}
			if op.Phase != domain.PUBLISHED {
				t.Fatalf("phase = %s, want PUBLISHED", op.Phase)
			}
			if capturedBody["sender_action"] != "react" {
				t.Errorf("sender_action = %v, want react", capturedBody["sender_action"])
			}
		})
	})

	t.Run("set-profile-post-and-delete-published", func(t *testing.T) {
		e := newIGDMTestEnv(t, igDMEnvOpts{seed: "ig-dm-user-wrote-1h-ago"})

		var postCalls, deleteCalls int
		intercept := &richDMInterceptTransport{
			base: e.mf.RoundTripper(),
			onCall: func(r *http.Request, _ []byte) (*http.Response, bool) {
				if strings.HasSuffix(r.URL.Path, "/messenger_profile") {
					switch r.Method {
					case http.MethodPost:
						postCalls++
					case http.MethodDelete:
						deleteCalls++
					}
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"result":"success"}`)),
					}, true
				}
				return nil, false
			},
		}
		prof, _ := instagram.ProfileFor(domain.AuthUnified)
		e.exec.WithInstagramClientFactory(func(_ context.Context, _ string) (instagram.Client, error) {
			return instagram.NewClient(instagram.ClientConfig{
				Doer:     &http.Client{Transport: intercept},
				Profile:  prof,
				Token:    metafake.IGUnifiedToken,
				IGUserID: metafake.IGBusinessAccountID,
			}), nil
		})

		_, approval := prepareAndApproveIGIntent(t, e, domain.IGDMSetProfileIntent{
			AccountID: domain.AccountID(e.acct.ID),
			IceBreakers: []domain.IGDMIceBreaker{
				{Question: "Hours?", Payload: "HOURS"},
			},
			PersistentMenu: []domain.IGDMPersistentMenuItem{
				{Type: "web_url", Title: "Website", URL: "https://example.com"},
			},
			Clear: []string{"ice_breakers"},
		})

		op, err := e.exec.ExecuteIGDMSetProfile(context.Background(), approval)
		if err != nil {
			t.Fatalf("ExecuteIGDMSetProfile: %v", err)
		}
		if op.Phase != domain.PUBLISHED {
			t.Fatalf("phase = %s, want PUBLISHED (err=%s)", op.Phase, op.ErrorJSON)
		}
		if postCalls != 1 || deleteCalls != 1 {
			t.Errorf("messenger_profile calls: post=%d delete=%d, want 1 and 1", postCalls, deleteCalls)
		}
	})
}

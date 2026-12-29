package publish_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/publish"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

type igTestEnv struct {
	t        testing.TB
	db       *store.DB
	clk      clock.Clock
	mf       *metafake.Fake
	idg      *testkit.IDGen
	tokens   *accounts.TokenStore
	accounts *accounts.Registry
	acct     accounts.Account
	codes    *confirm.Codes
	ledger   *quota.Ledger
	guard    *quota.Guard
	opsSvc   *ops.Service
	notifier *testkit.RecordingNotifier
	exec     *publish.Executor
	rec      *publish.Reconciler
}

type igEnvOpts struct {
	seed       string
	clk        clock.Clock
	db         *store.DB
	mf         *metafake.Fake
	rtWrap     func(http.RoundTripper) http.RoundTripper
	media      publish.MediaResolver
	pollBudget time.Duration
	skipSeed   bool
}

type igLimitSource struct {
	reg *accounts.Registry
}

func (s igLimitSource) PublishingLimit(ctx context.Context, accountID string) (domain.LimitSnapshot, error) {
	client, _, err := s.reg.IGClient(ctx, domain.AccountID(accountID))
	if err != nil {
		return domain.LimitSnapshot{}, err
	}
	lim, err := client.PublishingLimit(ctx)
	if err != nil {
		return domain.LimitSnapshot{}, err
	}
	return domain.LimitSnapshot{
		QuotaUsage:    lim.Used,
		QuotaTotal:    lim.Total,
		QuotaDuration: int(lim.Window.Seconds()),
	}, nil
}

func newIGTestEnv(t testing.TB, opts igEnvOpts) *igTestEnv {
	t.Helper()
	clk := opts.clk
	if clk == nil {
		clk = clock.Real{}
	}
	db := opts.db
	if db == nil {
		db = testkit.NewDB(t, store.WithClock(clk)).DB
	}
	mf := opts.mf
	if mf == nil {
		mf = metafake.New(t)
		seed := opts.seed
		if seed == "" {
			seed = "ig-unified-one"
		}
		mf.Seed(seed)
	}

	rt := mf.RoundTripper()
	if opts.rtWrap != nil {
		rt = opts.rtWrap(rt)
	}
	igDoer := &http.Client{Transport: rt}

	idg := testkit.SeqIDGen()
	key := make([]byte, secrets.KEKSize)
	for i := range key {
		key[i] = 0x5B
	}
	kek := secrets.StaticKEK("", key)
	env := secrets.NewEnvelope(kek)
	secReg := obs.NewSecretRegistry()
	tokenStore := accounts.NewTokenStore(db, env, clk, secReg)
	acctReg := accounts.NewRegistry(db, tokenStore, clk, idg, accounts.WithIGDoer(igDoer))

	ctx := context.Background()
	var acct accounts.Account
	if !opts.skipSeed {
		now := clk.Now().UTC()
		var err error
		acct, err = acctReg.UpsertAccount(ctx, accounts.UpsertAccountParams{
			PrincipalID:    testPrincipal,
			Platform:       accounts.PlatformInstagram,
			MetaUserID:     metafake.IGUnifiedAccountID,
			Handle:         metafake.IGUnifiedUsername,
			AuthProfile:    string(domain.AuthUnified),
			Status:         accounts.StatusActive,
			GrantExpiresAt: now.Add(365 * 24 * time.Hour),
		})
		if err != nil {
			t.Fatalf("UpsertAccount(ig): %v", err)
		}
		if err := tokenStore.Put(ctx, accounts.Token{
			AccountID:   acct.ID,
			Kind:        accounts.TokenKindLongLived,
			Value:       metafake.IGUnifiedToken,
			ExpiresAt:   now.Add(365 * 24 * time.Hour),
			RefreshedAt: now,
			Scopes:      []string{"instagram_basic", "instagram_content_publish"},
			Source:      accounts.TokenSourceImported,
		}); err != nil {
			t.Fatalf("TokenStore.Put(ig): %v", err)
		}
	}

	notifier := &testkit.RecordingNotifier{}
	codes := confirm.NewCodes(db, clk, key, secReg)
	ledger := quota.NewLedger(db, clk, idg, nil)
	guard := quota.NewGuard(db, ledger, igLimitSource{reg: acctReg}, clk, quota.GuardConfig{})
	opsSvc := ops.New(db, clk, idg, quotaReleaserAdapter{ledger: ledger},
		ops.WithNotifier(notifier),
		ops.WithCodes(codes),
	)

	igFactory := func(callCtx context.Context, accountID string) (instagram.Client, error) {
		client, _, err := acctReg.IGClient(callCtx, domain.AccountID(accountID))
		return client, err
	}

	exec := publish.NewExecutor(publish.ExecutorDeps{
		DB:              db,
		Accounts:        acctReg,
		Quota:           ledger,
		Guard:           guard,
		Media:           opts.media,
		Clock:           clk,
		Notifier:        notifier,
		PollBudget:      opts.pollBudget,
		IGClientFactory: igFactory,
	})
	rec := publish.NewReconciler(publish.ReconcilerDeps{
		DB:              db,
		Accounts:        acctReg,
		Quota:           ledger,
		Guard:           guard,
		Media:           opts.media,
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

func prepareAndApproveIG(t testing.TB, e *igTestEnv, intent domain.IGPostIntent) (domain.Operation, confirm.Approval) {
	t.Helper()
	ctx := context.Background()
	op, err := e.opsSvc.Prepare(ctx, ops.PrepareInput{
		Principal: testPrincipal,
		AccountID: e.acct.ID,
		Intent:    intent,
		Preview:   "preview ig " + string(intent.IGKind),
	})
	if err != nil {
		t.Fatalf("ops.Prepare(ig): %v", err)
	}
	if _, err := e.guard.Reserve(ctx, e.acct.ID, domain.BucketIGPosts, op.ID); err != nil {
		t.Fatalf("guard.Reserve(ig_posts): %v", err)
	}
	approval := testkit.ApproveViaToolCode(t, e.codes, op)
	approved, err := e.opsSvc.Approve(ctx, approval)
	if err != nil {
		t.Fatalf("ops.Approve(ig): %v", err)
	}
	return approved, approval
}

func queryOpEvents(t testing.TB, db *store.DB, opID string) ([]domain.Phase, map[domain.Phase]time.Time) {
	t.Helper()
	rows, err := db.SQL().Query(`SELECT to_phase, at FROM operation_events WHERE op_id = ? ORDER BY id ASC`, opID)
	if err != nil {
		t.Fatalf("query operation_events: %v", err)
	}
	defer func() { _ = rows.Close() }()

	var phases []domain.Phase
	times := map[domain.Phase]time.Time{}
	for rows.Next() {
		var p, atStr string
		if err := rows.Scan(&p, &atStr); err != nil {
			t.Fatalf("scan event: %v", err)
		}
		ph := domain.Phase(p)
		phases = append(phases, ph)
		for _, layout := range []string{"2006-01-02T15:04:05.000000000Z", time.RFC3339Nano, time.RFC3339} {
			if ts, pErr := time.Parse(layout, atStr); pErr == nil {
				times[ph] = ts.UTC()
				break
			}
		}
	}
	return phases, times
}

func queryQuotaState(t testing.TB, db *store.DB, opID string) string {
	t.Helper()
	var state string
	if err := db.SQL().QueryRow(`SELECT state FROM quota_ledger WHERE op_id = ? AND bucket = ?`, opID, string(domain.BucketIGPosts)).Scan(&state); err != nil {
		t.Fatalf("query quota_ledger(%s): %v", opID, err)
	}
	return state
}

// T-16-06-5
// FR-112 AC1
func TestFlow_IGPublishImage_HappyPath(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newIGTestEnv(t, igEnvOpts{})
		var phaseAtPublish atomic.Value

		approved, approval := prepareAndApproveIG(t, e, domain.IGPostIntent{
			IGKind:  domain.IGKindImage,
			Caption: "hello instagram",
			AltText: "golden hour",
			Items:   []domain.MediaRef{{URL: "https://media.example.invalid/pic.jpg", Kind: domain.MediaKindImage}},
		})

		e.mf.Faults().Add(metafake.Fault{
			Endpoint: "ig_media_publish",
			OnRequest: func(_ metafake.Request) {
				cur, err := e.db.Operations().Get(context.Background(), approved.ID)
				if err == nil {
					phaseAtPublish.Store(cur.Phase)
				}
			},
		})

		op, err := e.exec.Execute(context.Background(), approval)
		if err != nil {
			t.Fatalf("Execute(ig image): %v", err)
		}
		if op.Phase != domain.PUBLISHED {
			t.Fatalf("phase = %s, want PUBLISHED", op.Phase)
		}
		if op.MediaID == "" || op.Permalink == "" {
			t.Errorf("expected non-empty media_id (%q) and permalink (%q)", op.MediaID, op.Permalink)
		}

		// Verify I3: PUBLISHING persisted in SQLite before ig_media_publish reached Meta.
		if gotPhase, _ := phaseAtPublish.Load().(domain.Phase); gotPhase != domain.PUBLISHING {
			t.Fatalf("DB phase during ig_media_publish = %q, want PUBLISHING", gotPhase)
		}

		mediaList := e.mf.Inspect().IGMedia(metafake.IGUnifiedAccountID)
		if len(mediaList) != 1 || mediaList[0].ID != op.MediaID {
			t.Fatalf("Inspect().IGMedia = %+v, want 1 item with ID %q", mediaList, op.MediaID)
		}

		// Verify exact event order: PREPARED, APPROVED, CONTAINER_CREATED, CONTAINER_READY, PUBLISHING, PUBLISHED.
		phases, evTimes := queryOpEvents(t, e.db, op.ID)
		wantPhases := []domain.Phase{
			domain.PREPARED,
			domain.APPROVED,
			domain.CONTAINER_CREATED,
			domain.CONTAINER_READY,
			domain.PUBLISHING,
			domain.PUBLISHED,
		}
		if !slices.Equal(phases, wantPhases) {
			t.Errorf("operation events = %v, want %v", phases, wantPhases)
		}

		var firstPubCall time.Time
		for _, c := range e.mf.Inspect().Calls() {
			if c.Endpoint == "ig_media_publish" {
				firstPubCall = c.At
				break
			}
		}
		if firstPubCall.IsZero() {
			t.Fatalf("no ig_media_publish call recorded")
		}
		if evTimes[domain.PUBLISHING].After(firstPubCall) {
			t.Errorf("PUBLISHING event time %v is after first ig_media_publish call %v", evTimes[domain.PUBLISHING], firstPubCall)
		}

		if st := queryQuotaState(t, e.db, op.ID); st != "committed" {
			t.Errorf("ig_posts quota state = %q, want committed", st)
		}
	})
}

// T-16-06-6
// FR-112 AC1
func TestFlow_IGPublishCarousel_TwentyChildrenOrdered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newIGTestEnv(t, igEnvOpts{})

		var (
			childURLs       []string
			parentChildren  []string
			parentMediaType string
		)
		e.mf.Faults().Add(metafake.Fault{
			Endpoint: "ig_media_create",
			OnRequest: func(req metafake.Request) {
				if req.Form.Get("is_carousel_item") == "true" {
					childURLs = append(childURLs, req.Form.Get("image_url"))
				} else if req.Form.Get("media_type") == "CAROUSEL" {
					parentMediaType = req.Form.Get("media_type")
					parentChildren = strings.Split(req.Form.Get("children"), ",")
				}
			},
		})

		items := make([]domain.MediaRef, 20)
		wantURLs := make([]string, 20)
		for i := 0; i < 20; i++ {
			u := fmt.Sprintf("https://media.example.invalid/carousel_%02d.jpg", i)
			wantURLs[i] = u
			items[i] = domain.MediaRef{URL: u, Kind: domain.MediaKindImage}
		}

		_, approval := prepareAndApproveIG(t, e, domain.IGPostIntent{
			IGKind:  domain.IGKindCarousel,
			Caption: "20-item carousel",
			Items:   items,
		})

		op, err := e.exec.Execute(context.Background(), approval)
		if err != nil {
			t.Fatalf("Execute(carousel 20): %v", err)
		}
		if op.Phase != domain.PUBLISHED {
			t.Fatalf("phase = %s, want PUBLISHED", op.Phase)
		}

		if !slices.Equal(childURLs, wantURLs) {
			t.Errorf("child container URLs order mismatch:\ngot:  %v\nwant: %v", childURLs, wantURLs)
		}
		if parentMediaType != "CAROUSEL" {
			t.Errorf("parent media_type = %q, want CAROUSEL", parentMediaType)
		}
		if len(parentChildren) != 20 {
			t.Fatalf("parent children len = %d, want 20", len(parentChildren))
		}

		// Verify parent children order matches exact persisted child container IDs.
		rec, err := publish.ParseContainerRecord(op)
		if err != nil {
			t.Fatalf("ParseContainerRecord: %v", err)
		}
		if !slices.Equal(parentChildren, rec.ChildIDs) {
			t.Errorf("parent children %v != child container order %v", parentChildren, rec.ChildIDs)
		}

		calls := e.mf.Inspect().Calls()
		if n := countCalls(calls, "ig_media_create"); n != 21 {
			t.Errorf("ig_media_create calls = %d, want 21 (20 children + 1 parent)", n)
		}
		if n := countCalls(calls, "ig_media_publish"); n != 1 {
			t.Errorf("ig_media_publish calls = %d, want 1", n)
		}

		mediaList := e.mf.Inspect().IGMedia(metafake.IGUnifiedAccountID)
		if len(mediaList) != 1 || mediaList[0].MediaType != "CAROUSEL_ALBUM" || !slices.Equal(mediaList[0].Children, rec.ChildIDs) {
			t.Fatalf("unexpected metafake IGMedia: %+v", mediaList)
		}

		if st := queryQuotaState(t, e.db, op.ID); st != "committed" {
			t.Errorf("ig_posts quota state = %q, want committed", st)
		}
		usage, err := e.ledger.Usage(context.Background(), e.acct.ID, domain.BucketIGPosts)
		if err != nil {
			t.Fatalf("ledger.Usage(ig_posts): %v", err)
		}
		if usage.Used != 1 {
			t.Errorf("ig_posts used = %d, want 1", usage.Used)
		}
	})
}

// T-16-06-7
// FR-112 AC2
func TestFlow_IGPublishImage_DropAfterCommit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newIGTestEnv(t, igEnvOpts{})
		e.mf.Faults().Add(metafake.Fault{
			Kind:     metafake.DropAfterCommit,
			Endpoint: "ig_media_publish",
			Times:    1,
		})

		_, approval := prepareAndApproveIG(t, e, domain.IGPostIntent{
			IGKind:  domain.IGKindImage,
			Caption: "drop after commit ig",
			Items:   []domain.MediaRef{{URL: "https://media.example.invalid/drop.jpg", Kind: domain.MediaKindImage}},
		})

		op, err := e.exec.Execute(context.Background(), approval)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if op.Phase != domain.OUTCOME_UNKNOWN {
			t.Fatalf("phase after execute = %s, want OUTCOME_UNKNOWN", op.Phase)
		}
		if st := queryQuotaState(t, e.db, op.ID); st != "reserved" {
			t.Errorf("quota state while OUTCOME_UNKNOWN = %q, want reserved", st)
		}

		reconciled, err := e.rec.ReconcileOne(context.Background(), op.ID)
		if err != nil {
			t.Fatalf("ReconcileOne: %v", err)
		}
		if reconciled.Phase != domain.PUBLISHED {
			t.Fatalf("reconciled phase = %s, want PUBLISHED", reconciled.Phase)
		}

		mediaList := e.mf.Inspect().IGMedia(metafake.IGUnifiedAccountID)
		if len(mediaList) != 1 {
			t.Fatalf("IGMedia count = %d, want exactly 1", len(mediaList))
		}
		if reconciled.MediaID != mediaList[0].ID {
			t.Errorf("reconciled.MediaID = %q, want committed %q", reconciled.MediaID, mediaList[0].ID)
		}
		if reconciled.Permalink != mediaList[0].Permalink {
			t.Errorf("reconciled.Permalink = %q, want %q", reconciled.Permalink, mediaList[0].Permalink)
		}

		calls := e.mf.Inspect().Calls()
		if n := countCalls(calls, "ig_media_publish"); n != 1 {
			t.Errorf("ig_media_publish calls = %d, want exactly 1 (must not re-publish PUBLISHED container)", n)
		}
		if st := queryQuotaState(t, e.db, op.ID); st != "committed" {
			t.Errorf("quota state after reconcile = %q, want committed", st)
		}
	})
}

// T-16-06-8
// FR-112 AC2
func TestFlow_IGPublishImage_PublishTimeout(t *testing.T) {
	t.Run("commit_then_hang", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var hungOnce atomic.Bool
			e := newIGTestEnv(t, igEnvOpts{
				rtWrap: func(base http.RoundTripper) http.RoundTripper {
					return roundTripFunc(func(req *http.Request) (*http.Response, error) {
						if strings.HasSuffix(req.URL.Path, "/media_publish") && hungOnce.CompareAndSwap(false, true) {
							// Let metafake commit the publish, then hang until caller timeout.
							resp, err := base.RoundTrip(req)
							if err == nil && resp != nil && resp.Body != nil {
								_ = resp.Body.Close()
							}
							<-req.Context().Done()
							return nil, req.Context().Err()
						}
						return base.RoundTrip(req)
					})
				},
			})

			_, approval := prepareAndApproveIG(t, e, domain.IGPostIntent{
				IGKind:  domain.IGKindImage,
				Caption: "commit then hang ig",
				Items:   []domain.MediaRef{{URL: "https://media.example.invalid/hang.jpg", Kind: domain.MediaKindImage}},
			})

			op, err := e.exec.Execute(context.Background(), approval)
			if err != nil {
				t.Fatalf("Execute(timeout): %v", err)
			}
			if op.Phase != domain.OUTCOME_UNKNOWN {
				t.Fatalf("phase after timeout = %s, want OUTCOME_UNKNOWN", op.Phase)
			}

			reconciled, err := e.rec.ReconcileOne(context.Background(), op.ID)
			if err != nil {
				t.Fatalf("ReconcileOne: %v", err)
			}
			if reconciled.Phase != domain.PUBLISHED {
				t.Fatalf("reconciled phase = %s, want PUBLISHED", reconciled.Phase)
			}

			mediaList := e.mf.Inspect().IGMedia(metafake.IGUnifiedAccountID)
			if len(mediaList) != 1 {
				t.Fatalf("IGMedia count = %d, want 1", len(mediaList))
			}
			if reconciled.MediaID != mediaList[0].ID {
				t.Errorf("reconciled.MediaID = %q, want %q", reconciled.MediaID, mediaList[0].ID)
			}
			if n := countCalls(e.mf.Inspect().Calls(), "ig_media_publish"); n != 1 {
				t.Errorf("ig_media_publish calls = %d, want exactly 1", n)
			}
		})
	})

	t.Run("metafake_timeout_no_commit", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newIGTestEnv(t, igEnvOpts{})
			e.mf.Faults().Add(metafake.Fault{
				Kind:     metafake.Timeout,
				Endpoint: "ig_media_publish",
				Times:    1,
			})

			_, approval := prepareAndApproveIG(t, e, domain.IGPostIntent{
				IGKind:  domain.IGKindImage,
				Caption: "non-committing timeout ig",
				Items:   []domain.MediaRef{{URL: "https://media.example.invalid/timeout.jpg", Kind: domain.MediaKindImage}},
			})

			op, err := e.exec.Execute(context.Background(), approval)
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if op.Phase != domain.OUTCOME_UNKNOWN {
				t.Fatalf("phase = %s, want OUTCOME_UNKNOWN", op.Phase)
			}

			reconciled, err := e.rec.ReconcileOne(context.Background(), op.ID)
			if err != nil {
				t.Fatalf("ReconcileOne: %v", err)
			}
			if reconciled.Phase != domain.PUBLISHED {
				t.Fatalf("reconciled phase = %s, want PUBLISHED", reconciled.Phase)
			}
			if mediaList := e.mf.Inspect().IGMedia(metafake.IGUnifiedAccountID); len(mediaList) != 1 {
				t.Fatalf("IGMedia count = %d, want 1", len(mediaList))
			}
		})
	})
}

// T-16-06-9
// FR-112 AC2
func TestFlow_IGPublishImage_Publish5xx(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newIGTestEnv(t, igEnvOpts{})
		e.mf.Faults().Add(metafake.Fault{
			Kind:     metafake.Status5xx,
			Endpoint: "ig_media_publish",
			Times:    1,
		})

		_, approval := prepareAndApproveIG(t, e, domain.IGPostIntent{
			IGKind:  domain.IGKindImage,
			Caption: "5xx then republish once",
			Items:   []domain.MediaRef{{URL: "https://media.example.invalid/5xx.jpg", Kind: domain.MediaKindImage}},
		})

		op, err := e.exec.Execute(context.Background(), approval)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if op.Phase != domain.OUTCOME_UNKNOWN {
			t.Fatalf("phase after 5xx = %s, want OUTCOME_UNKNOWN", op.Phase)
		}
		if n := len(e.mf.Inspect().IGMedia(metafake.IGUnifiedAccountID)); n != 0 {
			t.Fatalf("expected 0 IGMedia after non-committing 5xx, got %d", n)
		}

		reconciled, err := e.rec.ReconcileOne(context.Background(), op.ID)
		if err != nil {
			t.Fatalf("ReconcileOne: %v", err)
		}
		if reconciled.Phase != domain.PUBLISHED {
			t.Fatalf("reconciled phase = %s, want PUBLISHED", reconciled.Phase)
		}

		mediaList := e.mf.Inspect().IGMedia(metafake.IGUnifiedAccountID)
		if len(mediaList) != 1 || reconciled.MediaID != mediaList[0].ID {
			t.Fatalf("IGMedia = %+v, op.MediaID = %q", mediaList, reconciled.MediaID)
		}
		if n := countCalls(e.mf.Inspect().Calls(), "ig_media_publish"); n != 2 {
			t.Errorf("ig_media_publish calls = %d, want 2 (1 failed 5xx + 1 reconcile republish)", n)
		}
		if st := queryQuotaState(t, e.db, op.ID); st != "committed" {
			t.Errorf("quota state = %q, want committed", st)
		}
	})
}

// T-16-06-10
// FR-112 AC1
func TestFlow_IGPublishImage_ContainerError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newIGTestEnv(t, igEnvOpts{})
		e.mf.Faults().Add(metafake.Fault{
			Kind:     metafake.ContainerError,
			Endpoint: "ig_container_status",
			Times:    1,
			Message:  "unsupported image",
		})

		_, approval := prepareAndApproveIG(t, e, domain.IGPostIntent{
			IGKind:  domain.IGKindImage,
			Caption: "bad image container",
			Items:   []domain.MediaRef{{URL: "https://media.example.invalid/bad.jpg", Kind: domain.MediaKindImage}},
		})

		op, execErr := e.exec.Execute(context.Background(), approval)
		if execErr == nil {
			t.Fatalf("expected error on ContainerError")
		}
		if op.Phase != domain.FAILED {
			t.Fatalf("phase = %s, want FAILED", op.Phase)
		}

		de, ok := errs.As(execErr)
		if !ok || de.Code != errs.CodeMediaInvalid {
			t.Fatalf("err = %v, want *errs.Error(media_invalid)", execErr)
		}
		upstreamDetail, _ := de.Details["upstream"].(string)
		assertContains(t, upstreamDetail, "unsupported image")

		oe, ok := publish.ParseOpError(op)
		if !ok || oe.Code != string(errs.CodeMediaInvalid) {
			t.Errorf("op.ErrorJSON = %q, want media_invalid", op.ErrorJSON)
		}
		if n := countCalls(e.mf.Inspect().Calls(), "ig_media_publish"); n != 0 {
			t.Errorf("ig_media_publish calls = %d, want 0", n)
		}
		if st := queryQuotaState(t, e.db, op.ID); st != "released" {
			t.Errorf("quota state = %q, want released", st)
		}
	})
}

// T-16-06-11
// FR-112 AC1
func TestFlow_IGPublishImage_ContainerStuck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newIGTestEnv(t, igEnvOpts{})
		e.mf.Faults().Add(metafake.Fault{
			Kind:     metafake.ContainerStuck,
			Endpoint: "ig_container_status",
			Times:    0,
		})

		_, approval := prepareAndApproveIG(t, e, domain.IGPostIntent{
			IGKind:  domain.IGKindImage,
			Caption: "stuck container",
			Items:   []domain.MediaRef{{URL: "https://media.example.invalid/stuck.jpg", Kind: domain.MediaKindImage}},
		})

		start := time.Now()
		op, execErr := e.exec.Execute(context.Background(), approval)
		elapsed := time.Since(start)

		if execErr == nil {
			t.Fatalf("expected upstream_error after 5m budget")
		}
		if op.Phase != domain.FAILED {
			t.Fatalf("phase = %s, want FAILED", op.Phase)
		}
		if elapsed < 5*time.Minute {
			t.Errorf("elapsed virtual time = %v, want >= 5m", elapsed)
		}
		de, ok := errs.As(execErr)
		if !ok || de.Code != errs.CodeUpstreamError {
			t.Fatalf("err = %v, want *errs.Error(upstream_error)", execErr)
		}
		if n := countCalls(e.mf.Inspect().Calls(), "ig_media_publish"); n != 0 {
			t.Errorf("ig_media_publish calls = %d, want 0", n)
		}
		if st := queryQuotaState(t, e.db, op.ID); st != "released" {
			t.Errorf("quota state = %q, want released", st)
		}
	})
}

// T-16-06-12
// FR-112 AC1
func TestFlow_IGPublishCarousel_ChildError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newIGTestEnv(t, igEnvOpts{})

		// Inject ContainerError on child #3 (0-based index 2) during ig_media_create so its
		// container status transitions to ERROR with the Meta status text.
		e.mf.Faults().Add(metafake.Fault{
			Kind:     metafake.ContainerError,
			Endpoint: "ig_media_create",
			Times:    1,
			Message:  "child 3 corrupt image",
			Match: func(req metafake.Request) bool {
				return req.Form.Get("is_carousel_item") == "true" && req.Seq == 3
			},
		})

		var parentCreated bool
		e.mf.Faults().Add(metafake.Fault{
			Endpoint: "ig_media_create",
			OnRequest: func(req metafake.Request) {
				if req.Form.Get("media_type") == "CAROUSEL" {
					parentCreated = true
				}
			},
		})

		items := make([]domain.MediaRef, 5)
		for i := range items {
			items[i] = domain.MediaRef{
				URL:  fmt.Sprintf("https://media.example.invalid/ch_%d.jpg", i),
				Kind: domain.MediaKindImage,
			}
		}

		_, approval := prepareAndApproveIG(t, e, domain.IGPostIntent{
			IGKind:  domain.IGKindCarousel,
			Caption: "carousel child error",
			Items:   items,
		})

		op, execErr := e.exec.Execute(context.Background(), approval)
		if execErr == nil {
			t.Fatalf("expected error on failing carousel child")
		}
		if op.Phase != domain.FAILED {
			t.Fatalf("phase = %s, want FAILED", op.Phase)
		}
		if parentCreated {
			t.Errorf("parent CAROUSEL container must NOT be created when a child fails")
		}
		if n := countCalls(e.mf.Inspect().Calls(), "ig_media_publish"); n != 0 {
			t.Errorf("ig_media_publish calls = %d, want 0", n)
		}

		de, ok := errs.As(execErr)
		if !ok || de.Code != errs.CodeMediaInvalid {
			t.Fatalf("err = %v, want *errs.Error(media_invalid)", execErr)
		}
		if de.Details["item_index"] != 2 {
			t.Errorf("details.item_index = %v, want 2 (3rd child)", de.Details["item_index"])
		}
		upstreamMsg, _ := de.Details["upstream"].(string)
		assertContains(t, upstreamMsg, "child 3 corrupt image")

		if st := queryQuotaState(t, e.db, op.ID); st != "released" {
			t.Errorf("quota state = %q, want released", st)
		}
	})
}

// T-16-06-13
// FR-112 AC2
func TestFlow_IGPublishImage_CrashAfterPublishing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "ig_crash.db")
		ctx := context.Background()

		db1, err := store.Open(ctx, dbPath, store.WithClock(clock.Real{}))
		if err != nil {
			t.Fatalf("store.Open(1): %v", err)
		}
		if err := store.Migrate(ctx, db1); err != nil {
			t.Fatalf("store.Migrate(1): %v", err)
		}

		mf := metafake.New(t)
		mf.Seed("ig-unified-one")
		mf.Faults().Add(metafake.Fault{
			Kind:     metafake.DropAfterCommit,
			Endpoint: "ig_media_publish",
			Times:    1,
		})

		e1 := newIGTestEnv(t, igEnvOpts{db: db1, mf: mf})
		op1, _ := prepareAndApproveIG(t, e1, domain.IGPostIntent{
			IGKind:  domain.IGKindImage,
			Caption: "crash after publishing ig",
			Items:   []domain.MediaRef{{URL: "https://media.example.invalid/crash.jpg", Kind: domain.MediaKindImage}},
		})

		// Simulate process 1 creating container, waiting for FINISHED, persisting PUBLISHING,
		// sending ig_media_publish (which commits and drops), and crashing before persisting OUTCOME_UNKNOWN.
		igClient, _, err := e1.accounts.IGClient(ctx, domain.AccountID(e1.acct.ID))
		if err != nil {
			t.Fatalf("IGClient: %v", err)
		}
		pub := igClient.(instagram.Publisher)
		cid, err := pub.CreateContainer(ctx, instagram.ContainerSpec{
			MediaType: "IMAGE",
			ImageURL:  "https://media.example.invalid/crash.jpg",
			Caption:   "crash after publishing ig",
		})
		if err != nil {
			t.Fatalf("CreateContainer: %v", err)
		}
		time.Sleep(10 * time.Second)

		recJSON, _ := json.Marshal(publish.ContainerRecord{ContainerID: cid})
		if err := db1.Operations().Transition(ctx, op1.ID, domain.APPROVED, domain.CONTAINER_CREATED, store.OpPatch{ContainerIDsJSON: string(recJSON)}); err != nil {
			t.Fatalf("transition CONTAINER_CREATED: %v", err)
		}
		if err := db1.Operations().Transition(ctx, op1.ID, domain.CONTAINER_CREATED, domain.CONTAINER_READY, store.OpPatch{}); err != nil {
			t.Fatalf("transition CONTAINER_READY: %v", err)
		}
		if err := db1.Operations().Transition(ctx, op1.ID, domain.CONTAINER_READY, domain.PUBLISHING, store.OpPatch{}); err != nil {
			t.Fatalf("transition PUBLISHING: %v", err)
		}

		// Publish reaches metafake and commits, then connection drops; process 1 crashes immediately.
		if _, pubErr := pub.Publish(ctx, cid); pubErr == nil {
			t.Fatalf("expected DropAfterCommit error from Publish")
		}
		if n := len(mf.Inspect().IGMedia(metafake.IGUnifiedAccountID)); n != 1 {
			t.Fatalf("expected 1 committed IG media before crash, got %d", n)
		}
		if err := db1.Close(); err != nil {
			t.Fatalf("db1.Close: %v", err)
		}

		// Advance past DefaultPublishTimeout before server restart.
		time.Sleep(publish.DefaultPublishTimeout + 30*time.Second)

		// Process 2 reopens the exact same SQLite file and runs Reconciler.Startup.
		db2, err := store.Open(ctx, dbPath, store.WithClock(clock.Real{}))
		if err != nil {
			t.Fatalf("store.Open(2): %v", err)
		}
		defer func() { _ = db2.Close() }()

		e2 := newIGTestEnv(t, igEnvOpts{db: db2, mf: mf, skipSeed: true})
		if _, err := e2.rec.Startup(ctx); err != nil {
			t.Fatalf("rec2.Startup: %v", err)
		}

		resolved, err := db2.Operations().Get(ctx, op1.ID)
		if err != nil {
			t.Fatalf("Get(%s): %v", op1.ID, err)
		}
		if resolved.Phase != domain.PUBLISHED {
			t.Fatalf("resolved phase = %s, want PUBLISHED", resolved.Phase)
		}

		mediaList := mf.Inspect().IGMedia(metafake.IGUnifiedAccountID)
		if len(mediaList) != 1 {
			t.Fatalf("IGMedia count after restart reconcile = %d, want 1", len(mediaList))
		}
		if resolved.MediaID != mediaList[0].ID {
			t.Errorf("resolved.MediaID = %q, want %q", resolved.MediaID, mediaList[0].ID)
		}
		if n := countCalls(mf.Inspect().Calls(), "ig_media_publish"); n != 1 {
			t.Errorf("ig_media_publish calls = %d, want 1", n)
		}
		if st := queryQuotaState(t, db2, op1.ID); st != "committed" {
			t.Errorf("quota state after restart reconcile = %q, want committed", st)
		}
	})
}

func TestFlow_IGPublishImage_CreatorParityFields(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newIGTestEnv(t, igEnvOpts{})
		var createForm map[string]string
		e.mf.Faults().Add(metafake.Fault{
			Endpoint: "ig_media_create",
			OnRequest: func(req metafake.Request) {
				createForm = map[string]string{
					"collaborators":               req.Form.Get("collaborators"),
					"user_tags":                   req.Form.Get("user_tags"),
					"location_id":                 req.Form.Get("location_id"),
					"is_ai_generated":             req.Form.Get("is_ai_generated"),
					"is_paid_partnership":         req.Form.Get("is_paid_partnership"),
					"branded_content_sponsor_ids": req.Form.Get("branded_content_sponsor_ids"),
				}
			},
		})

		_, approval := prepareAndApproveIG(t, e, domain.IGPostIntent{
			IGKind:                   domain.IGKindImage,
			Caption:                  "sponsored photo",
			Items:                    []domain.MediaRef{{URL: "https://media.example.invalid/pic.jpg", Kind: domain.MediaKindImage}},
			Collaborators:            []string{"alice", "bob"},
			UserTags:                 []domain.IGUserTag{{Username: "alice", X: 0.25, Y: 0.75}},
			LocationID:               "987654",
			IsAIGenerated:            true,
			IsPaidPartnership:        true,
			BrandedContentSponsorIDs: []string{"555"},
		})

		op, err := e.exec.Execute(context.Background(), approval)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if op.Phase != domain.PUBLISHED {
			t.Fatalf("phase = %s, want PUBLISHED", op.Phase)
		}
		if createForm["collaborators"] != `["alice","bob"]` {
			t.Errorf("collaborators = %q, want [\"alice\",\"bob\"]", createForm["collaborators"])
		}
		if createForm["user_tags"] != `[{"username":"alice","x":0.25,"y":0.75}]` {
			t.Errorf("user_tags = %q", createForm["user_tags"])
		}
		if createForm["location_id"] != "987654" {
			t.Errorf("location_id = %q, want 987654", createForm["location_id"])
		}
		if createForm["is_ai_generated"] != "true" {
			t.Errorf("is_ai_generated = %q, want true", createForm["is_ai_generated"])
		}
		if createForm["is_paid_partnership"] != "true" {
			t.Errorf("is_paid_partnership = %q, want true", createForm["is_paid_partnership"])
		}
		if createForm["branded_content_sponsor_ids"] != `["555"]` {
			t.Errorf("branded_content_sponsor_ids = %q, want [\"555\"]", createForm["branded_content_sponsor_ids"])
		}
	})
}

func TestFlow_IGPublishCarousel_ParentVsChildPlacement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newIGTestEnv(t, igEnvOpts{})

		type formSnap struct {
			isChild                  bool
			mediaType                string
			altText                  string
			userTags                 string
			collaborators            string
			locationID               string
			isAIGenerated            string
			isPaidPartnership        string
			brandedContentSponsorIDs string
		}
		var snaps []formSnap
		e.mf.Faults().Add(metafake.Fault{
			Endpoint: "ig_media_create",
			OnRequest: func(req metafake.Request) {
				snaps = append(snaps, formSnap{
					isChild:                  req.Form.Get("is_carousel_item") == "true",
					mediaType:                req.Form.Get("media_type"),
					altText:                  req.Form.Get("alt_text"),
					userTags:                 req.Form.Get("user_tags"),
					collaborators:            req.Form.Get("collaborators"),
					locationID:               req.Form.Get("location_id"),
					isAIGenerated:            req.Form.Get("is_ai_generated"),
					isPaidPartnership:        req.Form.Get("is_paid_partnership"),
					brandedContentSponsorIDs: req.Form.Get("branded_content_sponsor_ids"),
				})
			},
		})

		_, approval := prepareAndApproveIG(t, e, domain.IGPostIntent{
			IGKind:  domain.IGKindCarousel,
			Caption: "parent carousel",
			Items: []domain.MediaRef{
				{URL: "https://media.example.invalid/slide1.jpg", Kind: domain.MediaKindImage, AltText: "slide 1 alt"},
				{URL: "https://media.example.invalid/slide2.mp4", Kind: domain.MediaKindVideo},
			},
			ItemUserTags: map[int][]domain.IGUserTag{
				0: {{Username: "tagged_user", X: 0.4, Y: 0.6}},
			},
			Collaborators:            []string{"collab_user"},
			LocationID:               "loc_42",
			IsAIGenerated:            true,
			IsPaidPartnership:        true,
			BrandedContentSponsorIDs: []string{"sp_1"},
		})

		op, err := e.exec.Execute(context.Background(), approval)
		if err != nil {
			t.Fatalf("Execute(carousel placement): %v", err)
		}
		if op.Phase != domain.PUBLISHED {
			t.Fatalf("phase = %s, want PUBLISHED", op.Phase)
		}
		if len(snaps) != 3 {
			t.Fatalf("captured %d create requests, want 3 (2 children + 1 parent)", len(snaps))
		}

		// Child 0 (image): has alt_text and user_tags, NO parent-only flags.
		c0 := snaps[0]
		if !c0.isChild || c0.mediaType != "IMAGE" {
			t.Errorf("child 0 = %+v", c0)
		}
		if c0.altText != "slide 1 alt" || c0.userTags != `[{"username":"tagged_user","x":0.4,"y":0.6}]` {
			t.Errorf("child 0 alt/tags = (%q, %q)", c0.altText, c0.userTags)
		}
		if c0.collaborators != "" || c0.locationID != "" || c0.isAIGenerated != "" || c0.isPaidPartnership != "" || c0.brandedContentSponsorIDs != "" {
			t.Errorf("child 0 leaked parent-only fields: %+v", c0)
		}

		// Child 1 (video): NO alt_text, NO user_tags, NO parent-only flags.
		c1 := snaps[1]
		if !c1.isChild || c1.mediaType != "VIDEO" {
			t.Errorf("child 1 = %+v", c1)
		}
		if c1.altText != "" || c1.userTags != "" || c1.collaborators != "" || c1.locationID != "" || c1.isAIGenerated != "" || c1.isPaidPartnership != "" || c1.brandedContentSponsorIDs != "" {
			t.Errorf("child 1 leaked fields: %+v", c1)
		}

		// Parent CAROUSEL: has parent-only flags, NO alt_text or user_tags.
		p := snaps[2]
		if p.isChild || p.mediaType != "CAROUSEL" {
			t.Errorf("parent = %+v", p)
		}
		if p.altText != "" || p.userTags != "" {
			t.Errorf("parent leaked child-only fields: alt=%q user_tags=%q", p.altText, p.userTags)
		}
		if p.collaborators != `["collab_user"]` || p.locationID != "loc_42" || p.isAIGenerated != "true" || p.isPaidPartnership != "true" || p.brandedContentSponsorIDs != `["sp_1"]` {
			t.Errorf("parent missing expected fields: %+v", p)
		}
	})
}

// STORY-30-03 / FR-243 AC1 & AC2
func TestFlow_IGPublishReel_AudioConfigAndFirstComment(t *testing.T) {
	t.Run("happy_path_audio_config_and_first_comment", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newIGCommentsTestEnv(t)
			var capturedAudioConfig string
			e.mf.Faults().Add(metafake.Fault{
				Endpoint: "ig_media_create",
				OnRequest: func(req metafake.Request) {
					capturedAudioConfig = req.Form.Get("audio_configuration")
				},
			})

			av, vv := 75, 25
			_, approval := prepareAndApproveIG(t, e, domain.IGPostIntent{
				IGKind:  domain.IGKindReel,
				Caption: "reel with trending audio",
				Items:   []domain.MediaRef{{URL: "https://media.example.invalid/reel.mp4", Kind: domain.MediaKindVideo}},
				AudioConfiguration: &domain.IGAudioConfig{
					AudioID:     "9988776655",
					AudioVolume: &av,
					VideoVolume: &vv,
				},
				FirstComment: "Link in bio for full breakdown!",
			})

			op, err := e.exec.Execute(context.Background(), approval)
			if err != nil {
				t.Fatalf("Execute(reel audio+comment): %v", err)
			}
			if op.Phase != domain.PUBLISHED {
				t.Fatalf("phase = %s, want PUBLISHED", op.Phase)
			}
			if op.MediaID == "" {
				t.Fatalf("expected non-empty MediaID")
			}

			wantAudio := `{"audio_id":"9988776655","audio_volume":75,"video_volume":25}`
			if capturedAudioConfig != wantAudio {
				t.Errorf("audio_configuration = %q, want %q", capturedAudioConfig, wantAudio)
			}

			res, ok := publish.ParseIGPublishResult(op)
			if !ok {
				t.Fatalf("ParseIGPublishResult returned ok=false")
			}
			if res.FirstCommentID == "" {
				t.Errorf("expected non-empty FirstCommentID, got %+v", res)
			}
			if res.FirstCommentError != "" {
				t.Errorf("unexpected FirstCommentError: %q", res.FirstCommentError)
			}

			comments := e.mf.Inspect().IGComments(op.MediaID)
			if len(comments) != 1 || comments[0].ID != res.FirstCommentID || comments[0].Text != "Link in bio for full breakdown!" {
				t.Errorf("Inspect().IGComments(%s) = %+v", op.MediaID, comments)
			}
			if n := countCalls(e.mf.Inspect().Calls(), "ig_media_publish"); n != 1 {
				t.Errorf("ig_media_publish calls = %d, want 1", n)
			}
		})
	})

	t.Run("first_comment_error_1772107_preserves_published_and_media_id", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newIGTestEnv(t, igEnvOpts{
				rtWrap: func(base http.RoundTripper) http.RoundTripper {
					return roundTripFunc(func(req *http.Request) (*http.Response, error) {
						if req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/comments") {
							return &http.Response{
								StatusCode: http.StatusBadRequest,
								Header:     http.Header{"Content-Type": []string{"application/json"}},
								Body: io.NopCloser(strings.NewReader(`{
									"error": {
										"message": "Comments are disabled or restricted on this media.",
										"type": "IGApiException",
										"code": 1772107
									}
								}`)),
							}, nil
						}
						return base.RoundTrip(req)
					})
				},
			})

			_, approval := prepareAndApproveIG(t, e, domain.IGPostIntent{
				IGKind:       domain.IGKindImage,
				Caption:      "post whose first comment fails",
				Items:        []domain.MediaRef{{URL: "https://media.example.invalid/pic.jpg", Kind: domain.MediaKindImage}},
				FirstComment: "This comment will fail with 1772107",
			})

			op, err := e.exec.Execute(context.Background(), approval)
			if err != nil {
				t.Fatalf("Execute must NOT return error on first_comment failure, got: %v", err)
			}
			if op.Phase != domain.PUBLISHED {
				t.Fatalf("phase = %s, want PUBLISHED (NEVER FAILED on first_comment error)", op.Phase)
			}
			if op.MediaID == "" {
				t.Fatalf("MediaID must be preserved on first_comment failure")
			}

			res, ok := publish.ParseIGPublishResult(op)
			if !ok {
				t.Fatalf("ParseIGPublishResult returned ok=false")
			}
			if res.FirstCommentID != "" {
				t.Errorf("FirstCommentID = %q, want empty", res.FirstCommentID)
			}
			if res.FirstCommentError == "" || !strings.Contains(res.FirstCommentError, "1772107") && !strings.Contains(res.FirstCommentError, "Comments are disabled") {
				t.Errorf("FirstCommentError = %q, want populated error describing 1772107 failure", res.FirstCommentError)
			}
			if n := countCalls(e.mf.Inspect().Calls(), "ig_media_publish"); n != 1 {
				t.Errorf("ig_media_publish calls = %d, want exactly 1 (must NEVER retry media_publish)", n)
			}
			if st := queryQuotaState(t, e.db, op.ID); st != "committed" {
				t.Errorf("quota state = %q, want committed", st)
			}
		})
	})
}

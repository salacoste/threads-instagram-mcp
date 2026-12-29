package drafts_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/drafts"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

type fakeClock struct {
	now time.Time
}

func (f *fakeClock) Now() time.Time                     { return f.now }
func (f *fakeClock) NewTimer(d time.Duration) clock.Timer { return clock.Real{}.NewTimer(d) }
func (f *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	return clock.Real{}.Sleep(ctx, d)
}
func (f *fakeClock) Advance(d time.Duration) { f.now = f.now.Add(d) }

func isErrCode(err error, code errs.Code) bool {
	e, ok := errs.As(err)
	return ok && e.Code == code
}

func openTestDraftsStore(t *testing.T) (*drafts.Store, *store.DB, *fakeClock) {
	t.Helper()
	ctx := context.Background()
	clk := &fakeClock{now: time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)}
	db, err := store.Open(ctx, ":memory:", store.WithClock(clk))
	if err != nil {
		t.Fatalf("open sqlite db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := store.Migrate(ctx, db); err != nil {
		t.Fatalf("migrate db: %v", err)
	}
	return drafts.NewStore(db, drafts.WithClock(clk)), db, clk
}

func TestStore_CRUDAndPrincipalIsolation(t *testing.T) {
	ctx := context.Background()
	st, _, clk := openTestDraftsStore(t)

	// Create draft for principal A.
	created, err := st.Save(ctx, drafts.Draft{
		PrincipalID:      "p_alice",
		Platform:         drafts.PlatformThreads,
		Account:          "acct_1",
		Status:           drafts.StatusIdea,
		Title:            "Launch teaser",
		Payload:          json.RawMessage(`{"text":"Big release coming soon"}`),
		Tags:             []string{"launch", "product", "launch"},
		Notes:            "Refine hook before ready",
		TargetScheduleAt: "2026-05-02T15:00:00Z",
	})
	if err != nil {
		t.Fatalf("Save create: %v", err)
	}
	if !strings.HasPrefix(created.ID, "dft_") {
		t.Errorf("ID = %q, want dft_ prefix", created.ID)
	}
	if created.Status != drafts.StatusIdea {
		t.Errorf("Status = %q, want idea", created.Status)
	}
	if len(created.Tags) != 2 || created.Tags[0] != "launch" || created.Tags[1] != "product" {
		t.Errorf("Tags = %v, want [launch product]", created.Tags)
	}

	// Owner can Get.
	got, err := st.Get(ctx, "p_alice", created.ID)
	if err != nil {
		t.Fatalf("Get owner: %v", err)
	}
	if got.Title != "Launch teaser" || got.Account != "acct_1" {
		t.Errorf("Get mismatch: %+v", got)
	}

	// Foreign principal Get returns CodeNotFound.
	if _, err := st.Get(ctx, "p_bob", created.ID); !isErrCode(err, errs.CodeNotFound) {
		t.Errorf("foreign Get err = %v, want not_found", err)
	}

	// Foreign principal update returns CodeNotFound and does NOT mutate Alice's draft.
	if _, err := st.Save(ctx, drafts.Draft{
		ID:          created.ID,
		PrincipalID: "p_bob",
		Title:       "Hacked title",
		Payload:     json.RawMessage(`{"text":"pwned"}`),
	}); !isErrCode(err, errs.CodeNotFound) {
		t.Errorf("foreign Save update err = %v, want not_found", err)
	}
	stillAlice, err := st.Get(ctx, "p_alice", created.ID)
	if err != nil || stillAlice.Title != "Launch teaser" {
		t.Fatalf("Alice draft mutated after foreign update: %+v, err=%v", stillAlice, err)
	}

	// Foreign principal Delete is idempotent no-op and does NOT delete Alice's draft.
	delForeign, err := st.Delete(ctx, "p_bob", created.ID)
	if err != nil {
		t.Fatalf("foreign Delete err: %v", err)
	}
	if delForeign.Deleted {
		t.Errorf("foreign Delete Deleted = true, want false")
	}
	if _, err := st.Get(ctx, "p_alice", created.ID); err != nil {
		t.Fatalf("Alice draft deleted by foreign principal: %v", err)
	}

	// Owner update succeeds and advances updated_at.
	clk.Advance(5 * time.Minute)
	updated, err := st.Save(ctx, drafts.Draft{
		ID:          created.ID,
		PrincipalID: "p_alice",
		Status:      drafts.StatusReady,
		Title:       "Launch teaser v2",
		Payload:     json.RawMessage(`{"text":"Big release drops tomorrow!"}`),
		Tags:        []string{"launch"},
		Notes:       "Approved copy",
	})
	if err != nil {
		t.Fatalf("owner Save update: %v", err)
	}
	if updated.Status != drafts.StatusReady || updated.Title != "Launch teaser v2" {
		t.Errorf("updated draft = %+v", updated)
	}
	if !updated.UpdatedAt.After(created.UpdatedAt) {
		t.Errorf("UpdatedAt did not advance: %v vs %v", updated.UpdatedAt, created.UpdatedAt)
	}
	if !updated.CreatedAt.Equal(created.CreatedAt) {
		t.Errorf("CreatedAt changed on update: %v vs %v", updated.CreatedAt, created.CreatedAt)
	}

	// Foreign MarkPromoted fails with CodeNotFound.
	if _, err := st.MarkPromoted(ctx, "p_bob", created.ID, "op_123"); !isErrCode(err, errs.CodeNotFound) {
		t.Errorf("foreign MarkPromoted err = %v, want not_found", err)
	}

	// Owner MarkPromoted succeeds.
	clk.Advance(2 * time.Minute)
	promoted, err := st.MarkPromoted(ctx, "p_alice", created.ID, "op_123")
	if err != nil {
		t.Fatalf("owner MarkPromoted: %v", err)
	}
	if promoted.Status != drafts.StatusPromoted || promoted.PromotedOpID != "op_123" {
		t.Errorf("promoted = %+v", promoted)
	}

	// Owner Delete succeeds; second Delete is idempotent (Deleted=false, nil).
	del1, err := st.Delete(ctx, "p_alice", created.ID)
	if err != nil || !del1.Deleted {
		t.Fatalf("owner Delete #1 = %+v, err=%v", del1, err)
	}
	del2, err := st.Delete(ctx, "p_alice", created.ID)
	if err != nil || del2.Deleted {
		t.Fatalf("owner Delete #2 = %+v, err=%v", del2, err)
	}
}

func TestStore_ListFiltersAndCursorPagination(t *testing.T) {
	ctx := context.Background()
	st, _, clk := openTestDraftsStore(t)

	// Seed 5 drafts for Alice + 1 for Bob.
	var ids []string
	for i := 1; i <= 5; i++ {
		clk.Advance(time.Minute)
		plat := drafts.PlatformThreads
		tags := []string{"news"}
		if i%2 == 0 {
			plat = drafts.PlatformInstagram
			tags = []string{"visual", "news"}
		}
		if i == 3 {
			tags = []string{"newsletter"} // must not match tag="news"
		}
		d, err := st.Save(ctx, drafts.Draft{
			PrincipalID: "p_alice",
			Platform:    plat,
			Account:     fmt.Sprintf("acct_%d", i%2),
			Status:      drafts.StatusIdea,
			Title:       fmt.Sprintf("Draft %d", i),
			Payload:     json.RawMessage(fmt.Sprintf(`{"text":"Post %d"}`, i)),
			Tags:        tags,
		})
		if err != nil {
			t.Fatalf("seed draft %d: %v", i, err)
		}
		ids = append(ids, d.ID)
	}
	_, err := st.Save(ctx, drafts.Draft{
		PrincipalID: "p_bob",
		Platform:    drafts.PlatformThreads,
		Title:       "Bob draft",
		Payload:     json.RawMessage(`{"text":"Bob only"}`),
	})
	if err != nil {
		t.Fatalf("seed bob draft: %v", err)
	}

	// Paginate all Alice drafts with limit=2 (newest first: 5,4 then 3,2 then 1).
	var seen []string
	cursor := ""
	for pageNum := 0; pageNum < 5; pageNum++ {
		page, err := st.List(ctx, drafts.ListQuery{
			PrincipalID: "p_alice",
			Limit:       2,
			Cursor:      cursor,
		})
		if err != nil {
			t.Fatalf("List page %d: %v", pageNum, err)
		}
		for _, d := range page.Drafts {
			seen = append(seen, d.ID)
		}
		cursor = page.NextCursor
		if cursor == "" {
			break
		}
	}
	wantOrder := []string{ids[4], ids[3], ids[2], ids[1], ids[0]}
	if strings.Join(seen, ",") != strings.Join(wantOrder, ",") {
		t.Errorf("paginated order = %v, want %v", seen, wantOrder)
	}

	// Exact tag filter "news" with cursor pagination (should match 5, 4, 2, 1 and exclude 3 "newsletter").
	p1, err := st.List(ctx, drafts.ListQuery{
		PrincipalID: "p_alice",
		Tag:         "news",
		Limit:       2,
	})
	if err != nil {
		t.Fatalf("List tag page 1: %v", err)
	}
	if len(p1.Drafts) != 2 || p1.Drafts[0].ID != ids[4] || p1.Drafts[1].ID != ids[3] || p1.NextCursor == "" {
		t.Fatalf("tag page 1 unexpected: %+v", p1)
	}
	p2, err := st.List(ctx, drafts.ListQuery{
		PrincipalID: "p_alice",
		Tag:         "news",
		Limit:       2,
		Cursor:      p1.NextCursor,
	})
	if err != nil {
		t.Fatalf("List tag page 2: %v", err)
	}
	if len(p2.Drafts) != 2 || p2.Drafts[0].ID != ids[1] || p2.Drafts[1].ID != ids[0] || p2.NextCursor != "" {
		t.Fatalf("tag page 2 unexpected: %+v", p2)
	}

	// Platform + account filter.
	igPage, err := st.List(ctx, drafts.ListQuery{
		PrincipalID: "p_alice",
		Platform:    drafts.PlatformInstagram,
		Account:     "acct_0",
	})
	if err != nil {
		t.Fatalf("List platform+account: %v", err)
	}
	if len(igPage.Drafts) != 2 {
		t.Errorf("igPage count = %d, want 2", len(igPage.Drafts))
	}
}

func TestStore_RecentTextsMergesDraftsAndOperations(t *testing.T) {
	ctx := context.Background()
	st, db, clk := openTestDraftsStore(t)

	d1, err := st.Save(ctx, drafts.Draft{
		PrincipalID: "p_alice",
		Platform:    drafts.PlatformThreads,
		Payload:     json.RawMessage(`{"text":"First draft text about Go concurrency"}`),
	})
	if err != nil {
		t.Fatalf("save d1: %v", err)
	}
	clk.Advance(time.Minute)

	d2, err := st.Save(ctx, drafts.Draft{
		PrincipalID: "p_alice",
		Platform:    drafts.PlatformInstagram,
		Payload:     json.RawMessage(`{"caption":"Second draft caption about coffee"}`),
	})
	if err != nil {
		t.Fatalf("save d2: %v", err)
	}
	clk.Advance(time.Minute)

	// Insert a local operation for Alice and one for Bob.
	if err := db.Operations().Insert(ctx, domain.Operation{
		ID:          "op_alice_1",
		PrincipalID: "p_alice",
		AccountID:   "acct_1",
		Kind:        "threads_post",
		Phase:       domain.PUBLISHED,
		IntentJSON:  `{"text":"Published operation text about shipping v1.2"}`,
		Version:     1,
		CreatedAt:   clk.Now(),
		UpdatedAt:   clk.Now(),
	}); err != nil {
		t.Fatalf("insert alice op: %v", err)
	}
	if err := db.Operations().Insert(ctx, domain.Operation{
		ID:          "op_bob_1",
		PrincipalID: "p_bob",
		AccountID:   "acct_2",
		Kind:        "threads_post",
		Phase:       domain.PUBLISHED,
		IntentJSON:  `{"text":"Bob secret operation text"}`,
		Version:     1,
		CreatedAt:   clk.Now(),
		UpdatedAt:   clk.Now(),
	}); err != nil {
		t.Fatalf("insert bob op: %v", err)
	}

	recent, err := st.RecentTexts(ctx, "p_alice", d2.ID, 50)
	if err != nil {
		t.Fatalf("RecentTexts: %v", err)
	}
	if len(recent) != 2 {
		t.Fatalf("RecentTexts len = %d, want 2: %+v", len(recent), recent)
	}
	if recent[0].ID != "op_alice_1" || recent[0].Source != "operation" {
		t.Errorf("recent[0] = %+v, want op_alice_1", recent[0])
	}
	if recent[1].ID != d1.ID || recent[1].Source != "draft" {
		t.Errorf("recent[1] = %+v, want %s", recent[1], d1.ID)
	}
}

func TestValidatePayloadNoSecrets(t *testing.T) {
	badPayloads := []struct {
		name    string
		payload string
	}{
		{"access_token_key", `{"text":"hi","access_token":"abc"}`},
		{"nested_client_secret", `{"meta":{"Client_Secret":"xyz"}}`},
		{"authorization_key", `{"headers":{"Authorization":"foo"}}`},
		{"bearer_value", `{"text":"Use Bearer secret123"}`},
		{"eaag_token", `{"text":"token EAAG1234567890"}`},
		{"thaa_token", `{"text":"token THAAabcdef1234"}`},
		{"igaa_token", `{"items":["IGAA9876543210"]}`},
		{"not_an_object", `["hello"]`},
	}

	for _, tc := range badPayloads {
		t.Run(tc.name, func(t *testing.T) {
			err := drafts.ValidatePayloadNoSecrets(json.RawMessage(tc.payload))
			if !isErrCode(err, errs.CodeInvalidArgument) {
				t.Errorf("ValidatePayloadNoSecrets(%s) = %v, want invalid_argument", tc.name, err)
			}
		})
	}

	if err := drafts.ValidatePayloadNoSecrets(json.RawMessage(`{"text":"Clean draft post!"}`)); err != nil {
		t.Errorf("clean payload rejected: %v", err)
	}
}

func TestValidateMetadataBounds(t *testing.T) {
	if err := drafts.ValidateMetadata(strings.Repeat("a", 121), nil, "", ""); !isErrCode(err, errs.CodeInvalidArgument) {
		t.Errorf("title > 120: got %v, want invalid_argument", err)
	}
	if err := drafts.ValidateMetadata("ok", make([]string, 11), "", ""); !isErrCode(err, errs.CodeInvalidArgument) {
		t.Errorf("tags > 10: got %v, want invalid_argument", err)
	}
	if err := drafts.ValidateMetadata("ok", nil, strings.Repeat("n", 2001), ""); !isErrCode(err, errs.CodeInvalidArgument) {
		t.Errorf("notes > 2000: got %v, want invalid_argument", err)
	}
	if err := drafts.ValidateMetadata("ok", nil, "", "not-a-timestamp"); !isErrCode(err, errs.CodeInvalidArgument) {
		t.Errorf("bad target_schedule_at: got %v, want invalid_argument", err)
	}
	if err := drafts.ValidateMetadata(strings.Repeat("a", 120), make([]string, 10), strings.Repeat("n", 2000), "2026-06-01T10:00:00Z"); err != nil {
		t.Errorf("valid boundary metadata rejected: %v", err)
	}
}

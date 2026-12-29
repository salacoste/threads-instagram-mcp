package inbox_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/inbox"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

func seedAccountWithPlatform(t *testing.T, db *testkit.DB, id, principalID, platform, metaUserID, handle string) {
	t.Helper()
	_, err := db.SQL().ExecContext(context.Background(), `
INSERT INTO accounts (id, principal_id, platform, meta_user_id, handle, status)
VALUES (?, ?, ?, ?, ?, 'active')`,
		id, principalID, platform, metaUserID, handle,
	)
	if err != nil {
		t.Fatalf("seed account %s: %v", id, err)
	}
}

func seedAccount(t *testing.T, db *testkit.DB, id, principalID, metaUserID, handle string) {
	t.Helper()
	_, err := db.SQL().ExecContext(context.Background(), `
INSERT INTO accounts (id, principal_id, platform, meta_user_id, handle, status)
VALUES (?, ?, 'threads', ?, ?, 'active')`,
		id, principalID, metaUserID, handle,
	)
	if err != nil {
		t.Fatalf("seed account %s: %v", id, err)
	}
}

func seedInboxItem(t *testing.T, db *testkit.DB, id, accountID string, kind inbox.Kind, refID string, at time.Time, text, username string) {
	t.Helper()
	textJSON, err := inbox.EncodeTextJSON(text, username)
	if err != nil {
		t.Fatalf("encode text_json: %v", err)
	}
	_, err = db.SQL().ExecContext(context.Background(), `
INSERT INTO inbox_items (id, account_id, kind, ref_id, at, seen, text_json, processed_at)
VALUES (?, ?, ?, ?, ?, 0, ?, ?)`,
		id, accountID, string(kind), refID, at.UTC().Format("2006-01-02T15:04:05.000000000Z"), textJSON, at.UTC().Format("2006-01-02T15:04:05.000000000Z"),
	)
	if err != nil {
		t.Fatalf("seed inbox_item %s: %v", id, err)
	}
}

// T-13-04-6
// FR-092 AC3
func TestInboxList_PaginationAndFilters(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)

	seedAccount(t, db, "acc_1", "prn_1", "meta_1", "alice")
	t1 := testkit.T0.Add(-3 * time.Minute)
	t2 := testkit.T0.Add(-2 * time.Minute)
	t3 := testkit.T0.Add(-1 * time.Minute)

	seedInboxItem(t, db, "inb_1", "acc_1", inbox.KindReply, "ref_1", t1, "first", "bob")
	seedInboxItem(t, db, "inb_2", "acc_1", inbox.KindMention, "ref_2", t2, "second", "carol")
	seedInboxItem(t, db, "inb_3", "acc_1", inbox.KindPublish, "ref_3", t3, "third", "alice")

	t.Run("limit2_page1_and_page2", func(t *testing.T) {
		p1, err := inbox.List(ctx, db.DB, inbox.Query{PrincipalID: "prn_1", Limit: 2})
		if err != nil {
			t.Fatalf("page 1: %v", err)
		}
		if len(p1.Items) != 2 {
			t.Fatalf("page 1 len = %d, want 2", len(p1.Items))
		}
		if p1.Items[0].ID != "inb_3" || p1.Items[1].ID != "inb_2" {
			t.Errorf("page 1 order = [%s, %s], want [inb_3, inb_2]", p1.Items[0].ID, p1.Items[1].ID)
		}
		if p1.NextCursor == "" {
			t.Fatalf("page 1 NextCursor is empty, want cursor")
		}

		p2, err := inbox.List(ctx, db.DB, inbox.Query{PrincipalID: "prn_1", Limit: 2, Cursor: p1.NextCursor})
		if err != nil {
			t.Fatalf("page 2: %v", err)
		}
		if len(p2.Items) != 1 || p2.Items[0].ID != "inb_1" {
			t.Fatalf("page 2 items = %+v, want [inb_1]", p2.Items)
		}
		if p2.NextCursor != "" {
			t.Errorf("page 2 NextCursor = %q, want empty", p2.NextCursor)
		}
	})

	t.Run("limit101_invalid", func(t *testing.T) {
		_, err := inbox.List(ctx, db.DB, inbox.Query{PrincipalID: "prn_1", Limit: 101})
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument {
			t.Fatalf("limit=101 err = %v, want invalid_argument", err)
		}
	})

	t.Run("kind_dm_empty", func(t *testing.T) {
		p, err := inbox.List(ctx, db.DB, inbox.Query{PrincipalID: "prn_1", Kind: inbox.KindDM})
		if err != nil {
			t.Fatalf("kind=dm err = %v", err)
		}
		if len(p.Items) != 0 {
			t.Errorf("kind=dm len = %d, want 0", len(p.Items))
		}
	})

	t.Run("since_filter", func(t *testing.T) {
		p, err := inbox.List(ctx, db.DB, inbox.Query{PrincipalID: "prn_1", Since: t2})
		if err != nil {
			t.Fatalf("since filter err = %v", err)
		}
		if len(p.Items) != 2 || p.Items[0].ID != "inb_3" || p.Items[1].ID != "inb_2" {
			t.Errorf("since filter items = %+v, want [inb_3, inb_2]", p.Items)
		}
	})

	t.Run("invalid_kind_and_cursor", func(t *testing.T) {
		if _, err := inbox.List(ctx, db.DB, inbox.Query{PrincipalID: "prn_1", Kind: "bogus"}); err == nil {
			t.Errorf("expected error for invalid kind")
		}
		if _, err := inbox.List(ctx, db.DB, inbox.Query{PrincipalID: "prn_1", Cursor: "not-valid-base64!!!"}); err == nil {
			t.Errorf("expected error for invalid cursor")
		}
		if _, err := inbox.List(ctx, db.DB, inbox.Query{PrincipalID: ""}); err == nil {
			t.Errorf("expected error for empty principal_id")
		}
	})
}

// T-13-04-9
// FR-092 AC3
func TestInboxList_PrincipalIsolation(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)

	seedAccount(t, db, "acc_a", "prn_a", "meta_a", "alice")
	seedAccount(t, db, "acc_b", "prn_b", "meta_b", "bob")
	seedInboxItem(t, db, "inb_a", "acc_a", inbox.KindReply, "ref_a", testkit.T0, "hello A", "u1")
	seedInboxItem(t, db, "inb_b", "acc_b", inbox.KindReply, "ref_b", testkit.T0, "hello B", "u2")

	pageA, err := inbox.List(ctx, db.DB, inbox.Query{PrincipalID: "prn_a"})
	if err != nil {
		t.Fatalf("list prn_a: %v", err)
	}
	if len(pageA.Items) != 1 || pageA.Items[0].ID != "inb_a" {
		t.Fatalf("prn_a items = %+v, want [inb_a]", pageA.Items)
	}

	// Cross-principal explicit account_id must still return empty.
	cross, err := inbox.List(ctx, db.DB, inbox.Query{PrincipalID: "prn_a", AccountID: "acc_b"})
	if err != nil {
		t.Fatalf("cross-principal list: %v", err)
	}
	if len(cross.Items) != 0 {
		t.Errorf("cross-principal items = %+v, want empty", cross.Items)
	}
}

// T-13-04-7
// FR-092 AC3
func TestInboxList_RedactsSecrets(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)

	secretVal := "TH_SUPER_SECRET_INBOX_TOKEN_987654321"
	obs.DefaultRegistry().Register(secretVal)

	seedAccount(t, db, "acc_1", "prn_1", "meta_1", "alice")
	seedInboxItem(t, db, "inb_sec", "acc_1", inbox.KindMention, "ref_s", testkit.T0,
		"leaked token "+secretVal+" here", "user_"+secretVal)

	p, err := inbox.List(ctx, db.DB, inbox.Query{PrincipalID: "prn_1"})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(p.Items) != 1 {
		t.Fatalf("len = %d, want 1", len(p.Items))
	}
	if p.Items[0].Text != "leaked token "+obs.RedactedValue+" here" {
		t.Errorf("Text = %q, secret was not redacted", p.Items[0].Text)
	}
	if p.Items[0].Username != "user_"+obs.RedactedValue {
		t.Errorf("Username = %q, secret was not redacted", p.Items[0].Username)
	}
}

func TestInboxMarkHandled_ValidationAndIdempotency(t *testing.T) {
	ctx := context.Background()
	dbURL := testkit.DBURL(t)
	db, err := store.Open(ctx, dbURL)
	if err != nil {
		t.Fatalf("store.Open(%q): %v", dbURL, err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := store.Migrate(ctx, db); err != nil {
		t.Fatalf("store.Migrate: %v", err)
	}

	t.Run("validation_errors", func(t *testing.T) {
		if _, err := inbox.MarkHandled(ctx, nil, "prn_1", []string{"inb_1"}, true); err == nil {
			t.Fatal("expected error for nil db")
		}
		if _, err := inbox.MarkHandled(ctx, db, "", []string{"inb_1"}, true); err == nil {
			t.Fatal("expected error for empty principal_id")
		}
		if _, err := inbox.MarkHandled(ctx, db, "prn_1", nil, true); err == nil {
			t.Fatal("expected error for empty item_ids")
		} else if e, ok := errs.As(err); !ok || e.Code != errs.CodeInvalidArgument {
			t.Fatalf("empty item_ids err = %v, want invalid_argument", err)
		}
		if _, err := inbox.MarkHandled(ctx, db, "prn_1", []string{"inb_1", "   "}, true); err == nil {
			t.Fatal("expected error for blank item_id")
		} else if e, ok := errs.As(err); !ok || e.Code != errs.CodeInvalidArgument {
			t.Fatalf("blank item_id err = %v, want invalid_argument", err)
		}

		tooMany := make([]string, inbox.MaxMarkHandledItems+1)
		for i := range tooMany {
			tooMany[i] = fmt.Sprintf("inb_%03d", i)
		}
		if _, err := inbox.MarkHandled(ctx, db, "prn_1", tooMany, true); err == nil {
			t.Fatal("expected error for >100 item_ids")
		} else if e, ok := errs.As(err); !ok || e.Code != errs.CodeInvalidArgument {
			t.Fatalf(">100 item_ids err = %v, want invalid_argument", err)
		}
	})

	t.Run("idempotent_upsert_and_toggle", func(t *testing.T) {
		ids := []string{"inb_1", "inb_2", "inb_1", " ig_comment:c_9 "}
		n, err := inbox.MarkHandled(ctx, db, "prn_1", ids, true)
		if err != nil {
			t.Fatalf("MarkHandled(true) #1: %v", err)
		}
		if n != 3 {
			t.Fatalf("updated = %d, want 3 (deduplicated)", n)
		}

		// Repeat identical call -> idempotent.
		n2, err := inbox.MarkHandled(ctx, db, "prn_1", []string{"inb_1", "inb_2", "ig_comment:c_9"}, true)
		if err != nil {
			t.Fatalf("MarkHandled(true) #2: %v", err)
		}
		if n2 != 3 {
			t.Fatalf("idempotent updated = %d, want 3", n2)
		}

		m, err := inbox.HandledMap(ctx, db, "prn_1", []string{"inb_1", "inb_2", "ig_comment:c_9", "inb_missing"})
		if err != nil {
			t.Fatalf("HandledMap: %v", err)
		}
		if !m["inb_1"] || !m["inb_2"] || !m["ig_comment:c_9"] {
			t.Fatalf("HandledMap = %+v, want all three true", m)
		}
		if _, exists := m["inb_missing"]; exists {
			t.Fatalf("missing item should not exist in HandledMap: %+v", m)
		}

		// Toggle inb_2 back to unhandled.
		n3, err := inbox.MarkHandled(ctx, db, "prn_1", []string{"inb_2"}, false)
		if err != nil {
			t.Fatalf("MarkHandled(false): %v", err)
		}
		if n3 != 1 {
			t.Fatalf("toggle updated = %d, want 1", n3)
		}

		allHandled, err := inbox.AllHandledIDs(ctx, db, "prn_1")
		if err != nil {
			t.Fatalf("AllHandledIDs: %v", err)
		}
		if !allHandled["inb_1"] || !allHandled["ig_comment:c_9"] || allHandled["inb_2"] {
			t.Fatalf("AllHandledIDs = %+v, want inb_1 and ig_comment:c_9 only", allHandled)
		}
	})
}

func TestInboxMarkHandled_PrincipalIsolation(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)

	if _, err := inbox.MarkHandled(ctx, db.DB, "prn_a", []string{"shared_item_id"}, true); err != nil {
		t.Fatalf("MarkHandled prn_a: %v", err)
	}

	mA, err := inbox.HandledMap(ctx, db.DB, "prn_a", []string{"shared_item_id"})
	if err != nil {
		t.Fatalf("HandledMap prn_a: %v", err)
	}
	if !mA["shared_item_id"] {
		t.Fatalf("prn_a should see shared_item_id as handled, got %+v", mA)
	}

	mB, err := inbox.HandledMap(ctx, db.DB, "prn_b", []string{"shared_item_id"})
	if err != nil {
		t.Fatalf("HandledMap prn_b: %v", err)
	}
	if len(mB) != 0 {
		t.Fatalf("prn_b must not see prn_a handled state, got %+v", mB)
	}

	allB, err := inbox.AllHandledIDs(ctx, db.DB, "prn_b")
	if err != nil {
		t.Fatalf("AllHandledIDs prn_b: %v", err)
	}
	if len(allB) != 0 {
		t.Fatalf("prn_b AllHandledIDs = %+v, want empty", allB)
	}
}

func TestInboxList_PlatformAndIncludeHandledFilters(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)

	seedAccountWithPlatform(t, db, "acc_th", "prn_1", "threads", "th_1", "alice_th")
	seedAccountWithPlatform(t, db, "acc_ig", "prn_1", "instagram", "ig_1", "alice_ig")
	seedAccountWithPlatform(t, db, "acc_other", "prn_2", "instagram", "ig_2", "bob_ig")

	t1 := testkit.T0.Add(-3 * time.Minute)
	t2 := testkit.T0.Add(-2 * time.Minute)
	t3 := testkit.T0.Add(-1 * time.Minute)

	seedInboxItem(t, db, "inb_th_1", "acc_th", inbox.KindReply, "ref_th_1", t1, "threads reply", "u1")
	seedInboxItem(t, db, "inb_ig_1", "acc_ig", inbox.KindReply, "ref_ig_1", t2, "ig comment", "u2")
	seedInboxItem(t, db, "inb_ig_2", "acc_ig", inbox.KindDM, "ref_ig_2", t3, "ig dm", "u3")
	seedInboxItem(t, db, "inb_p2", "acc_other", inbox.KindReply, "ref_p2", t3, "other principal", "u4")

	// Mark inb_ig_2 handled for prn_1; also mark inb_ig_1 handled for prn_2 (must not leak into prn_1!).
	if _, err := inbox.MarkHandled(ctx, db.DB, "prn_1", []string{"inb_ig_2"}, true); err != nil {
		t.Fatalf("MarkHandled prn_1: %v", err)
	}
	if _, err := inbox.MarkHandled(ctx, db.DB, "prn_2", []string{"inb_ig_1"}, true); err != nil {
		t.Fatalf("MarkHandled prn_2: %v", err)
	}

	t.Run("default_includes_all_and_populates_flags", func(t *testing.T) {
		p, err := inbox.List(ctx, db.DB, inbox.Query{PrincipalID: "prn_1"})
		if err != nil {
			t.Fatalf("List default: %v", err)
		}
		if len(p.Items) != 3 {
			t.Fatalf("len = %d, want 3", len(p.Items))
		}
		if p.Items[0].ID != "inb_ig_2" || !p.Items[0].Handled || p.Items[0].Platform != "instagram" || !p.Items[0].ViaWebhook {
			t.Errorf("item[0] = %+v, want inb_ig_2 handled=true platform=instagram via_webhook=true", p.Items[0])
		}
		if p.Items[1].ID != "inb_ig_1" || p.Items[1].Handled || p.Items[1].Platform != "instagram" {
			t.Errorf("item[1] = %+v, want inb_ig_1 handled=false platform=instagram", p.Items[1])
		}
		if p.Items[2].ID != "inb_th_1" || p.Items[2].Handled || p.Items[2].Platform != "threads" {
			t.Errorf("item[2] = %+v, want inb_th_1 handled=false platform=threads", p.Items[2])
		}
	})

	t.Run("include_handled_false_excludes_handled", func(t *testing.T) {
		f := false
		p, err := inbox.List(ctx, db.DB, inbox.Query{PrincipalID: "prn_1", IncludeHandled: &f})
		if err != nil {
			t.Fatalf("List include_handled=false: %v", err)
		}
		if len(p.Items) != 2 || p.Items[0].ID != "inb_ig_1" || p.Items[1].ID != "inb_th_1" {
			t.Fatalf("items = %+v, want [inb_ig_1, inb_th_1]", p.Items)
		}
	})

	t.Run("platform_filters", func(t *testing.T) {
		igOnly, err := inbox.List(ctx, db.DB, inbox.Query{PrincipalID: "prn_1", Platform: "instagram"})
		if err != nil {
			t.Fatalf("List platform=instagram: %v", err)
		}
		if len(igOnly.Items) != 2 || igOnly.Items[0].ID != "inb_ig_2" || igOnly.Items[1].ID != "inb_ig_1" {
			t.Fatalf("instagram items = %+v, want [inb_ig_2, inb_ig_1]", igOnly.Items)
		}

		thOnly, err := inbox.List(ctx, db.DB, inbox.Query{PrincipalID: "prn_1", Platform: "threads"})
		if err != nil {
			t.Fatalf("List platform=threads: %v", err)
		}
		if len(thOnly.Items) != 1 || thOnly.Items[0].ID != "inb_th_1" {
			t.Fatalf("threads items = %+v, want [inb_th_1]", thOnly.Items)
		}

		allExplicit, err := inbox.List(ctx, db.DB, inbox.Query{PrincipalID: "prn_1", Platform: "all"})
		if err != nil {
			t.Fatalf("List platform=all: %v", err)
		}
		if len(allExplicit.Items) != 3 {
			t.Fatalf("all items len = %d, want 3", len(allExplicit.Items))
		}

		if _, err := inbox.List(ctx, db.DB, inbox.Query{PrincipalID: "prn_1", Platform: "tiktok"}); err == nil {
			t.Fatal("expected error for invalid platform")
		} else if e, ok := errs.As(err); !ok || e.Code != errs.CodeInvalidArgument {
			t.Fatalf("invalid platform err = %v, want invalid_argument", err)
		}
	})
}

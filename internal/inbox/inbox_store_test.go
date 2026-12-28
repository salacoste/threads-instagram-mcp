package inbox_test

import (
	"context"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/inbox"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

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

package media

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-06-06-1
// FR-055 AC1
func TestMedia_PrincipalIsolation(t *testing.T) {
	testkit.NoNetwork(t)

	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	ids := testkit.SeqIDGen()
	mem := NewMemHost("https://mem.media.test", clk)
	prober := NewProber(mem.RoundTripper(), clk)
	stager := NewStager(db.DB, mem, prober, nil, clk, ids)

	jpg := filepath.Join("..", "..", "testdata", "fixtures", "media", "ok_640x480.jpg")
	a1, err := stager.StageFile(context.Background(), "pr_A", jpg, "")
	if err != nil {
		t.Fatalf("StageFile A1: %v", err)
	}
	a2, err := stager.StageFile(context.Background(), "pr_A", jpg, "")
	if err != nil {
		t.Fatalf("StageFile A2: %v", err)
	}
	b1, err := stager.StageFile(context.Background(), "pr_B", jpg, "")
	if err != nil {
		t.Fatalf("StageFile B1: %v", err)
	}

	listA, err := stager.List(context.Background(), "pr_A")
	if err != nil {
		t.Fatalf("List A: %v", err)
	}
	if len(listA) != 2 || listA[0].ID != a1.ID || listA[1].ID != a2.ID {
		t.Fatalf("List A = %+v, want [%s, %s]", listA, a1.ID, a2.ID)
	}

	// Principal A cannot Get or Release Principal B's media.
	if _, err := stager.Get(context.Background(), "pr_A", b1.ID); err == nil {
		t.Fatalf("Get cross-principal succeeded, want not_found")
	}
	err = stager.Release(context.Background(), "pr_A", b1.ID)
	de, ok := errs.As(err)
	if !ok || de.Code != errs.CodeNotFound {
		t.Fatalf("Release cross-principal = %v, want not_found", err)
	}
	if _, stillThere := mem.Objects()[b1.Key]; !stillThere {
		t.Fatalf("B's object was deleted by A's rejected Release")
	}
}

// T-06-06-2
// FR-055 AC1
func TestMedia_ReleaseIdempotent(t *testing.T) {
	testkit.NoNetwork(t)

	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	ids := testkit.SeqIDGen()
	mem := NewMemHost("https://mem.media.test", clk)
	prober := NewProber(mem.RoundTripper(), clk)
	stager := NewStager(db.DB, mem, prober, nil, clk, ids)

	jpg := filepath.Join("..", "..", "testdata", "fixtures", "media", "ok_640x480.jpg")
	m, err := stager.StageFile(context.Background(), "pr_A", jpg, "")
	if err != nil {
		t.Fatalf("StageFile: %v", err)
	}

	if err := stager.Release(context.Background(), "pr_A", m.ID); err != nil {
		t.Fatalf("Release 1: %v", err)
	}
	if err := stager.Release(context.Background(), "pr_A", m.ID); err != nil {
		t.Fatalf("Release 2 (idempotent): %v", err)
	}

	released := mem.Released()
	if len(released) != 1 || released[0] != m.Key {
		t.Fatalf("MemHost.Released() = %v, want [%s]", released, m.Key)
	}

	items, err := stager.List(context.Background(), "pr_A")
	if err != nil || len(items) != 1 {
		t.Fatalf("List = (%+v, %v)", items, err)
	}
	if items[0].State != StateReleased || items[0].URL != "" {
		t.Fatalf("released item = %+v, want state=released url=\"\"", items[0])
	}
}

// T-06-06-3
// FR-055 AC1
func TestMedia_ReleaseAttachedToLiveOp_Conflict(t *testing.T) {
	testkit.NoNetwork(t)

	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	ids := testkit.SeqIDGen()
	mem := NewMemHost("https://mem.media.test", clk)
	prober := NewProber(mem.RoundTripper(), clk)
	stager := NewStager(db.DB, mem, prober, nil, clk, ids)

	if err := db.Operations().Insert(context.Background(), domain.Operation{
		ID:          "op_live_1",
		PrincipalID: "pr_A",
		AccountID:   "acc_1",
		Kind:        "threads_post",
		Phase:       domain.APPROVED,
		CreatedAt:   testkit.T0,
		UpdatedAt:   testkit.T0,
	}); err != nil {
		t.Fatalf("Operations.Insert: %v", err)
	}

	jpg := filepath.Join("..", "..", "testdata", "fixtures", "media", "ok_640x480.jpg")
	m, err := stager.StageFile(context.Background(), "pr_A", jpg, "")
	if err != nil {
		t.Fatalf("StageFile: %v", err)
	}
	if err := stager.Attach(context.Background(), "pr_A", m.ID, "op_live_1"); err != nil {
		t.Fatalf("Attach: %v", err)
	}

	err = stager.Release(context.Background(), "pr_A", m.ID)
	de, ok := errs.As(err)
	if !ok || de.Code != errs.CodeConflict || de.Details["op_id"] != "op_live_1" {
		t.Fatalf("Release attached live op = %v, want conflict{op_id=op_live_1}", err)
	}
}

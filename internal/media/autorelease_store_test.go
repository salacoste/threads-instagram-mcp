package media

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-06-06-4
// FR-055 AC2
func TestAutoRelease_DelayBoundaryAfterPublished(t *testing.T) {
	testkit.NoNetwork(t)

	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	ids := testkit.SeqIDGen()
	mem := NewMemHost("https://mem.media.test", clk)
	prober := NewProber(mem.RoundTripper(), clk)
	stager := NewStager(db.DB, mem, prober, nil, clk, ids)

	jpg := filepath.Join("..", "..", "testdata", "fixtures", "media", "ok_640x480.jpg")
	m1, err := stager.StageFile(context.Background(), "pr_A", jpg, "")
	if err != nil {
		t.Fatalf("StageFile m1: %v", err)
	}
	// MarkPublished path (NFR-COMP-2).
	if err := stager.MarkPublished(context.Background(), m1.ID, testkit.T0); err != nil {
		t.Fatalf("MarkPublished: %v", err)
	}

	// Attached op in PUBLISHED phase path.
	if err := db.Operations().Insert(context.Background(), domain.Operation{
		ID:          "op_pub",
		PrincipalID: "pr_A",
		AccountID:   "acc_1",
		Kind:        "threads_post",
		Phase:       domain.PUBLISHED,
		CreatedAt:   testkit.T0,
		UpdatedAt:   testkit.T0,
	}); err != nil {
		t.Fatalf("Insert op: %v", err)
	}
	m2, err := stager.StageFile(context.Background(), "pr_A", jpg, "")
	if err != nil {
		t.Fatalf("StageFile m2: %v", err)
	}
	if err := stager.Attach(context.Background(), "pr_A", m2.ID, "op_pub"); err != nil {
		t.Fatalf("Attach: %v", err)
	}

	// At T0 + 9m59s -> nothing released.
	clk.Advance(9*time.Minute + 59*time.Second)
	n, err := stager.AutoReleaseDue(context.Background())
	if err != nil || n != 0 {
		t.Fatalf("AutoReleaseDue at T0+9m59s = (%d, %v), want (0, nil)", n, err)
	}

	// At T0 + 10m00s -> both released!
	clk.Advance(time.Second)
	n, err = stager.AutoReleaseDue(context.Background())
	if err != nil || n != 2 {
		t.Fatalf("AutoReleaseDue at T0+10m = (%d, %v), want (2, nil)", n, err)
	}
	if len(mem.Objects()) != 0 {
		t.Fatalf("expected all objects released, still have %d", len(mem.Objects()))
	}
}

// T-06-06-5
// FR-055 AC2
func TestAutoRelease_TerminalPhasesOnly(t *testing.T) {
	testkit.NoNetwork(t)

	cases := []struct {
		phase       domain.Phase
		wantRelease bool
	}{
		{domain.PUBLISHED, true},
		{domain.FAILED, true},
		{domain.CANCELLED, true},
		{domain.EXPIRED, true},
		{domain.OUTCOME_UNKNOWN, false},
		{domain.PUBLISHING, false},
	}

	jpg := filepath.Join("..", "..", "testdata", "fixtures", "media", "ok_640x480.jpg")
	for _, tc := range cases {
		t.Run(string(tc.phase), func(t *testing.T) {
			db := testkit.NewDB(t)
			clk := testkit.FixedClock(testkit.T0)
			ids := testkit.SeqIDGen()
			mem := NewMemHost("https://mem.media.test", clk)
			stager := NewStager(db.DB, mem, NewProber(mem.RoundTripper(), clk), nil, clk, ids)

			opID := "op_" + string(tc.phase)
			if err := db.Operations().Insert(context.Background(), domain.Operation{
				ID:          opID,
				PrincipalID: "pr_A",
				AccountID:   "acc_1",
				Kind:        "threads_post",
				Phase:       tc.phase,
				CreatedAt:   testkit.T0,
				UpdatedAt:   testkit.T0,
			}); err != nil {
				t.Fatalf("Insert op: %v", err)
			}
			m, err := stager.StageFile(context.Background(), "pr_A", jpg, "")
			if err != nil {
				t.Fatalf("StageFile: %v", err)
			}
			if err := stager.Attach(context.Background(), "pr_A", m.ID, opID); err != nil {
				t.Fatalf("Attach: %v", err)
			}

			// Even well past expires_at, OUTCOME_UNKNOWN and PUBLISHING must NEVER be auto-released.
			clk.Advance(2 * time.Hour)
			n, err := stager.AutoReleaseDue(context.Background())
			if err != nil {
				t.Fatalf("AutoReleaseDue: %v", err)
			}
			gotReleased := n == 1
			if gotReleased != tc.wantRelease {
				t.Fatalf("phase %s: released=%v, want %v", tc.phase, gotReleased, tc.wantRelease)
			}
		})
	}
}

// T-06-06-6
// NFR-COMP-2
func TestAutoRelease_ExpiredUnattached(t *testing.T) {
	testkit.NoNetwork(t)

	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	ids := testkit.SeqIDGen()
	mem := NewMemHost("https://mem.media.test", clk)
	stager := NewStager(db.DB, mem, NewProber(mem.RoundTripper(), clk), nil, clk, ids)

	jpg := filepath.Join("..", "..", "testdata", "fixtures", "media", "ok_640x480.jpg")
	m, err := stager.StageFile(context.Background(), "pr_A", jpg, "")
	if err != nil {
		t.Fatalf("StageFile: %v", err)
	}

	clk.Advance(59*time.Minute + 59*time.Second)
	n, err := stager.AutoReleaseDue(context.Background())
	if err != nil || n != 0 {
		t.Fatalf("before expiry: (%d, %v), want (0, nil)", n, err)
	}

	clk.Advance(time.Second) // T0 + 1h
	n, err = stager.AutoReleaseDue(context.Background())
	if err != nil || n != 1 {
		t.Fatalf("at expiry: (%d, %v), want (1, nil)", n, err)
	}
	got, err := stager.Get(context.Background(), "pr_A", m.ID)
	if err != nil || got.State != StateReleased || got.URL != "" {
		t.Fatalf("Get after expiry = (%+v, %v), want released", got, err)
	}
}

// T-06-06-8
// FR-055 AC2
func TestAutoRelease_RetriesAfterHostFailure(t *testing.T) {
	testkit.NoNetwork(t)

	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	ids := testkit.SeqIDGen()
	mem := NewMemHost("https://mem.media.test", clk)
	stager := NewStager(db.DB, mem, NewProber(mem.RoundTripper(), clk), nil, clk, ids)
	loop := NewAutoReleaser(stager, clk, time.Minute)

	jpg := filepath.Join("..", "..", "testdata", "fixtures", "media", "ok_640x480.jpg")
	m, err := stager.StageFile(context.Background(), "pr_A", jpg, "")
	if err != nil {
		t.Fatalf("StageFile: %v", err)
	}

	clk.Advance(time.Hour)
	mem.FailNext(errors.New("transient s3 error"))

	// First tick fails -> row stays staged.
	n, err := loop.RunOnce(context.Background())
	if err == nil || n != 0 {
		t.Fatalf("1st RunOnce = (%d, %v), want (0, error)", n, err)
	}
	got, err := stager.Get(context.Background(), "pr_A", m.ID)
	if err != nil || got.State != StateStaged {
		t.Fatalf("row state after failed delete = %+v, want staged", got)
	}

	// Next tick succeeds -> row becomes released.
	n, err = loop.RunOnce(context.Background())
	if err != nil || n != 1 {
		t.Fatalf("2nd RunOnce = (%d, %v), want (1, nil)", n, err)
	}
	got, err = stager.Get(context.Background(), "pr_A", m.ID)
	if err != nil || got.State != StateReleased {
		t.Fatalf("row state after retry = %+v, want released", got)
	}
}

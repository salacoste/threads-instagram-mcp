package testkit_test

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-01-08-3
// FR-007 AC2
func TestNewDB_IsolatedAndCleanedUp(t *testing.T) {
	ctx := context.Background()
	urls := make(chan string, 2)
	paths := make(chan string, 2)
	inserted := make(chan struct{}) // closed when the first test has inserted
	finished := make(chan struct{}) // closed when the second test has checked isolation

	// Parent subtest group: both children run in parallel, then the group ends,
	// which triggers the children's cleanups before we check the files.
	t.Run("group", func(t *testing.T) {
		t.Run("inserts", func(t *testing.T) {
			t.Parallel()
			db := testkit.NewDB(t)
			urls <- db.URL()
			if db.Path() != "" {
				paths <- db.Path()
			}
			op := domain.Operation{
				ID: "op_0001", PrincipalID: "pr_1", AccountID: "acc_1", Kind: "post",
				Phase: domain.PREPARED, Version: 1, CreatedAt: testkit.T0, UpdatedAt: testkit.T0,
			}
			if err := db.Operations().Insert(ctx, op); err != nil {
				t.Fatalf("Insert() = %v", err)
			}
			close(inserted)
			<-finished
			if _, err := db.Operations().Get(ctx, "op_0001"); err != nil {
				t.Fatalf("Get(op_0001) in own DB = %v, want nil", err)
			}
		})
		t.Run("observes", func(t *testing.T) {
			t.Parallel()
			db := testkit.NewDB(t)
			urls <- db.URL()
			if db.Path() != "" {
				paths <- db.Path()
			}
			defer close(finished)
			<-inserted
			if _, err := db.Operations().Get(ctx, "op_0001"); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("Get(op_0001) in a second DB = %v, want store.ErrNotFound: databases are not isolated", err)
			}
		})
	})

	close(urls)
	close(paths)
	var gotURLs []string
	for u := range urls {
		gotURLs = append(gotURLs, u)
	}
	if len(gotURLs) != 2 {
		t.Fatalf("collected %d db URLs, want 2", len(gotURLs))
	}
	if gotURLs[0] == gotURLs[1] {
		t.Fatalf("both tests share one database URL %q", gotURLs[0])
	}
	for p := range paths {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("database file %q still exists after its test ended (stat err = %v)", p, err)
		}
	}
}

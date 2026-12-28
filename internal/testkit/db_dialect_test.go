package testkit_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

type recordingTB struct {
	testing.TB
	mu       sync.Mutex
	fatalMsg string
	fatals   int
	skipped  bool
	cleanups []func()
}

func (r *recordingTB) Helper() {}

func (r *recordingTB) Name() string { return "TestRecording" }

func (r *recordingTB) Fatalf(format string, args ...any) {
	r.mu.Lock()
	r.fatalMsg = fmt.Sprintf(format, args...)
	r.fatals++
	r.mu.Unlock()
	runtime.Goexit()
}

func (r *recordingTB) Fatal(args ...any) {
	r.mu.Lock()
	r.fatalMsg = fmt.Sprint(args...)
	r.fatals++
	r.mu.Unlock()
	runtime.Goexit()
}

func (r *recordingTB) Skip(args ...any) {
	r.mu.Lock()
	r.skipped = true
	r.mu.Unlock()
	runtime.Goexit()
}

func (r *recordingTB) Skipf(format string, args ...any) {
	r.mu.Lock()
	r.skipped = true
	r.mu.Unlock()
	runtime.Goexit()
}

func (r *recordingTB) SkipNow() {
	r.mu.Lock()
	r.skipped = true
	r.mu.Unlock()
	runtime.Goexit()
}

func (r *recordingTB) Cleanup(f func()) {
	r.mu.Lock()
	r.cleanups = append(r.cleanups, f)
	r.mu.Unlock()
}

type fakeContainerProvider struct {
	dsn string
	err error
}

func (f fakeContainerProvider) PostgresAdminDSN(context.Context) (string, func(), error) {
	return f.dsn, nil, f.err
}

// T-18-01-1
// FR-120 AC1
func TestNewDB_DialectSelection(t *testing.T) {
	t.Run("unset-sqlite", func(t *testing.T) {
		t.Setenv(testkit.TestDBEnv, "")
		if got := testkit.Dialect(); got != "sqlite" {
			t.Fatalf("Dialect() = %q, want %q", got, "sqlite")
		}
		db := testkit.NewDB(t)
		if !strings.HasPrefix(db.URL(), "sqlite://") {
			t.Fatalf("db.URL() = %q, want sqlite:// prefix", db.URL())
		}
		if got := testkit.DBURL(t); !strings.HasPrefix(got, "sqlite://") {
			t.Fatalf("DBURL(t) = %q, want sqlite:// prefix", got)
		}
	})

	t.Run("sqlite", func(t *testing.T) {
		t.Setenv(testkit.TestDBEnv, "sqlite")
		if got := testkit.Dialect(); got != "sqlite" {
			t.Fatalf("Dialect() = %q, want %q", got, "sqlite")
		}
		db := testkit.NewDB(t)
		if !strings.HasPrefix(db.URL(), "sqlite://") {
			t.Fatalf("db.URL() = %q, want sqlite:// prefix", db.URL())
		}
	})

	t.Run("pg-reports-postgres", func(t *testing.T) {
		t.Setenv(testkit.TestDBEnv, "pg")
		if got := testkit.Dialect(); got != "postgres" {
			t.Fatalf("Dialect() = %q, want %q", got, "postgres")
		}
		for _, in := range []string{"pg", "postgres"} {
			got, err := testkit.ParseDialect(in)
			if err != nil {
				t.Fatalf("ParseDialect(%q) error = %v", in, err)
			}
			if got != "postgres" {
				t.Fatalf("ParseDialect(%q) = %q, want %q", in, got, "postgres")
			}
		}
	})

	t.Run("mysql-unsupported", func(t *testing.T) {
		_, err := testkit.ParseDialect("mysql")
		if err == nil {
			t.Fatal("ParseDialect(\"mysql\") = nil, want error")
		}
		const wantMsg = `unsupported THREADS_INSTAGRAM_MCP_TEST_DB "mysql"`
		if !strings.Contains(err.Error(), wantMsg) {
			t.Fatalf("ParseDialect(\"mysql\") error = %q, want substring %q", err.Error(), wantMsg)
		}

		t.Setenv(testkit.TestDBEnv, "mysql")
		rec := &recordingTB{TB: t}
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = testkit.NewDB(rec)
		}()
		<-done

		if rec.skipped {
			t.Fatal("NewDB skipped instead of failing on unsupported dialect")
		}
		if rec.fatals != 1 {
			t.Fatalf("NewDB fatals = %d, want 1", rec.fatals)
		}
		if !strings.Contains(rec.fatalMsg, wantMsg) {
			t.Fatalf("NewDB fatal message = %q, want substring %q", rec.fatalMsg, wantMsg)
		}
	})
}

// T-18-01-2
// FR-120 AC1
func TestNewDB_PerTestIsolation(t *testing.T) {
	ctx := context.Background()
	dialect := testkit.Dialect()
	urls := make(chan string, 2)
	paths := make(chan string, 2)
	inserted := make(chan struct{})
	finished := make(chan struct{})

	insertSQL := `INSERT INTO principals (id, kind, subject, created_at) VALUES (?, ?, ?, ?)`
	countSQL := `SELECT COUNT(*) FROM principals WHERE id = ?`
	if dialect == "postgres" {
		insertSQL = `INSERT INTO principals (id, kind, subject, created_at) VALUES ($1, $2, $3, $4)`
		countSQL = `SELECT COUNT(*) FROM principals WHERE id = $1`
	}

	t.Run("group", func(t *testing.T) {
		t.Run("inserts", func(t *testing.T) {
			t.Parallel()
			db := testkit.NewDB(t)
			urls <- db.URL()
			if db.Path() != "" {
				paths <- db.Path()
			}
			if _, err := db.SQL().ExecContext(ctx, insertSQL, "pr_iso_1", "local", "alice", testkit.T0.Format("2006-01-02T15:04:05Z")); err != nil {
				t.Fatalf("insert principal = %v", err)
			}
			close(inserted)
			<-finished
			var count int
			if err := db.SQL().QueryRowContext(ctx, countSQL, "pr_iso_1").Scan(&count); err != nil {
				t.Fatalf("query own principal = %v", err)
			}
			if count != 1 {
				t.Fatalf("own principal count = %d, want 1", count)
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
			var count int
			if err := db.SQL().QueryRowContext(ctx, countSQL, "pr_iso_1").Scan(&count); err != nil {
				t.Fatalf("query isolated principal = %v", err)
			}
			if count != 0 {
				t.Fatalf("principal count in second DB = %d, want 0 (databases not isolated)", count)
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

	if dialect == "sqlite" {
		for p := range paths {
			if _, err := os.Stat(p); !os.IsNotExist(err) {
				t.Errorf("database file %q still exists after test cleanup (stat err = %v)", p, err)
			}
		}
		return
	}

	// On postgres, verify both per-test databases were dropped via pg_database.
	for _, raw := range gotURLs {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("url.Parse(%q) = %v", raw, err)
		}
		dbName := strings.TrimPrefix(u.Path, "/")
		u.Path = "/postgres"
		adminDB, err := sql.Open("pgx", u.String())
		if err != nil {
			t.Fatalf("sql.Open(pgx admin) = %v", err)
		}
		var count int
		err = adminDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM pg_database WHERE datname = $1`, dbName).Scan(&count)
		_ = adminDB.Close()
		if err != nil {
			t.Fatalf("query pg_database for %q = %v", dbName, err)
		}
		if count != 0 {
			t.Errorf("postgres database %q still exists in pg_database after test cleanup", dbName)
		}
	}
}

// T-18-01-3
// FR-120 AC1
func TestNewDB_PgWithoutDockerFails(t *testing.T) {
	t.Setenv(testkit.TestDBEnv, "pg")
	t.Setenv("THREADS_INSTAGRAM_MCP_TEST_PG_DSN", "")

	rec := &recordingTB{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = testkit.NewDBWith(rec, testkit.WithContainerProvider(fakeContainerProvider{
			err: testkit.ErrDockerUnavailable,
		}))
	}()
	<-done

	if rec.skipped {
		t.Fatal("NewDBWith skipped instead of failing when Docker is unavailable")
	}
	if rec.fatals != 1 {
		t.Fatalf("NewDBWith fatals = %d, want 1", rec.fatals)
	}
	const want = "testkit: THREADS_INSTAGRAM_MCP_TEST_DB=pg but Docker is unavailable"
	if !strings.Contains(rec.fatalMsg, want) {
		t.Fatalf("NewDBWith fatal message = %q, want %q", rec.fatalMsg, want)
	}
}

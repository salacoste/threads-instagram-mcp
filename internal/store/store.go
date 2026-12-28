// Package store is the SQLite/Postgres-backed storage layer (Open, Migrate, Operations, Tx).
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
)

const (
	dialectSQLite   = "sqlite"
	dialectPostgres = "postgres"
)

// ErrConflict is returned by Operations.Transition when the CAS on (phase, version) fails.
var ErrConflict = errors.New("store: conflict")

// ErrNotFound is returned when a row does not exist.
var ErrNotFound = errors.New("store: not found")

// Option configures Open.
type Option func(*options)

type options struct {
	clock        clock.Clock
	beforeCommit []func() error
}

// WithClock sets the clock used for updated_at and event timestamps.
func WithClock(c clock.Clock) Option { return func(o *options) { o.clock = c } }

// WithBeforeCommit sets a hook that runs before every commit; a non-nil error aborts the commit.
// testkit.DB.FailNextCommit is built on it.
func WithBeforeCommit(fn func() error) Option {
	return func(o *options) {
		if fn != nil {
			o.beforeCommit = append(o.beforeCommit, fn)
		}
	}
}

// DB is an open SQLite or Postgres database.
type DB struct {
	sqlDB        *sql.DB
	dialect      string
	clk          clock.Clock
	beforeCommit []func() error
}

// Open opens the database at dsn. postgres:// and postgresql:// URLs open via the portable
// pgx driver; sqlite://, sqlite:, file:, :memory:, and plain paths open SQLite with WAL,
// busy_timeout=5000, and foreign keys enabled.
func Open(ctx context.Context, dsn string, opts ...Option) (*DB, error) {
	var cfg options
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	raw := strings.TrimSpace(dsn)
	lower := strings.ToLower(raw)

	if strings.HasPrefix(lower, "postgres://") || strings.HasPrefix(lower, "postgresql://") {
		sqlDB, err := sql.Open(pgPortableDriverName, raw)
		if err != nil {
			return nil, fmt.Errorf("store: open postgres: %w", err)
		}
		if err := sqlDB.PingContext(ctx); err != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("store: ping postgres: %w", err)
		}
		return &DB{
			sqlDB:        sqlDB,
			dialect:      dialectPostgres,
			clk:          cfg.clock,
			beforeCommit: cfg.beforeCommit,
		}, nil
	}

	sqliteTarget := raw
	switch {
	case strings.HasPrefix(lower, "sqlite://"):
		sqliteTarget = raw[len("sqlite://"):]
	case strings.HasPrefix(lower, "sqlite:"):
		sqliteTarget = raw[len("sqlite:"):]
	}

	fullDSN := withSQLitePragmas(sqliteTarget)
	sqlDB, err := sql.Open("sqlite", fullDSN)
	if err != nil {
		return nil, fmt.Errorf("store: open sqlite: %w", err)
	}

	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("store: ping sqlite: %w", err)
	}

	// Enable WAL mode persistently on the database file.
	if _, err := sqlDB.ExecContext(ctx, `PRAGMA journal_mode=WAL`); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("store: set journal_mode=WAL: %w", err)
	}

	return &DB{
		sqlDB:        sqlDB,
		dialect:      dialectSQLite,
		clk:          cfg.clock,
		beforeCommit: cfg.beforeCommit,
	}, nil
}

func withSQLitePragmas(dsn string) string {
	params := "_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)&_txlock=immediate"
	if strings.Contains(dsn, "?") {
		return dsn + "&" + params
	}
	return dsn + "?" + params
}

// Migrate applies every goose migration for db's dialect; running it again is a no-op.
func Migrate(ctx context.Context, db *DB) error {
	if db == nil || db.sqlDB == nil {
		return errors.New("store: nil db")
	}

	var (
		sub     fs.FS
		dialect goose.Dialect
		err     error
	)
	if db.Dialect() == dialectPostgres {
		sub, err = fs.Sub(pgMigrationsFS, "migrations/postgres")
		dialect = goose.DialectPostgres
	} else {
		sub, err = fs.Sub(migrationsFS, "migrations")
		dialect = goose.DialectSQLite3
	}
	if err != nil {
		return fmt.Errorf("store: migrations fs: %w", err)
	}

	provider, err := goose.NewProvider(dialect, db.sqlDB, sub)
	if err != nil {
		return fmt.Errorf("store: goose provider: %w", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("store: goose up: %w", err)
	}
	return nil
}

// Dialect returns "sqlite" or "postgres".
func (db *DB) Dialect() string {
	if db == nil || db.dialect == "" {
		return dialectSQLite
	}
	return db.dialect
}

// SerializeWrite acquires a transaction-scoped write serialization lock for key on Postgres
// (via pg_advisory_xact_lock); on SQLite it is a no-op because _txlock=immediate already
// serializes writers.
func (db *DB) SerializeWrite(ctx context.Context, tx *sql.Tx, key string) error {
	if db == nil || tx == nil || db.Dialect() != dialectPostgres {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext(?))`, key); err != nil {
		return fmt.Errorf("store: serialize write %q: %w", key, err)
	}
	return nil
}

// Close closes the database.
func (db *DB) Close() error {
	if db == nil || db.sqlDB == nil {
		return nil
	}
	return db.sqlDB.Close()
}

// SQL returns the underlying *sql.DB (for raw queries in tests and for other repos).
func (db *DB) SQL() *sql.DB {
	return db.sqlDB
}

// Operations returns the operations repo.
func (db *DB) Operations() Operations {
	return &opsRepo{db: db}
}

// InTx runs fn in one transaction.
func (db *DB) InTx(ctx context.Context, fn func(Repos) error) error {
	tx, err := db.sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if err := fn(Repos{Operations: &opsRepo{db: db, tx: tx}}); err != nil {
		return err
	}

	for _, hook := range db.beforeCommit {
		if err := hook(); err != nil {
			return err
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit tx: %w", err)
	}
	committed = true
	return nil
}

func (db *DB) now() time.Time {
	if db.clk != nil {
		return db.clk.Now().UTC()
	}
	return time.Now().UTC()
}

// Repos is what a transaction exposes.
type Repos struct {
	Operations Operations
}

// Tx is the Tx port (architecture section 6).
type Tx interface {
	InTx(ctx context.Context, fn func(Repos) error) error
}

// OpPatch holds the fields a Transition may set. Zero values mean "leave unchanged".
type OpPatch struct {
	ConfirmChannel   string
	ApprovedBy       string
	ApprovedAt       time.Time
	ScheduledAt      time.Time
	ContainerIDsJSON string
	MediaID          string
	Permalink        string
	ErrorJSON        string
	Attempts         int
}

// Operations is the operations repo (architecture section 6).
type Operations interface {
	Insert(ctx context.Context, op domain.Operation) error
	Get(ctx context.Context, id string) (domain.Operation, error)
	// Transition is a CAS on (phase, version). It returns ErrConflict if phase != from.
	// On success it bumps version and appends one operation_events row in the same transaction.
	Transition(ctx context.Context, id string, from, to domain.Phase, patch OpPatch) error
	// ListStuck returns operations in any of phases whose updated_at is before olderThan, ordered by id.
	ListStuck(ctx context.Context, phases []domain.Phase, olderThan time.Time) ([]domain.Operation, error)
}

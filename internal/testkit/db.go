package testkit

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

// TestDBEnv selects the database backend used by testkit helpers ("sqlite" or "pg").
const TestDBEnv = "THREADS_INSTAGRAM_MCP_TEST_DB"

const testPGDSNEnv = "THREADS_INSTAGRAM_MCP_TEST_PG_DSN"

// ErrDockerUnavailable is returned when THREADS_INSTAGRAM_MCP_TEST_DB=pg and Docker is unreachable.
var ErrDockerUnavailable = errors.New("testkit: THREADS_INSTAGRAM_MCP_TEST_DB=pg but Docker is unavailable")

// errInjectedCommit is the error a commit returns after FailNextCommit.
var errInjectedCommit = errors.New("testkit: injected commit failure (FailNextCommit)")

// ContainerProvider supplies an admin Postgres DSN (and an optional cleanup callback) for tests.
type ContainerProvider interface {
	PostgresAdminDSN(ctx context.Context) (adminDSN string, cleanup func(), err error)
}

// DBOption configures NewDBWith.
type DBOption func(*dbOptions)

type dbOptions struct {
	storeOpts []store.Option
	provider  ContainerProvider
}

// WithStoreOptions passes store.Option values through to store.Open.
func WithStoreOptions(opts ...store.Option) DBOption {
	return func(o *dbOptions) {
		o.storeOpts = append(o.storeOpts, opts...)
	}
}

// WithContainerProvider overrides the ContainerProvider used when Dialect() is "postgres".
func WithContainerProvider(p ContainerProvider) DBOption {
	return func(o *dbOptions) {
		o.provider = p
	}
}

// ParseDialect validates and normalizes a THREADS_INSTAGRAM_MCP_TEST_DB value.
func ParseDialect(v string) (string, error) {
	switch v {
	case "", "sqlite":
		return "sqlite", nil
	case "pg", "postgres":
		return "postgres", nil
	default:
		return "", fmt.Errorf("unsupported %s %q", TestDBEnv, v)
	}
}

// Dialect returns the configured test database dialect ("sqlite" or "postgres").
// When THREADS_INSTAGRAM_MCP_TEST_DB is unset, it defaults to "sqlite".
func Dialect() string {
	d, err := ParseDialect(os.Getenv(TestDBEnv))
	if err != nil {
		return "sqlite"
	}
	return d
}

// DB is a per-test database with migrations applied. It embeds *store.DB.
type DB struct {
	*store.DB
	path       string
	url        string
	failCommit *atomic.Bool
}

// NewDB opens a fresh per-test database, applies migrations and cleans up after the test.
// opts are passed to store.Open; the commit hook that FailNextCommit relies on is added after them.
func NewDB(t testing.TB, opts ...store.Option) *DB {
	t.Helper()
	return NewDBWith(t, WithStoreOptions(opts...))
}

// NewDBWith opens a fresh per-test database configured with DBOption values.
func NewDBWith(t testing.TB, opts ...DBOption) *DB {
	t.Helper()
	var cfg dbOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	dialect, err := ParseDialect(os.Getenv(TestDBEnv))
	if err != nil {
		t.Fatalf("testkit.NewDB: %v", err)
		panic("unreachable")
	}

	fail := new(atomic.Bool)
	all := make([]store.Option, 0, len(cfg.storeOpts)+1)
	all = append(all, cfg.storeOpts...)
	all = append(all, store.WithBeforeCommit(func() error {
		if fail.CompareAndSwap(true, false) {
			return errInjectedCommit
		}
		return nil
	}))

	var path, openTarget, dbURL string
	switch dialect {
	case "sqlite":
		path = filepath.Join(t.TempDir(), "test.db") // TempDir removes the file (and -wal/-shm) on cleanup
		openTarget = path
		dbURL = sqliteURL(path)
	case "postgres":
		provider := cfg.provider
		if provider == nil {
			provider = dockerContainerProvider{}
		}
		dbURL = createTestPGDatabase(t, provider)
		if dbURL == "" {
			panic("unreachable")
		}
		openTarget = dbURL
	}

	ctx := context.Background()
	sdb, err := store.Open(ctx, openTarget, all...)
	if err != nil {
		t.Fatalf("testkit.NewDB: store.Open(%q) = %v", openTarget, err)
		panic("unreachable")
	}
	// Registered after TempDir / PG database drop cleanup, so Close runs first.
	t.Cleanup(func() {
		if err := sdb.Close(); err != nil {
			t.Errorf("testkit.NewDB: Close() = %v", err)
		}
	})
	if err := store.Migrate(ctx, sdb); err != nil {
		t.Fatalf("testkit.NewDB: store.Migrate() = %v", err)
		panic("unreachable")
	}
	return &DB{DB: sdb, path: path, url: dbURL, failCommit: fail}
}

// DBURL returns the DSN of a fresh per-test database ("sqlite:///..." or "postgres://...")
// without opening a store.DB in-process. L5 tests pass it to built binaries via --db.
func DBURL(t testing.TB) string {
	t.Helper()
	dialect, err := ParseDialect(os.Getenv(TestDBEnv))
	if err != nil {
		t.Fatalf("testkit.DBURL: %v", err)
		return ""
	}
	if dialect == "sqlite" {
		return sqliteURL(filepath.Join(t.TempDir(), "test.db"))
	}
	return createTestPGDatabase(t, dockerContainerProvider{})
}

// Path returns the SQLite database file path (empty on postgres).
func (d *DB) Path() string { return d.path }

// URL returns the database URL ("sqlite:///..." or "postgres://...").
func (d *DB) URL() string { return d.url }

// FailNextCommit makes the next commit fail with an error. Later commits succeed again.
func (d *DB) FailNextCommit() { d.failCommit.Store(true) }

// RawStorageBytes returns the persisted storage bytes of db so plaintext-leak and
// marker-secret tests inspect both SQLite and Postgres identically.
// On SQLite it checkpoints the WAL and reads the database file; on Postgres it dumps
// every table in schema "public" via row_to_json and decodes any \x-prefixed hex bytea values.
func RawStorageBytes(t testing.TB, db *DB) []byte {
	t.Helper()
	if db == nil {
		t.Fatal("testkit.RawStorageBytes: db is nil")
		return nil
	}

	ctx := context.Background()
	if db.Dialect() == "sqlite" {
		if _, err := db.SQL().ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
			t.Fatalf("testkit.RawStorageBytes: wal_checkpoint: %v", err)
		}
		raw, err := os.ReadFile(db.Path())
		if err != nil {
			t.Fatalf("testkit.RawStorageBytes: ReadFile(%s): %v", db.Path(), err)
		}
		return raw
	}

	rows, err := db.SQL().QueryContext(ctx, `SELECT tablename FROM pg_tables WHERE schemaname = 'public' ORDER BY tablename`)
	if err != nil {
		t.Fatalf("testkit.RawStorageBytes: list public tables: %v", err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			_ = rows.Close()
			t.Fatalf("testkit.RawStorageBytes: scan table name: %v", err)
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		t.Fatalf("testkit.RawStorageBytes: iterate tables: %v", err)
	}
	if err := rows.Close(); err != nil {
		t.Fatalf("testkit.RawStorageBytes: close tables rows: %v", err)
	}

	var buf bytes.Buffer
	for _, tbl := range tables {
		quoted := `"` + strings.ReplaceAll(tbl, `"`, `""`) + `"`
		rRows, err := db.SQL().QueryContext(ctx, fmt.Sprintf(`SELECT row_to_json(t)::text FROM %s t`, quoted))
		if err != nil {
			t.Fatalf("testkit.RawStorageBytes: dump %s: %v", tbl, err)
		}
		for rRows.Next() {
			var line string
			if err := rRows.Scan(&line); err != nil {
				_ = rRows.Close()
				t.Fatalf("testkit.RawStorageBytes: scan row from %s: %v", tbl, err)
			}
			buf.WriteString(line)
			buf.WriteByte('\n')
			appendDecodedPGValues(&buf, line)
		}
		if err := rRows.Err(); err != nil {
			_ = rRows.Close()
			t.Fatalf("testkit.RawStorageBytes: iterate rows of %s: %v", tbl, err)
		}
		if err := rRows.Close(); err != nil {
			t.Fatalf("testkit.RawStorageBytes: close rows of %s: %v", tbl, err)
		}
	}
	return buf.Bytes()
}

func appendDecodedPGValues(buf *bytes.Buffer, rowJSON string) {
	var fields map[string]any
	if err := json.Unmarshal([]byte(rowJSON), &fields); err != nil {
		return
	}
	for _, v := range fields {
		s, ok := v.(string)
		if !ok {
			continue
		}
		buf.WriteString(s)
		buf.WriteByte('\n')
		if !strings.HasPrefix(s, `\x`) {
			continue
		}
		rawHex := s[2:]
		if len(rawHex) == 0 || len(rawHex)%2 != 0 {
			continue
		}
		decoded, err := hex.DecodeString(rawHex)
		if err != nil {
			continue
		}
		buf.Write(decoded)
		buf.WriteByte('\n')
	}
}

func sqliteURL(path string) string {
	return (&url.URL{Scheme: "sqlite", Path: filepath.ToSlash(path)}).String()
}

type dockerContainerProvider struct{}

var (
	pgOnce     sync.Once
	pgAdminDSN string
	pgOnceErr  error
)

func (dockerContainerProvider) PostgresAdminDSN(ctx context.Context) (string, func(), error) {
	if dsn := strings.TrimSpace(os.Getenv(testPGDSNEnv)); dsn != "" {
		return dsn, nil, nil
	}
	pgOnce.Do(func() {
		pgAdminDSN, pgOnceErr = startSharedPostgresContainer(ctx)
	})
	return pgAdminDSN, nil, pgOnceErr
}

func startSharedPostgresContainer(ctx context.Context) (string, error) {
	dockerBin, err := exec.LookPath("docker")
	if err != nil {
		return "", ErrDockerUnavailable
	}
	infoCtx, cancelInfo := context.WithTimeout(ctx, 10*time.Second)
	defer cancelInfo()
	if err := exec.CommandContext(infoCtx, dockerBin, "info").Run(); err != nil {
		return "", ErrDockerUnavailable
	}

	runCtx, cancelRun := context.WithTimeout(ctx, 60*time.Second)
	defer cancelRun()
	runCmd := exec.CommandContext(runCtx, dockerBin,
		"run", "-d", "--rm",
		"--label", "threads-instagram-mcp-testkit=pg",
		"-e", "POSTGRES_USER=postgres",
		"-e", "POSTGRES_PASSWORD=postgres",
		"-e", "POSTGRES_DB=postgres",
		"-p", "127.0.0.1:0:5432",
		"postgres:17-alpine",
	)
	out, err := runCmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("docker run postgres:17-alpine: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	containerID := strings.TrimSpace(string(out))

	portOut, err := exec.CommandContext(runCtx, dockerBin, "port", containerID, "5432/tcp").CombinedOutput()
	if err != nil {
		_ = exec.Command(dockerBin, "rm", "-f", containerID).Run()
		return "", fmt.Errorf("docker port %s: %w (%s)", containerID, err, strings.TrimSpace(string(portOut)))
	}
	port, err := parseMappedPort(string(portOut))
	if err != nil {
		_ = exec.Command(dockerBin, "rm", "-f", containerID).Run()
		return "", err
	}

	adminDSN := fmt.Sprintf("postgres://postgres:postgres@127.0.0.1:%s/postgres?sslmode=disable", port)
	if err := waitForPostgres(ctx, dockerBin, containerID, adminDSN); err != nil {
		_ = exec.Command(dockerBin, "rm", "-f", containerID).Run()
		return "", err
	}
	return adminDSN, nil
}

func parseMappedPort(out string) (string, error) {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		host, port, err := net.SplitHostPort(line)
		if err != nil {
			continue
		}
		if host == "127.0.0.1" || host == "0.0.0.0" {
			return port, nil
		}
	}
	return "", fmt.Errorf("unexpected docker port output %q", strings.TrimSpace(out))
}

func waitForPostgres(ctx context.Context, dockerBin, containerID, adminDSN string) error {
	deadline := time.Now().Add(30 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		readyCmd := exec.CommandContext(pingCtx, dockerBin, "exec", containerID, "pg_isready", "-U", "postgres")
		if err := readyCmd.Run(); err != nil {
			cancel()
			lastErr = err
			time.Sleep(150 * time.Millisecond)
			continue
		}
		db, err := sql.Open("pgx", adminDSN)
		if err != nil {
			cancel()
			lastErr = err
			time.Sleep(150 * time.Millisecond)
			continue
		}
		err = db.PingContext(pingCtx)
		_ = db.Close()
		cancel()
		if err == nil {
			return nil
		}
		lastErr = err
		time.Sleep(150 * time.Millisecond)
	}
	return fmt.Errorf("postgres container %s did not become ready: %w", containerID, lastErr)
}

func createTestPGDatabase(t testing.TB, provider ContainerProvider) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	adminDSN, cleanup, err := provider.PostgresAdminDSN(ctx)
	if err != nil {
		if errors.Is(err, ErrDockerUnavailable) {
			t.Fatalf("%v", ErrDockerUnavailable)
			return ""
		}
		t.Fatalf("testkit: postgres container: %v", err)
		return ""
	}

	dbName, err := uniquePGDBName(t.Name())
	if err != nil {
		if cleanup != nil {
			cleanup()
		}
		t.Fatalf("testkit: generate database name: %v", err)
		return ""
	}

	adminDB, err := sql.Open("pgx", adminDSN)
	if err != nil {
		if cleanup != nil {
			cleanup()
		}
		t.Fatalf("testkit: open admin postgres: %v", err)
		return ""
	}
	_, createErr := adminDB.ExecContext(ctx, `CREATE DATABASE "`+dbName+`"`)
	_ = adminDB.Close()
	if createErr != nil {
		if cleanup != nil {
			cleanup()
		}
		t.Fatalf("testkit: create database %s: %v", dbName, createErr)
		return ""
	}

	t.Cleanup(func() {
		dropCtx, cancelDrop := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancelDrop()
		db, err := sql.Open("pgx", adminDSN)
		if err != nil {
			t.Errorf("testkit: open admin postgres for drop: %v", err)
		} else {
			if _, err := db.ExecContext(dropCtx, `DROP DATABASE IF EXISTS "`+dbName+`" WITH (FORCE)`); err != nil {
				t.Errorf("testkit: drop database %s: %v", dbName, err)
			}
			_ = db.Close()
		}
		if cleanup != nil {
			cleanup()
		}
	})

	u, err := url.Parse(adminDSN)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatalf("testkit: invalid postgres admin DSN %q", adminDSN)
		return ""
	}
	u.Path = "/" + dbName
	return u.String()
}

func uniquePGDBName(testName string) (string, error) {
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s-%x", testName, rnd)))
	return "t_" + hex.EncodeToString(sum[:8]), nil
}

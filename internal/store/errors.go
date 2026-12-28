package store

import (
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// ErrBusy is returned when the database reports a transient lock/busy/serialization conflict
// (SQLite SQLITE_BUSY / SQLITE_LOCKED or Postgres SQLSTATE 40001 / 40P01).
var ErrBusy = errors.New("store: busy")

const (
	pgCodeSerializationFailure = "40001"
	pgCodeDeadlockDetected     = "40P01"

	sqliteCodeBusy   = 5
	sqliteCodeLocked = 6
)

// IsRetryable reports whether err is a transient concurrency error that callers may retry
// (ErrBusy, Postgres SQLSTATE 40001 / 40P01, or SQLite SQLITE_BUSY / SQLITE_LOCKED).
func IsRetryable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrBusy) {
		return true
	}

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr != nil {
		if pgErr.Code == pgCodeSerializationFailure || pgErr.Code == pgCodeDeadlockDetected {
			return true
		}
	}

	var coded interface{ Code() int }
	if errors.As(err, &coded) && coded != nil {
		primary := coded.Code() & 0xff
		if primary == sqliteCodeBusy || primary == sqliteCodeLocked {
			return true
		}
	}

	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "sqlite_busy") ||
		strings.Contains(msg, "database is locked") ||
		strings.Contains(msg, "database table is locked") ||
		strings.Contains(msg, "sqlstate 40001") ||
		strings.Contains(msg, "sqlstate 40p01")
}

func wrapPGError(err error) error {
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr != nil {
		if pgErr.Code == pgCodeSerializationFailure || pgErr.Code == pgCodeDeadlockDetected {
			return fmt.Errorf("%w: %w", ErrBusy, err)
		}
	}
	return err
}

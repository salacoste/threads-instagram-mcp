package audit

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

// Option configures a Log.
type Option func(*Log)

// WithClock sets the clock used when Entry.At is zero.
func WithClock(c clock.Clock) Option {
	return func(l *Log) {
		l.clk = c
	}
}

// WithRegistry sets the SecretRegistry used to scrub Entry.Detail before hashing and storing.
func WithRegistry(reg *obs.SecretRegistry) Option {
	return func(l *Log) {
		l.reg = reg
	}
}

// Log appends hash-chained, redacted entries to the SQLite audit_log table.
type Log struct {
	db  *store.DB
	clk clock.Clock
	reg *obs.SecretRegistry
}

// NewLog constructs a Log backed by db.
func NewLog(db *store.DB, opts ...Option) *Log {
	l := &Log{
		db:  db,
		clk: clock.Real{},
		reg: obs.DefaultRegistry(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(l)
		}
	}
	if l.clk == nil {
		l.clk = clock.Real{}
	}
	return l
}

// Append writes one hash-chained audit entry in its own IMMEDIATE write transaction.
// It also honors store.DB's before-commit hooks (e.g. testkit.DB.FailNextCommit).
func (l *Log) Append(ctx context.Context, e Entry) (int64, error) {
	if l == nil || l.db == nil {
		return 0, errors.New("audit: nil log or db")
	}
	if err := l.db.InTx(ctx, func(store.Repos) error { return nil }); err != nil {
		return 0, fmt.Errorf("audit: tx preflight: %w", err)
	}

	tx, err := l.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("audit: begin tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	seq, err := l.AppendTx(ctx, tx, e)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("audit: commit tx: %w", err)
	}
	committed = true
	return seq, nil
}

// AppendTx writes one hash-chained audit entry inside the caller's SQL transaction.
// The caller's transaction must hold a write lock (store.Open configures _txlock=immediate)
// so seq and prev_hash are assigned gaplessly without races.
func (l *Log) AppendTx(ctx context.Context, tx *sql.Tx, e Entry) (int64, error) {
	if l == nil {
		return 0, errors.New("audit: nil log")
	}
	if tx == nil {
		return 0, errors.New("audit: nil tx")
	}

	prepared, detailJSON, err := l.prepareEntry(e)
	if err != nil {
		return 0, err
	}

	if l.db != nil {
		if err := l.db.SerializeWrite(ctx, tx, "audit_log"); err != nil {
			return 0, fmt.Errorf("audit: serialize write: %w", err)
		}
	}

	var (
		prevSeq  int64
		prevHash = GenesisPrevHash
	)
	err = tx.QueryRowContext(ctx, `SELECT seq, hash FROM audit_log ORDER BY seq DESC LIMIT 1`).Scan(&prevSeq, &prevHash)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("audit: read last row: %w", err)
	}

	seq := prevSeq + 1
	canonical, err := Canonical(seq, prepared)
	if err != nil {
		return 0, fmt.Errorf("audit: canonicalize seq %d: %w", seq, err)
	}
	hash := Hash(prevHash, canonical)

	const insertQ = `
INSERT INTO audit_log (
	seq, at, principal_id, actor, action, target, op_id, detail_json, prev_hash, hash
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

	_, err = tx.ExecContext(ctx, insertQ,
		seq,
		formatCanonicalTime(prepared.At),
		prepared.PrincipalID,
		prepared.Actor,
		prepared.Action,
		prepared.Target,
		prepared.OpID,
		detailJSON,
		prevHash,
		hash,
	)
	if err != nil {
		return 0, fmt.Errorf("audit: insert seq %d: %w", seq, err)
	}
	return seq, nil
}

func (l *Log) prepareEntry(e Entry) (Entry, string, error) {
	at := e.At
	if at.IsZero() {
		at = l.clk.Now().UTC()
	} else {
		at = at.UTC()
	}

	reg := l.reg
	if reg == nil {
		reg = obs.DefaultRegistry()
	}

	redactedDetail, detailJSON, err := redactAndCanonicalizeDetail(e.Detail, reg)
	if err != nil {
		return Entry{}, "", err
	}

	out := Entry{
		At:          at,
		PrincipalID: norm.NFC.String(e.PrincipalID),
		Actor:       norm.NFC.String(e.Actor),
		Action:      norm.NFC.String(e.Action),
		Target:      norm.NFC.String(e.Target),
		OpID:        norm.NFC.String(e.OpID),
		Detail:      redactedDetail,
	}
	return out, detailJSON, nil
}

func redactAndCanonicalizeDetail(detail map[string]any, reg *obs.SecretRegistry) (map[string]any, string, error) {
	if len(detail) == 0 {
		return map[string]any{}, "{}", nil
	}

	raw, err := json.Marshal(detail)
	if err != nil {
		return nil, "", fmt.Errorf("audit: marshal detail for redaction: %w", err)
	}
	redactedBytes := obs.RedactJSONWith(raw, reg)

	parsed, err := decodeDetailObject(redactedBytes)
	if err != nil {
		return nil, "", fmt.Errorf("audit: decode redacted detail: %w", err)
	}
	canonicalDetail, err := encodeCanonicalDetail(parsed)
	if err != nil {
		return nil, "", fmt.Errorf("audit: canonical detail json: %w", err)
	}
	return parsed, canonicalDetail, nil
}

func decodeDetailObject(data []byte) (map[string]any, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return map[string]any{}, nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var parsed any
	if err := dec.Decode(&parsed); err != nil {
		return nil, err
	}
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("detail_json must be a JSON object, got %T", parsed)
	}
	return obj, nil
}

// Verify walks the entire audit_log table in seq order and verifies gapless numbering,
// prev_hash linkage, and sha256(prev_hash || Canonical(seq, entry)) for every row.
// When the chain is intact it returns (n, 0, nil). Otherwise it returns the number of
// valid rows verified before the first bad row and the first bad seq.
func Verify(ctx context.Context, db *store.DB) (n int, firstBad int64, err error) {
	if db == nil {
		return 0, 0, errors.New("audit: nil db")
	}

	const q = `
SELECT seq, at, principal_id, actor, action, target, op_id, detail_json, prev_hash, hash
FROM audit_log
ORDER BY seq ASC`

	rows, err := db.SQL().QueryContext(ctx, q)
	if err != nil {
		return 0, 0, fmt.Errorf("audit: query audit_log: %w", err)
	}
	defer func() { _ = rows.Close() }()

	expectedSeq := int64(1)
	expectedPrevHash := GenesisPrevHash
	count := 0

	for rows.Next() {
		var (
			seq         int64
			atStr       string
			principalID string
			actor       string
			action      string
			target      string
			opID        string
			detailJSON  string
			prevHash    string
			storedHash  string
		)
		if err := rows.Scan(&seq, &atStr, &principalID, &actor, &action, &target, &opID, &detailJSON, &prevHash, &storedHash); err != nil {
			return 0, 0, fmt.Errorf("audit: scan row: %w", err)
		}

		if seq != expectedSeq {
			return count, expectedSeq, nil
		}
		if prevHash != expectedPrevHash {
			return count, seq, nil
		}

		at, parseErr := time.Parse(time.RFC3339Nano, atStr)
		if parseErr != nil {
			return count, seq, nil
		}
		detail, detailErr := decodeDetailObject([]byte(detailJSON))
		if detailErr != nil {
			return count, seq, nil
		}

		entry := Entry{
			At:          at.UTC(),
			PrincipalID: principalID,
			Actor:       actor,
			Action:      action,
			Target:      target,
			OpID:        opID,
			Detail:      detail,
		}
		canonical, canonErr := Canonical(seq, entry)
		if canonErr != nil {
			return count, seq, nil
		}
		if Hash(prevHash, canonical) != storedHash {
			return count, seq, nil
		}

		count++
		expectedPrevHash = storedHash
		expectedSeq++
	}
	if err := rows.Err(); err != nil {
		return 0, 0, fmt.Errorf("audit: iterate rows: %w", err)
	}
	return count, 0, nil
}

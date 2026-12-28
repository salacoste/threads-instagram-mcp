package audit

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const (
	// DefaultQueryLimit is the default page size when QueryFilter.Limit is 0.
	DefaultQueryLimit = 50
	// MaxQueryLimit is the maximum permitted page size for audit queries.
	MaxQueryLimit = 200
)

// QueryFilter specifies filter and pagination parameters for querying audit_log (STORY-09-03).
type QueryFilter struct {
	PrincipalID string
	Action      string
	OpID        string
	Target      string
	Since       *time.Time
	Until       *time.Time
	Limit       int
	Cursor      string
}

// StoredEntry represents one persisted row from audit_log with decoded redacted detail.
type StoredEntry struct {
	Seq         int64          `json:"seq"`
	At          time.Time      `json:"at"`
	PrincipalID string         `json:"principal_id"`
	Actor       string         `json:"actor"`
	Action      string         `json:"action"`
	Target      string         `json:"target"`
	OpID        string         `json:"op_id"`
	Detail      map[string]any `json:"detail"`
	PrevHash    string         `json:"prev_hash"`
	Hash        string         `json:"hash"`
}

// QueryPage is one page of audit query results ordered by seq descending.
type QueryPage struct {
	Items      []StoredEntry `json:"items"`
	NextCursor string        `json:"next_cursor,omitempty"`
}

// Query returns a page of audit_log entries matching filter, ordered by seq DESC.
// When filter.PrincipalID is non-empty, results are strictly scoped to that principal.
func Query(ctx context.Context, db *store.DB, filter QueryFilter) (QueryPage, error) {
	if db == nil {
		return QueryPage{}, errors.New("audit: nil db")
	}

	if filter.Since != nil && filter.Until != nil && filter.Since.After(*filter.Until) {
		return QueryPage{}, errs.InvalidArgument("from", "from must not be after to")
	}

	limit := filter.Limit
	if limit == 0 {
		limit = DefaultQueryLimit
	}
	if limit < 0 || limit > MaxQueryLimit {
		return QueryPage{}, errs.InvalidArgument("limit", fmt.Sprintf("limit must be between 1 and %d", MaxQueryLimit))
	}

	var (
		hasCursor bool
		cursorSeq int64
	)
	if filter.Cursor != "" {
		seq, err := decodeCursor(filter.Cursor)
		if err != nil {
			return QueryPage{}, errs.InvalidArgument("cursor", "malformed cursor")
		}
		hasCursor = true
		cursorSeq = seq
	}

	var (
		clauses []string
		args    []any
	)
	if filter.PrincipalID != "" {
		clauses = append(clauses, "principal_id = ?")
		args = append(args, filter.PrincipalID)
	}
	if filter.Action != "" {
		clauses = append(clauses, "action = ?")
		args = append(args, filter.Action)
	}
	if filter.OpID != "" {
		clauses = append(clauses, "op_id = ?")
		args = append(args, filter.OpID)
	}
	if filter.Target != "" {
		clauses = append(clauses, "target = ?")
		args = append(args, filter.Target)
	}
	if filter.Since != nil {
		clauses = append(clauses, "at >= ?")
		args = append(args, formatCanonicalTime(filter.Since.UTC()))
	}
	if filter.Until != nil {
		clauses = append(clauses, "at <= ?")
		args = append(args, formatCanonicalTime(filter.Until.UTC()))
	}
	if hasCursor {
		clauses = append(clauses, "seq < ?")
		args = append(args, cursorSeq)
	}

	var q strings.Builder
	q.WriteString(`SELECT seq, at, principal_id, actor, action, target, op_id, detail_json, prev_hash, hash FROM audit_log`)
	if len(clauses) > 0 {
		q.WriteString(" WHERE ")
		q.WriteString(strings.Join(clauses, " AND "))
	}
	q.WriteString(" ORDER BY seq DESC LIMIT ?")
	args = append(args, limit+1)

	rows, err := db.SQL().QueryContext(ctx, q.String(), args...)
	if err != nil {
		return QueryPage{}, fmt.Errorf("audit: query audit_log: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]StoredEntry, 0, min(limit, 16))
	for rows.Next() {
		var (
			se         StoredEntry
			atStr      string
			detailJSON string
		)
		if err := rows.Scan(
			&se.Seq,
			&atStr,
			&se.PrincipalID,
			&se.Actor,
			&se.Action,
			&se.Target,
			&se.OpID,
			&detailJSON,
			&se.PrevHash,
			&se.Hash,
		); err != nil {
			return QueryPage{}, fmt.Errorf("audit: scan query row: %w", err)
		}

		at, parseErr := time.Parse(time.RFC3339Nano, atStr)
		if parseErr != nil {
			return QueryPage{}, fmt.Errorf("audit: parse row seq %d timestamp: %w", se.Seq, parseErr)
		}
		se.At = at.UTC()

		detail, detailErr := decodeDetailObject([]byte(detailJSON))
		if detailErr != nil {
			return QueryPage{}, fmt.Errorf("audit: decode row seq %d detail: %w", se.Seq, detailErr)
		}
		se.Detail = detail

		items = append(items, se)
	}
	if err := rows.Err(); err != nil {
		return QueryPage{}, fmt.Errorf("audit: iterate query rows: %w", err)
	}

	var nextCursor string
	if len(items) > limit {
		items = items[:limit]
		nextCursor = encodeCursor(items[limit-1].Seq)
	}

	return QueryPage{
		Items:      items,
		NextCursor: nextCursor,
	}, nil
}

// Query queries the Log's underlying database using Query(ctx, l.db, filter).
func (l *Log) Query(ctx context.Context, filter QueryFilter) (QueryPage, error) {
	if l == nil || l.db == nil {
		return QueryPage{}, errors.New("audit: nil log or db")
	}
	return Query(ctx, l.db, filter)
}

func encodeCursor(seq int64) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(seq, 10)))
}

func decodeCursor(cursor string) (int64, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return 0, err
	}
	seq, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil || seq <= 0 {
		return 0, errors.New("invalid cursor seq")
	}
	return seq, nil
}

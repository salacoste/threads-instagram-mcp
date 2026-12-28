package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/stdlib"
)

const pgPortableDriverName = "pgx-portable"

func init() {
	sql.Register(pgPortableDriverName, &pgPortableDriver{inner: stdlib.GetDefaultDriver()})
}

type pgPortableDriver struct {
	inner driver.Driver
}

func (d *pgPortableDriver) Open(name string) (driver.Conn, error) {
	c, err := d.inner.Open(name)
	if err != nil {
		return nil, wrapPGError(err)
	}
	return &pgPortableConn{inner: c}, nil
}

func (d *pgPortableDriver) OpenConnector(name string) (driver.Connector, error) {
	if dc, ok := d.inner.(driver.DriverContext); ok {
		conn, err := dc.OpenConnector(name)
		if err != nil {
			return nil, wrapPGError(err)
		}
		return &pgPortableConnector{inner: conn, drv: d}, nil
	}
	return &pgFallbackConnector{dsn: name, drv: d}, nil
}

type pgPortableConnector struct {
	inner driver.Connector
	drv   driver.Driver
}

func (c *pgPortableConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.inner.Connect(ctx)
	if err != nil {
		return nil, wrapPGError(err)
	}
	return &pgPortableConn{inner: conn}, nil
}

func (c *pgPortableConnector) Driver() driver.Driver { return c.drv }

type pgFallbackConnector struct {
	dsn string
	drv *pgPortableDriver
}

func (c *pgFallbackConnector) Connect(_ context.Context) (driver.Conn, error) {
	return c.drv.Open(c.dsn)
}

func (c *pgFallbackConnector) Driver() driver.Driver { return c.drv }

type pgPortableConn struct {
	inner driver.Conn
}

func (c *pgPortableConn) Prepare(query string) (driver.Stmt, error) {
	st, err := c.inner.Prepare(rewritePGQuery(query))
	if err != nil {
		return nil, wrapPGError(err)
	}
	return &pgPortableStmt{inner: st}, nil
}

func (c *pgPortableConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	rewritten := rewritePGQuery(query)
	if pc, ok := c.inner.(driver.ConnPrepareContext); ok {
		st, err := pc.PrepareContext(ctx, rewritten)
		if err != nil {
			return nil, wrapPGError(err)
		}
		return &pgPortableStmt{inner: st}, nil
	}
	return c.Prepare(rewritten)
}

func (c *pgPortableConn) Close() error {
	return c.inner.Close()
}

func (c *pgPortableConn) Begin() (driver.Tx, error) {
	//nolint:staticcheck // driver.Conn requires Begin for interface compliance.
	tx, err := c.inner.Begin()
	if err != nil {
		return nil, wrapPGError(err)
	}
	return &pgPortableTx{inner: tx}, nil
}

func (c *pgPortableConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if bt, ok := c.inner.(driver.ConnBeginTx); ok {
		tx, err := bt.BeginTx(ctx, opts)
		if err != nil {
			return nil, wrapPGError(err)
		}
		return &pgPortableTx{inner: tx}, nil
	}
	return c.Begin()
}

func (c *pgPortableConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if ec, ok := c.inner.(driver.ExecerContext); ok {
		res, err := ec.ExecContext(ctx, rewritePGQuery(query), args)
		return res, wrapPGError(err)
	}
	return nil, driver.ErrSkip
}

func (c *pgPortableConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if qc, ok := c.inner.(driver.QueryerContext); ok {
		rows, err := qc.QueryContext(ctx, rewritePGQuery(query), args)
		return rows, wrapPGError(err)
	}
	return nil, driver.ErrSkip
}

func (c *pgPortableConn) Ping(ctx context.Context) error {
	if p, ok := c.inner.(driver.Pinger); ok {
		return wrapPGError(p.Ping(ctx))
	}
	return nil
}

func (c *pgPortableConn) ResetSession(ctx context.Context) error {
	if rs, ok := c.inner.(driver.SessionResetter); ok {
		return rs.ResetSession(ctx)
	}
	return nil
}

func (c *pgPortableConn) IsValid() bool {
	if v, ok := c.inner.(driver.Validator); ok {
		return v.IsValid()
	}
	return true
}

func (c *pgPortableConn) CheckNamedValue(nv *driver.NamedValue) error {
	if nvc, ok := c.inner.(driver.NamedValueChecker); ok {
		return nvc.CheckNamedValue(nv)
	}
	return driver.ErrSkip
}

type pgPortableTx struct {
	inner driver.Tx
}

func (t *pgPortableTx) Commit() error {
	return wrapPGError(t.inner.Commit())
}

func (t *pgPortableTx) Rollback() error {
	return wrapPGError(t.inner.Rollback())
}

type pgPortableStmt struct {
	inner driver.Stmt
}

func (s *pgPortableStmt) Close() error  { return s.inner.Close() }
func (s *pgPortableStmt) NumInput() int { return s.inner.NumInput() }

func (s *pgPortableStmt) Exec(args []driver.Value) (driver.Result, error) {
	//nolint:staticcheck // driver.Stmt requires Exec for interface compliance.
	res, err := s.inner.Exec(args)
	return res, wrapPGError(err)
}

func (s *pgPortableStmt) Query(args []driver.Value) (driver.Rows, error) {
	//nolint:staticcheck // driver.Stmt requires Query for interface compliance.
	rows, err := s.inner.Query(args)
	return rows, wrapPGError(err)
}

func (s *pgPortableStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	if ec, ok := s.inner.(driver.StmtExecContext); ok {
		res, err := ec.ExecContext(ctx, args)
		return res, wrapPGError(err)
	}
	return nil, driver.ErrSkip
}

func (s *pgPortableStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	if qc, ok := s.inner.(driver.StmtQueryContext); ok {
		rows, err := qc.QueryContext(ctx, args)
		return rows, wrapPGError(err)
	}
	return nil, driver.ErrSkip
}

func (s *pgPortableStmt) CheckNamedValue(nv *driver.NamedValue) error {
	if nvc, ok := s.inner.(driver.NamedValueChecker); ok {
		return nvc.CheckNamedValue(nv)
	}
	return driver.ErrSkip
}

// rewritePGQuery converts portable ? placeholders into Postgres $1, $2, ... positional
// parameters (skipping string literals, quoted identifiers, dollar-quoted blocks, and comments)
// and translates the narrow SQLite compatibility idioms used by frozen tests.
func rewritePGQuery(q string) string {
	q = rewriteInsertOrIgnore(q)
	q = rewriteDropAuditTrigger(q)
	if !strings.ContainsRune(q, '?') && !strings.Contains(q, "X'") && !strings.Contains(q, "x'") {
		return q
	}
	return rewritePlaceholders(q)
}

func rewriteInsertOrIgnore(q string) string {
	trimmed := strings.TrimSpace(q)
	upper := strings.ToUpper(trimmed)
	const prefix = "INSERT OR IGNORE INTO "
	if !strings.HasPrefix(upper, prefix) {
		return q
	}
	hasSemi := strings.HasSuffix(trimmed, ";")
	body := strings.TrimSpace(strings.TrimSuffix(trimmed, ";"))
	rewritten := "INSERT INTO " + body[len(prefix):]
	if !strings.Contains(strings.ToUpper(rewritten), "ON CONFLICT") {
		rewritten += " ON CONFLICT DO NOTHING"
	}
	if hasSemi {
		rewritten += ";"
	}
	return rewritten
}

func rewriteDropAuditTrigger(q string) string {
	trimmed := strings.TrimSpace(q)
	upper := strings.ToUpper(trimmed)
	if !strings.HasPrefix(upper, "DROP TRIGGER") || strings.Contains(upper, " ON ") {
		return q
	}
	if strings.Contains(trimmed, "trg_audit_log_no_update") || strings.Contains(trimmed, "trg_audit_log_no_delete") {
		hasSemi := strings.HasSuffix(trimmed, ";")
		body := strings.TrimSpace(strings.TrimSuffix(trimmed, ";"))
		if hasSemi {
			return body + " ON audit_log;"
		}
		return body + " ON audit_log"
	}
	return q
}

func rewritePlaceholders(q string) string {
	var b strings.Builder
	b.Grow(len(q) + 16)
	param := 1
	n := len(q)

	for i := 0; i < n; {
		ch := q[i]

		// SQLite hex blob literal: X'...' or x'...' -> Postgres decode('...', 'hex').
		if (ch == 'X' || ch == 'x') && i+1 < n && q[i+1] == '\'' && (i == 0 || !isIdentChar(q[i-1])) {
			end := i + 2
			validHex := true
			for end < n && q[end] != '\'' {
				c := q[end]
				isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
				if !isHex {
					validHex = false
					break
				}
				end++
			}
			if validHex && end < n && q[end] == '\'' && (end-(i+2))%2 == 0 {
				b.WriteString("decode('")
				b.WriteString(q[i+2 : end])
				b.WriteString("','hex')")
				i = end + 1
				continue
			}
		}

		// Single-quoted string literal ('...''...').
		if ch == '\'' {
			b.WriteByte(ch)
			i++
			for i < n {
				b.WriteByte(q[i])
				if q[i] == '\'' {
					i++
					if i < n && q[i] == '\'' {
						b.WriteByte(q[i])
						i++
						continue
					}
					break
				}
				i++
			}
			continue
		}

		// Double-quoted identifier ("...""...").
		if ch == '"' {
			b.WriteByte(ch)
			i++
			for i < n {
				b.WriteByte(q[i])
				if q[i] == '"' {
					i++
					if i < n && q[i] == '"' {
						b.WriteByte(q[i])
						i++
						continue
					}
					break
				}
				i++
			}
			continue
		}

		// Line comment (-- ...\n).
		if ch == '-' && i+1 < n && q[i+1] == '-' {
			for i < n && q[i] != '\n' {
				b.WriteByte(q[i])
				i++
			}
			continue
		}

		// Block comment (/* ... */), supporting Postgres nesting.
		if ch == '/' && i+1 < n && q[i+1] == '*' {
			depth := 1
			b.WriteString("/*")
			i += 2
			for i < n && depth > 0 {
				if q[i] == '/' && i+1 < n && q[i+1] == '*' {
					depth++
					b.WriteString("/*")
					i += 2
					continue
				}
				if q[i] == '*' && i+1 < n && q[i+1] == '/' {
					depth--
					b.WriteString("*/")
					i += 2
					continue
				}
				b.WriteByte(q[i])
				i++
			}
			continue
		}

		// Dollar-quoted string ($tag$...$tag$).
		if ch == '$' {
			if tag, ok := matchDollarTag(q[i:]); ok {
				b.WriteString(tag)
				i += len(tag)
				end := strings.Index(q[i:], tag)
				if end < 0 {
					b.WriteString(q[i:])
					return b.String()
				}
				b.WriteString(q[i : i+end+len(tag)])
				i += end + len(tag)
				continue
			}
		}

		if ch == '?' {
			b.WriteByte('$')
			b.WriteString(strconv.Itoa(param))
			param++
			i++
			continue
		}

		b.WriteByte(ch)
		i++
	}
	return b.String()
}

func matchDollarTag(s string) (string, bool) {
	if len(s) < 2 || s[0] != '$' {
		return "", false
	}
	if s[1] == '$' {
		return "$$", true
	}
	if !isIdentStart(s[1]) {
		return "", false
	}
	for i := 2; i < len(s); i++ {
		if s[i] == '$' {
			return s[:i+1], true
		}
		if !isIdentChar(s[i]) {
			return "", false
		}
	}
	return "", false
}

func isIdentStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

func isIdentChar(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9')
}

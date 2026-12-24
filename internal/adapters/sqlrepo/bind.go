package sqlrepo

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// This file is the ONE place where SQL placeholder syntax differs between
// dialects, in the spirit of sqlx.Rebind. Every query in this package is
// written as a plain string with bare "?" placeholders, left to right;
// boundDB/boundTx (the only way the repository reaches the database)
// rewrite them to the dialect's own syntax immediately before the query
// reaches database/sql:
//
//   - SQLite and MySQL use "?" natively: the query passes through untouched.
//   - Postgres numbers them: the Nth "?" becomes "$N".
//
// Because call sites never format a placeholder into a query themselves,
// there is no per-site string formatting for a static analyzer (SonarCloud
// go:S2077) to flag -- only the wrapper methods below hand a query to
// database/sql, and those few call sites are the single reviewed place.
//
// Rules of the rewriter (rewritePlaceholders):
//   - a "?" inside a '...' string literal, a "..." quoted identifier, a
//     -- line comment, a /* */ block comment (nesting like Postgres) or a
//     $tag$...$tag$ dollar-quoted string is NOT a placeholder;
//   - an existing "$n" is left untouched, so a query must not mix explicit
//     "$n" with bare "?" (the numbering would collide) -- this package's
//     dialect-specific DDL/upsert strings are written entirely one way;
//   - Postgres operators that contain "?" (jsonb ?, ?|, ?&) cannot be used
//     in a query sent through this layer; none are used today;
//   - E'...' strings with backslash escapes are not special-cased (this
//     package uses none).

// maxCachedBoundQueries caps each binder's rewrite cache so a query whose
// text varies without bound (it never does today: only IN-list widths and
// provider-derived column names vary) could not grow memory forever.
const maxCachedBoundQueries = 4096

// binder converts bare "?" placeholders to one dialect's syntax and caches
// the result per query text, so a hot path never re-scans the same string.
type binder struct {
	dialect     Dialect
	passthrough bool
	cache       sync.Map // query (string) -> rewritten query (string)
	cached      atomic.Int64
}

func newBinder(d Dialect) *binder {
	return &binder{dialect: d, passthrough: d.Placeholder(1) == "?"}
}

// bind returns query with every placeholder in dialect syntax.
func (b *binder) bind(query string) string {
	if b.passthrough {
		return query
	}
	if v, ok := b.cache.Load(query); ok {
		return v.(string)
	}
	out := rewritePlaceholders(query, b.dialect.Placeholder)
	if b.cached.Add(1) <= maxCachedBoundQueries {
		b.cache.Store(query, out)
	}
	return out
}

// bindMarks returns n comma-separated bare placeholders ("?, ?, ?") for an
// IN (...) list of variable width; the binder numbers them like any other.
func bindMarks(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?, ", n), ", ")
}

// skipQuotedRun returns the index just past the quoted string/identifier
// starting at query[i] (query[i] is the opening quote char) -- a doubled
// quote char is an escaped quote, handled by closing and immediately
// re-opening the quoted run. Extracted out of rewritePlaceholders to keep
// that function's own cognitive complexity down.
func skipQuotedRun(query string, i int) int {
	c := query[i]
	if end := strings.IndexByte(query[i+1:], c); end >= 0 {
		return i + 1 + end + 1
	}
	return len(query)
}

// skipLineComment returns the index just past a "--" line comment starting
// at query[i]. Extracted out of rewritePlaceholders.
func skipLineComment(query string, i int) int {
	if end := strings.IndexByte(query[i:], '\n'); end >= 0 {
		return i + end
	}
	return len(query)
}

// skipDollarQuoteIfAny returns the index just past a Postgres dollar-quoted
// string starting at query[i], and ok=true, when the "$" at i actually
// opens one -- ok=false means it's "$" inside an identifier (foo$bar$),
// which never opens a quote, and the caller should treat it as a plain
// byte instead. Extracted out of rewritePlaceholders.
func skipDollarQuoteIfAny(query string, i int) (stop int, ok bool) {
	tag := dollarQuoteTag(query[i:])
	if tag == "" || (i > 0 && isIdentByte(query[i-1])) {
		return 0, false
	}
	if end := strings.Index(query[i+len(tag):], tag); end >= 0 {
		return i + len(tag) + end + len(tag), true
	}
	return len(query), true
}

// rewritePlaceholders replaces each bare "?" in query, outside quoted
// strings/identifiers/comments, with placeholder(1), placeholder(2), ...
func rewritePlaceholders(query string, placeholder func(int) string) string {
	if !strings.Contains(query, "?") {
		return query
	}
	var out strings.Builder
	out.Grow(len(query) + 8)
	n := 0
	for i := 0; i < len(query); {
		c := query[i]
		switch {
		case c == '?':
			n++
			out.WriteString(placeholder(n))
			i++
		case c == '\'' || c == '"':
			stop := skipQuotedRun(query, i)
			out.WriteString(query[i:stop])
			i = stop
		case c == '-' && i+1 < len(query) && query[i+1] == '-':
			stop := skipLineComment(query, i)
			out.WriteString(query[i:stop])
			i = stop
		case c == '/' && i+1 < len(query) && query[i+1] == '*':
			stop := skipBlockComment(query, i)
			out.WriteString(query[i:stop])
			i = stop
		case c == '$':
			if stop, ok := skipDollarQuoteIfAny(query, i); ok {
				out.WriteString(query[i:stop])
				i = stop
				break
			}
			out.WriteByte(c)
			i++
		default:
			out.WriteByte(c)
			i++
		}
	}
	return out.String()
}

// skipBlockComment returns the index just past the /* */ comment starting
// at query[start], honouring nesting; an unterminated comment runs to the
// end of the query.
func skipBlockComment(query string, start int) int {
	depth := 0
	for i := start; i < len(query); i++ {
		switch {
		case query[i] == '/' && i+1 < len(query) && query[i+1] == '*':
			depth++
			i++
		case query[i] == '*' && i+1 < len(query) && query[i+1] == '/':
			depth--
			i++
			if depth == 0 {
				return i + 1
			}
		}
	}
	return len(query)
}

func isIdentByte(c byte) bool {
	return c == '_' || c == '$' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c >= 0x80
}

// dollarQuoteTag returns the opening tag ("$$" or "$name$") of a
// dollar-quoted string at the start of s, or "" if s does not start one
// ("$1" is a numbered parameter, not a quote: a tag cannot start with a
// digit).
func dollarQuoteTag(s string) string {
	for j := 1; j < len(s); j++ {
		c := s[j]
		switch {
		case c == '$':
			return s[:j+1]
		case c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c >= 0x80:
		case c >= '0' && c <= '9' && j > 1:
		default:
			return ""
		}
	}
	return ""
}

// boundDB is the repository's database handle: a *sql.DB whose every
// query-carrying method rewrites placeholders first. It deliberately does
// not embed *sql.DB, so a method that would bypass the rewrite cannot be
// reached by accident; add one here (with the rewrite) when needed.
type boundDB struct {
	db *sql.DB
	b  *binder
}

func newBoundDB(db *sql.DB, d Dialect) *boundDB {
	return &boundDB{db: db, b: newBinder(d)}
}

func (d *boundDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return d.db.ExecContext(ctx, d.b.bind(query), args...)
}

func (d *boundDB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return d.db.QueryContext(ctx, d.b.bind(query), args...)
}

func (d *boundDB) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return d.db.QueryRowContext(ctx, d.b.bind(query), args...)
}

func (d *boundDB) PrepareContext(ctx context.Context, query string) (*sql.Stmt, error) {
	return d.db.PrepareContext(ctx, d.b.bind(query))
}

func (d *boundDB) BeginTx(ctx context.Context, opts *sql.TxOptions) (*boundTx, error) {
	tx, err := d.db.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &boundTx{tx: tx, b: d.b}, nil
}

func (d *boundDB) PingContext(ctx context.Context) error { return d.db.PingContext(ctx) }
func (d *boundDB) Close() error                          { return d.db.Close() }
func (d *boundDB) Stats() sql.DBStats                    { return d.db.Stats() }
func (d *boundDB) SetMaxOpenConns(n int)                 { d.db.SetMaxOpenConns(n) }
func (d *boundDB) SetMaxIdleConns(n int)                 { d.db.SetMaxIdleConns(n) }
func (d *boundDB) SetConnMaxLifetime(t time.Duration)    { d.db.SetConnMaxLifetime(t) }

// boundTx is boundDB's transaction: same rewrite, same no-embedding rule.
type boundTx struct {
	tx *sql.Tx
	b  *binder
}

func (t *boundTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return t.tx.ExecContext(ctx, t.b.bind(query), args...)
}

func (t *boundTx) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return t.tx.QueryContext(ctx, t.b.bind(query), args...)
}

func (t *boundTx) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return t.tx.QueryRowContext(ctx, t.b.bind(query), args...)
}

// QueryRowForUpdateContext is QueryRowContext for a single-row SELECT that
// must lock its row until the transaction ends: it appends the dialect's
// own row-lock clause (" FOR UPDATE" on Postgres/MySQL, nothing on SQLite
// -- see Dialect.RowLockSuffix), so call sites never concatenate it.
func (t *boundTx) QueryRowForUpdateContext(ctx context.Context, query string, args ...any) *sql.Row {
	return t.tx.QueryRowContext(ctx, t.b.bind(query)+t.b.dialect.RowLockSuffix(), args...)
}

// StmtContext returns stmt (prepared on the pool via boundDB.PrepareContext,
// so its text is already rewritten) bound to this transaction.
func (t *boundTx) StmtContext(ctx context.Context, stmt *sql.Stmt) *sql.Stmt {
	return t.tx.StmtContext(ctx, stmt)
}

func (t *boundTx) Commit() error   { return t.tx.Commit() }
func (t *boundTx) Rollback() error { return t.tx.Rollback() }

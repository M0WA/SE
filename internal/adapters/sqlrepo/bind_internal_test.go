package sqlrepo

import (
	"context"
	"database/sql/driver"
	"fmt"
	"testing"
	"time"
)

func pgBind(q string) string { return rewritePlaceholders(q, postgresDialect{}.Placeholder) }

func TestRewritePlaceholders(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"empty", ``, ``},
		{"no placeholders", `SELECT 1 FROM t`, `SELECT 1 FROM t`},
		{"one", `SELECT * FROM t WHERE id = ?`, `SELECT * FROM t WHERE id = $1`},
		{"several left to right", `INSERT INTO t (a, b, c) VALUES (?, ?, ?)`, `INSERT INTO t (a, b, c) VALUES ($1, $2, $3)`},
		{"more than nine", `VALUES (` + bindMarks(12) + `)`, `VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`},
		{"single-quoted literal untouched", `SELECT '?' , ?`, `SELECT '?' , $1`},
		{"escaped quote inside literal", `SELECT 'it''s ? here', ?`, `SELECT 'it''s ? here', $1`},
		{"double-quoted identifier untouched", `SELECT "what?" FROM t WHERE a = ?`, `SELECT "what?" FROM t WHERE a = $1`},
		{"line comment untouched", "SELECT ? -- really?\nFROM t WHERE a = ?", "SELECT $1 -- really?\nFROM t WHERE a = $2"},
		{"line comment to end of input", `SELECT ? -- trailing ?`, `SELECT $1 -- trailing ?`},
		{"block comment untouched", `SELECT /* a ? b */ ?`, `SELECT /* a ? b */ $1`},
		{"nested block comment", `SELECT /* a /* ? */ still ? */ ?`, `SELECT /* a /* ? */ still ? */ $1`},
		{"unterminated block comment", `SELECT ? /* never closed ?`, `SELECT $1 /* never closed ?`},
		{"unterminated string", `SELECT ?, 'open ?`, `SELECT $1, 'open ?`},
		{"existing numbered placeholder untouched", `SELECT $1, $2 FROM t`, `SELECT $1, $2 FROM t`},
		{"dollar quote untouched", `SELECT $$ ? $$, ?`, `SELECT $$ ? $$, $1`},
		{"tagged dollar quote untouched", `SELECT $fn$ ? $fn$, ?`, `SELECT $fn$ ? $fn$, $1`},
		{"tag with digit and non-ascii", `SELECT $a1é$ ? $a1é$, ?`, `SELECT $a1é$ ? $a1é$, $1`},
		{"unterminated dollar quote", `SELECT ?, $$ open ?`, `SELECT $1, $$ open ?`},
		{"dollar not a quote: digit tag", `SELECT $1abc$, ?`, `SELECT $1abc$, $1`},
		{"dollar not a quote: punctuation", `SELECT $-, ?`, `SELECT $-, $1`},
		{"dollar not a quote: runs off the end", `SELECT ?, $abc`, `SELECT $1, $abc`},
		{"dollar inside identifier", `SELECT foo$bar$ , ?`, `SELECT foo$bar$ , $1`},
		{"dollar at very start", `$$ ? $$ ?`, `$$ ? $$ $1`},
		{"single dash is not a comment", `SELECT a - ?`, `SELECT a - $1`},
		{"slash is not a comment", `SELECT a / ?`, `SELECT a / $1`},
		{"pgvector cast", `ORDER BY d.col <=> ?::halfvec LIMIT ?`, `ORDER BY d.col <=> $1::halfvec LIMIT $2`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := pgBind(tc.in); got != tc.want {
				t.Errorf("rewrite(%q)\n got %q\nwant %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestBindMarks(t *testing.T) {
	for n, want := range map[int]string{-1: "", 0: "", 1: "?", 2: "?, ?", 4: "?, ?, ?, ?"} {
		if got := bindMarks(n); got != want {
			t.Errorf("bindMarks(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestBinder_PassesQueriesThroughForQuestionMarkDialects(t *testing.T) {
	for _, name := range []string{"sqlite", "mysql"} {
		const q = `SELECT * FROM t WHERE a = ? AND b = '?'`
		if got := newBinder(NewDialect(name)).bind(q); got != q {
			t.Errorf("%s: expected the query untouched, got %q", name, got)
		}
	}
}

func TestBinder_RewritesPostgresAndCaches(t *testing.T) {
	b := newBinder(NewDialect("postgres"))
	const q = `SELECT * FROM t WHERE a = ? AND b = ?`
	const want = `SELECT * FROM t WHERE a = $1 AND b = $2`
	if got := b.bind(q); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if _, ok := b.cache.Load(q); !ok {
		t.Fatal("expected the first rewrite to be cached")
	}
	// A poisoned cache entry proves the second call is served from the cache.
	b.cache.Store(q, "cached!")
	if got := b.bind(q); got != "cached!" {
		t.Errorf("expected the cached rewrite, got %q", got)
	}
}

func TestBinder_CacheStopsGrowingAtItsCap(t *testing.T) {
	b := newBinder(NewDialect("postgres"))
	for i := 0; i < maxCachedBoundQueries+10; i++ {
		b.bind(fmt.Sprintf("SELECT ? -- %d", i))
	}
	n := 0
	b.cache.Range(func(_, _ any) bool { n++; return true })
	if n != maxCachedBoundQueries {
		t.Errorf("expected exactly %d cached rewrites, got %d", maxCachedBoundQueries, n)
	}
	// A query past the cap is still rewritten correctly, just not cached.
	if got := b.bind("SELECT ?, ? -- uncached"); got != "SELECT $1, $2 -- uncached" {
		t.Errorf("got %q", got)
	}
}

// TestDialectSQLIsStableUnderRewrite: every dialect-specific statement
// (schema DDL, upserts) is written in that dialect's own final syntax, so
// rewriting it must be a no-op -- otherwise a stray "?" in Postgres DDL
// would silently turn into a numbered parameter.
func TestDialectSQLIsStableUnderRewrite(t *testing.T) {
	for _, name := range []string{"sqlite", "mysql", "postgres"} {
		d := NewDialect(name)
		b := newBinder(d)
		stmts := append([]string{
			d.UpsertDocumentSQL(), d.UpsertDocumentEmbeddingSQL(), d.UpsertSettingSQL(),
			d.UpsertDocumentAliasSQL(), d.UpsertChatEndpointSQL(), d.UpsertChatVisionSettingsSQL(), d.UpsertChatAudioSettingsSQL(),
			d.UpsertGPUModeSettingsSQL(), d.UpsertActiveChatModelSQL(), d.SeedContentDedupLockSQL(),
			d.SeedPageRankLockSQL(),
		}, d.CreateSchemaSQL()...)
		for _, s := range stmts {
			if got := b.bind(s); got != s {
				t.Errorf("%s: rewrite changed a dialect-specific statement:\n in %q\nout %q", name, s, got)
			}
		}
	}
}

// newBoundRecording is a Repository-less boundDB on the recording driver.
func newBoundRecording(t *testing.T, dialect string, reply func(string) *recReply) (*boundDB, *recState) {
	t.Helper()
	db, st := newRecordingDB(t, reply)
	return newBoundDB(db, NewDialect(dialect)), st
}

func TestBoundDB_RewritesEveryQueryMethod_Postgres(t *testing.T) {
	ctx := context.Background()
	bdb, st := newBoundRecording(t, "postgres", func(string) *recReply {
		return &recReply{Cols: []string{"a"}, Rows: [][]driver.Value{{int64(1)}}}
	})

	if _, err := bdb.ExecContext(ctx, `DELETE FROM t WHERE a = ? AND b = ?`, 1, 2); err != nil {
		t.Fatal(err)
	}
	rows, err := bdb.QueryContext(ctx, `SELECT a FROM t WHERE a = ?`, 1)
	if err != nil {
		t.Fatal(err)
	}
	rows.Close()
	var a int
	if err := bdb.QueryRowContext(ctx, `SELECT a FROM t WHERE a = ? LIMIT ?`, 1, 2).Scan(&a); err != nil {
		t.Fatal(err)
	}
	stmt, err := bdb.PrepareContext(ctx, `UPDATE t SET a = ? WHERE b = ?`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stmt.ExecContext(ctx, 1, 2); err != nil {
		t.Fatal(err)
	}
	stmt.Close()

	want := []recordedStmt{
		{"exec", `DELETE FROM t WHERE a = $1 AND b = $2`, 2},
		{"query", `SELECT a FROM t WHERE a = $1`, 1},
		{"query", `SELECT a FROM t WHERE a = $1 LIMIT $2`, 2},
		{"prepare", `UPDATE t SET a = $1 WHERE b = $2`, 0},
		{"stmt-exec", `UPDATE t SET a = $1 WHERE b = $2`, 2},
	}
	assertStatements(t, st.statements(), want)
}

func TestBoundDB_LeavesQueriesUntouched_SQLiteAndMySQL(t *testing.T) {
	ctx := context.Background()
	for _, dialect := range []string{"sqlite", "mysql"} {
		bdb, st := newBoundRecording(t, dialect, nil)
		if _, err := bdb.ExecContext(ctx, `DELETE FROM t WHERE a = ? AND b = ?`, 1, 2); err != nil {
			t.Fatal(err)
		}
		assertStatements(t, st.statements(), []recordedStmt{{"exec", `DELETE FROM t WHERE a = ? AND b = ?`, 2}})
	}
}

func TestBoundTx_RewritesEveryQueryMethod_Postgres(t *testing.T) {
	ctx := context.Background()
	bdb, st := newBoundRecording(t, "postgres", func(string) *recReply {
		return &recReply{Cols: []string{"a"}, Rows: [][]driver.Value{{int64(1)}}}
	})

	// A statement prepared on the pool is already rewritten; tx.StmtContext
	// re-binds that same text to the transaction.
	pooled, err := bdb.PrepareContext(ctx, `INSERT INTO t (a, b) VALUES (?, ?)`)
	if err != nil {
		t.Fatal(err)
	}
	defer pooled.Close()

	tx, err := bdb.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM t WHERE a = ?`, 1); err != nil {
		t.Fatal(err)
	}
	rows, err := tx.QueryContext(ctx, `SELECT a FROM t WHERE a IN (`+bindMarks(3)+`)`, 1, 2, 3)
	if err != nil {
		t.Fatal(err)
	}
	rows.Close()
	var a int
	if err := tx.QueryRowContext(ctx, `SELECT a FROM t WHERE id = ?`, 7).Scan(&a); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRowForUpdateContext(ctx, `SELECT a FROM t WHERE id = ?`, 7).Scan(&a); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.StmtContext(ctx, pooled).ExecContext(ctx, 1, 2); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	tx2, err := bdb.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx2.Rollback(); err != nil {
		t.Fatal(err)
	}

	got := st.statements()
	want := []recordedStmt{
		{"prepare", `INSERT INTO t (a, b) VALUES ($1, $2)`, 0},
		{"begin", ``, 0},
		{"exec", `DELETE FROM t WHERE a = $1`, 1},
		{"query", `SELECT a FROM t WHERE a IN ($1, $2, $3)`, 3},
		{"query", `SELECT a FROM t WHERE id = $1`, 1},
		{"query", `SELECT a FROM t WHERE id = $1 FOR UPDATE`, 1},
	}
	assertStatements(t, got[:len(want)], want)
	rest := got[len(want):]
	last := recordedStmt{"stmt-exec", `INSERT INTO t (a, b) VALUES ($1, $2)`, 2}
	foundStmt := false
	for _, s := range rest {
		if s == last {
			foundStmt = true
		}
	}
	if !foundStmt {
		t.Errorf("expected the tx-bound statement to run %+v, got %+v", last, rest)
	}
	if rest[len(rest)-1].Kind != "rollback" {
		t.Errorf("expected the last statement to be the rollback, got %+v", rest[len(rest)-1])
	}
}

func TestBoundTx_RowLockClausePerDialect(t *testing.T) {
	ctx := context.Background()
	for dialect, want := range map[string]string{
		"sqlite":   `SELECT a FROM t WHERE id = ?`,
		"mysql":    `SELECT a FROM t WHERE id = ? FOR UPDATE`,
		"postgres": `SELECT a FROM t WHERE id = $1 FOR UPDATE`,
	} {
		bdb, st := newBoundRecording(t, dialect, func(string) *recReply {
			return &recReply{Cols: []string{"a"}, Rows: [][]driver.Value{{int64(1)}}}
		})
		tx, err := bdb.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		var a int
		if err := tx.QueryRowForUpdateContext(ctx, `SELECT a FROM t WHERE id = ?`, 7).Scan(&a); err != nil {
			t.Fatal(err)
		}
		tx.Rollback()
		assertStatements(t, st.statements()[1:2], []recordedStmt{{"query", want, 1}})
	}
}

func TestBoundDB_BeginTxPropagatesErrors(t *testing.T) {
	bdb, _ := newBoundRecording(t, "postgres", nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := bdb.BeginTx(ctx, nil); err == nil {
		t.Fatal("expected BeginTx on a cancelled context to fail")
	}
}

func TestBoundDB_PassthroughMethods(t *testing.T) {
	ctx := context.Background()
	bdb, _ := newBoundRecording(t, "sqlite", nil)
	// Recording conns don't implement driver.Pinger, which database/sql
	// treats as "alive".
	if err := bdb.PingContext(ctx); err != nil {
		t.Errorf("PingContext: %v", err)
	}
	bdb.SetMaxOpenConns(7)
	bdb.SetMaxIdleConns(3)
	bdb.SetConnMaxLifetime(time.Minute)
	if got := bdb.Stats().MaxOpenConnections; got != 7 {
		t.Errorf("expected MaxOpenConnections 7 via Stats, got %d", got)
	}
	if err := bdb.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
}

func assertStatements(t *testing.T, got, want []recordedStmt) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("expected %d statements, got %d: %+v", len(want), len(got), got)
	}
	for i := range want {
		g := got[i]
		g.SQL = squashSpace(g.SQL)
		if g != want[i] {
			t.Errorf("statement %d:\n got %+v\nwant %+v", i, g, want[i])
		}
	}
}

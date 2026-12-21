package sqlrepo

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// recordedStmt is one statement the recording driver saw.
type recordedStmt struct {
	Kind  string // exec, query, prepare, stmt-exec, stmt-query, begin, commit, rollback
	SQL   string // exactly as received by the driver
	NArgs int
}

// recReply is a canned result set for a query.
type recReply struct {
	Cols []string
	Rows [][]driver.Value
}

// recState is one recording "database": every statement its connections
// receive, plus canned replies for queries.
type recState struct {
	mu    sync.Mutex
	log   []recordedStmt
	reply func(sqlText string) *recReply
}

func (s *recState) record(kind, q string, n int) {
	s.mu.Lock()
	s.log = append(s.log, recordedStmt{Kind: kind, SQL: q, NArgs: n})
	s.mu.Unlock()
}

func (s *recState) statements() []recordedStmt {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]recordedStmt(nil), s.log...)
}

func (s *recState) reset() {
	s.mu.Lock()
	s.log = nil
	s.mu.Unlock()
}

var (
	recDriverOnce sync.Once
	recStates     sync.Map // dsn -> *recState
	recSeq        atomic.Int64
)

type recDriver struct{}

func (recDriver) Open(dsn string) (driver.Conn, error) {
	v, ok := recStates.Load(dsn)
	if !ok {
		return nil, fmt.Errorf("unknown recording dsn %q", dsn)
	}
	return &recConn{s: v.(*recState)}, nil
}

type recConn struct{ s *recState }

func (c *recConn) Prepare(q string) (driver.Stmt, error) {
	return c.PrepareContext(context.Background(), q)
}
func (c *recConn) PrepareContext(_ context.Context, q string) (driver.Stmt, error) {
	c.s.record("prepare", q, 0)
	return &recStmt{c: c, q: q}, nil
}
func (c *recConn) Close() error { return nil }
func (c *recConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}
func (c *recConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	c.s.record("begin", "", 0)
	return &recTx{s: c.s}, nil
}
func (c *recConn) ExecContext(_ context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	c.s.record("exec", q, len(args))
	return driver.RowsAffected(1), nil
}
func (c *recConn) QueryContext(_ context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	c.s.record("query", q, len(args))
	return c.s.rowsFor(q), nil
}

func (s *recState) rowsFor(q string) driver.Rows {
	if s.reply != nil {
		if r := s.reply(q); r != nil {
			return &recRows{cols: r.Cols, rows: r.Rows}
		}
	}
	return &recRows{}
}

type recTx struct{ s *recState }

func (t *recTx) Commit() error   { t.s.record("commit", "", 0); return nil }
func (t *recTx) Rollback() error { t.s.record("rollback", "", 0); return nil }

type recStmt struct {
	c *recConn
	q string
}

func (st *recStmt) Close() error  { return nil }
func (st *recStmt) NumInput() int { return -1 }
func (st *recStmt) Exec(args []driver.Value) (driver.Result, error) {
	st.c.s.record("stmt-exec", st.q, len(args))
	return driver.RowsAffected(1), nil
}
func (st *recStmt) Query(args []driver.Value) (driver.Rows, error) {
	st.c.s.record("stmt-query", st.q, len(args))
	return st.c.s.rowsFor(st.q), nil
}

type recRows struct {
	cols []string
	rows [][]driver.Value
	i    int
}

func (r *recRows) Columns() []string { return r.cols }
func (r *recRows) Close() error      { return nil }
func (r *recRows) Next(dest []driver.Value) error {
	if r.i >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.i])
	r.i++
	return nil
}

// newRecordingDB opens a *sql.DB on a fresh recording "database".
func newRecordingDB(t testing.TB, reply func(sqlText string) *recReply) (*sql.DB, *recState) {
	t.Helper()
	recDriverOnce.Do(func() { sql.Register("sqlrepo-recording", recDriver{}) })
	dsn := fmt.Sprintf("rec-%d", recSeq.Add(1))
	st := &recState{reply: reply}
	recStates.Store(dsn, st)
	db, err := sql.Open("sqlrepo-recording", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close(); recStates.Delete(dsn) })
	return db, st
}

// squashSpace collapses runs of whitespace, so a multi-line query compares
// by content rather than by indentation.
func squashSpace(s string) string { return strings.Join(strings.Fields(s), " ") }

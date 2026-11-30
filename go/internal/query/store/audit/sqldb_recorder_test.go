// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"runtime"
	"weak"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// recordingDB returns a *sql.DB whose every statement is recorded on rec, so
// a port whose production constructor takes a *sql.DB (StatusHandler.DB, the
// governance audit store, the manifest dependency store) is audited like a
// db.ReadStore port: Classify sees the exact SQL and bind arguments the store
// sent. It follows the connector precedent of serve_admin_wiring_test.go, but
// its connections answer instead of refusing.
//
// A query, a single-row query, an exec, a prepared statement and a statement
// inside a transaction all record through rec.RecordAnswered, so a write sent
// through the handle is recorded too. Every statement answers with no rows and
// no affected rows, and gets no one-row class answer (database/sql needs typed
// columns): a one-row statement a query leaves unseeded is logged empty. A
// statement sent under a database/sql QueryRowContext is logged single-row
// (calledFromQueryRow), so G2 sees an undecided one. A Recorder.Rows hook
// that answers a statement with a row panics after the statement is
// recorded, because a db.Rows cursor carries no column list for database/sql
// and answering empty would hide the branch the row drives;
// recordingDBAnswering seeds rows as driver values instead. A ping and a
// begin are not statements and record nothing.
//
// The handle closes itself once rec is unreachable: the connector holds rec
// through a weak pointer, so the cleanup that closes the pool can run. That
// keeps a replay that builds thousands of handlers from leaking the pool's
// opener goroutine per handler.
func recordingDB(rec *audit.Recorder) *sql.DB { return recordingDBAnswering(rec, nil) }

// sqlAnswer returns the rows one recorded query answers with, or nil for the
// empty answer. Each row holds driver values (string, int64, float64, bool,
// []byte, time.Time or nil), every row as wide as the first.
type sqlAnswer func(query string) [][]driver.Value

// recordingDBAnswering is recordingDB whose queries answer the rows answer
// returns, so a store that reads only through a *sql.DB (the manifest
// dependency store, whose overlay statements run only after earlier ones
// return rows) can be walked past its first read. The statement is recorded
// first, exactly as recordingDB records it, and a Recorder.Rows hook that
// answers a row still panics. An exec still affects no rows. The column names
// are synthetic (c1, c2, ...): database/sql scans by position.
func recordingDBAnswering(rec *audit.Recorder, answer sqlAnswer) *sql.DB {
	database := sql.OpenDB(recordingConnector{rec: weak.Make(rec), answer: answer})
	runtime.AddCleanup(rec, func(d *sql.DB) { _ = d.Close() }, database)
	return database
}

// errRecorderGone reports a statement sent after the probe dropped its
// Recorder, which a probe that reads its recorder back never does.
var errRecorderGone = errors.New("audit: recording *sql.DB used after its Recorder was dropped")

// recordingConnector opens connections that record on one Recorder.
type recordingConnector struct {
	rec    weak.Pointer[audit.Recorder]
	answer sqlAnswer
}

func (c recordingConnector) Connect(context.Context) (driver.Conn, error) {
	return recordingConn(c), nil
}

func (recordingConnector) Driver() driver.Driver { return recordingDriver{} }

// recordingDriver exists to satisfy driver.Connector; database/sql opens
// connections through the connector, never through Open.
type recordingDriver struct{}

func (recordingDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("audit: open the recording *sql.DB with recordingDB")
}

// recordingConn records every statement and answers it with no rows, or with
// the rows its answer function seeds for a query.
type recordingConn struct {
	rec    weak.Pointer[audit.Recorder]
	answer sqlAnswer
}

var (
	_ driver.QueryerContext     = recordingConn{}
	_ driver.ExecerContext      = recordingConn{}
	_ driver.ConnBeginTx        = recordingConn{}
	_ driver.ConnPrepareContext = recordingConn{}
	_ driver.NamedValueChecker  = recordingConn{}
	_ driver.Pinger             = recordingConn{}
)

// record sends one statement through the Recorder, so it lands in the same
// ordered statement list as the probe's db.ReadStore reads. answered reports
// whether the connection answers it with a seeded row or reads no result (an
// exec): the Recorder applies no class answer here, so a one-row statement a
// query leaves unseeded is logged empty and fails the one-row guard.
func (c recordingConn) record(query string, args []driver.NamedValue, answered, singleRow bool) error {
	rec := c.rec.Value()
	if rec == nil {
		return errRecorderGone
	}
	values := make([]any, len(args))
	for i, arg := range args {
		values[i] = arg.Value
	}
	rows := rec.RecordAnswered(query, values, answered, singleRow)
	if rows == nil {
		return nil
	}
	if rows.Next() {
		_ = rows.Close()
		panic(fmt.Sprintf("audit: a Recorder.Rows hook answered a recordingDB statement with a row, "+
			"which cannot reach database/sql (a db.Rows cursor has no column list); "+
			"seed it with recordingDBAnswering or answer it through a db.ReadStore port instead: %s", query))
	}
	return rows.Close()
}

func (c recordingConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	var seeded [][]driver.Value
	if c.answer != nil {
		seeded = c.answer(query)
	}
	if err := c.record(query, args, len(seeded) > 0, calledFromQueryRow()); err != nil {
		return nil, err
	}
	if len(seeded) > 0 {
		return newSeededDriverRows(seeded)
	}
	return emptyDriverRows{}, nil
}

// queryRowFrames are the database/sql methods that read one row. Each sends its
// statement to the driver as a QueryContext (DB, Conn and Tx call their own
// QueryContext; Stmt calls Stmt.QueryContext), so the driver call carries no
// single-row flag of its own.
var queryRowFrames = map[string]bool{
	"database/sql.(*DB).QueryRowContext":   true,
	"database/sql.(*Conn).QueryRowContext": true,
	"database/sql.(*Tx).QueryRowContext":   true,
	"database/sql.(*Stmt).QueryRowContext": true,
}

// calledFromQueryRow reports whether a database/sql QueryRowContext is on the
// calling goroutine's stack, which makes the driver's query a single-row read.
// runtime.CallersFrames expands inlined frames, so an inlined QueryRowContext
// still shows.
func calledFromQueryRow() bool {
	pcs := make([]uintptr, 64)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(2, pcs)])
	for {
		frame, more := frames.Next()
		if queryRowFrames[frame.Function] {
			return true
		}
		if !more {
			return false
		}
	}
}

func (c recordingConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if err := c.record(query, args, true, false); err != nil {
		return nil, err
	}
	return driver.RowsAffected(0), nil
}

func (c recordingConn) PrepareContext(_ context.Context, query string) (driver.Stmt, error) {
	return recordingStmt{conn: c, query: query}, nil
}

func (c recordingConn) Prepare(query string) (driver.Stmt, error) {
	return c.PrepareContext(context.Background(), query)
}

func (recordingConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return recordingTx{}, nil
}

func (c recordingConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

// CheckNamedValue accepts every bind argument unconverted, so a store's array
// and JSON arguments reach the Recorder as the store built them.
func (recordingConn) CheckNamedValue(*driver.NamedValue) error { return nil }

func (recordingConn) Ping(context.Context) error { return nil }

func (recordingConn) Close() error { return nil }

// recordingStmt records a prepared statement each time it runs.
type recordingStmt struct {
	conn  recordingConn
	query string
}

var (
	_ driver.StmtQueryContext = recordingStmt{}
	_ driver.StmtExecContext  = recordingStmt{}
)

func (s recordingStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	return s.conn.QueryContext(ctx, s.query, args)
}

func (s recordingStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	return s.conn.ExecContext(ctx, s.query, args)
}

// Query is the pre-context driver.Stmt method; database/sql calls
// QueryContext instead.
func (s recordingStmt) Query(args []driver.Value) (driver.Rows, error) {
	return s.QueryContext(context.Background(), namedValues(args))
}

// Exec is the pre-context driver.Stmt method; database/sql calls ExecContext
// instead.
func (s recordingStmt) Exec(args []driver.Value) (driver.Result, error) {
	return s.ExecContext(context.Background(), namedValues(args))
}

// NumInput reports -1, so database/sql does not check the argument count.
func (recordingStmt) NumInput() int { return -1 }

func (recordingStmt) Close() error { return nil }

func namedValues(args []driver.Value) []driver.NamedValue {
	out := make([]driver.NamedValue, len(args))
	for i, arg := range args {
		out[i] = driver.NamedValue{Ordinal: i + 1, Value: arg}
	}
	return out
}

// recordingTx is a transaction with nothing to commit: its statements record
// through the connection like any other.
type recordingTx struct{}

func (recordingTx) Commit() error   { return nil }
func (recordingTx) Rollback() error { return nil }

// emptyDriverRows is a cursor with no columns and no rows.
type emptyDriverRows struct{}

func (emptyDriverRows) Columns() []string         { return nil }
func (emptyDriverRows) Close() error              { return nil }
func (emptyDriverRows) Next([]driver.Value) error { return io.EOF }

// seededDriverRows is a cursor over the rows an answer function seeded.
type seededDriverRows struct {
	columns []string
	rows    [][]driver.Value
}

// newSeededDriverRows names one synthetic column per value of the first row
// and refuses a row of another width, which database/sql would otherwise
// report as a confusing scan error far from the seed.
func newSeededDriverRows(rows [][]driver.Value) (*seededDriverRows, error) {
	columns := make([]string, len(rows[0]))
	for i := range columns {
		columns[i] = fmt.Sprintf("c%d", i+1)
	}
	for i, row := range rows {
		if len(row) != len(columns) {
			return nil, fmt.Errorf("audit: seeded row %d has %d values, want %d", i, len(row), len(columns))
		}
	}
	return &seededDriverRows{columns: columns, rows: rows}, nil
}

func (r *seededDriverRows) Columns() []string { return r.columns }
func (r *seededDriverRows) Close() error      { return nil }

func (r *seededDriverRows) Next(dest []driver.Value) error {
	if len(r.rows) == 0 {
		return io.EOF
	}
	copy(dest, r.rows[0])
	r.rows = r.rows[1:]
	return nil
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testfixtures

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type recordedExec struct {
	query string
	args  []driver.NamedValue
}

type stubDriverState struct {
	mu          sync.Mutex
	execs       []recordedExec
	queries     []string
	execErrOn   int // 1-based exec call index to fail; 0 disables
	execErr     error
	queryErr    error
	beginErr    error
	commitErr   error
	rollbackErr error
	rowsCols    []string
	rowsData    [][]driver.Value
	rowsNextErr error
	committed   bool
	rolledBack  bool
}

type stubDriverConnector struct {
	state *stubDriverState
}

func (c stubDriverConnector) Connect(context.Context) (driver.Conn, error) {
	return &stubDriverConn{state: c.state}, nil
}

func (c stubDriverConnector) Driver() driver.Driver { return stubSQLDriver{} }

type stubSQLDriver struct{}

func (stubSQLDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("use sql.OpenDB with stubDriverConnector")
}

type stubDriverConn struct {
	state *stubDriverState
}

func (c *stubDriverConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("prepare unsupported")
}
func (c *stubDriverConn) Close() error { return nil }
func (c *stubDriverConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

func (c *stubDriverConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	c.state.mu.Lock()
	defer c.state.mu.Unlock()
	if c.state.beginErr != nil {
		return nil, c.state.beginErr
	}
	return &stubDriverTx{state: c.state}, nil
}

func (c *stubDriverConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.state.mu.Lock()
	defer c.state.mu.Unlock()
	c.state.execs = append(c.state.execs, recordedExec{query: query, args: slices.Clone(args)})
	if c.state.execErr != nil && (c.state.execErrOn == 0 || len(c.state.execs) == c.state.execErrOn) {
		return nil, c.state.execErr
	}
	return driver.RowsAffected(1), nil
}

func (c *stubDriverConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.state.mu.Lock()
	defer c.state.mu.Unlock()
	c.state.queries = append(c.state.queries, query)
	if c.state.queryErr != nil {
		return nil, c.state.queryErr
	}
	return &stubDriverRows{
		cols:    slices.Clone(c.state.rowsCols),
		data:    c.state.rowsData,
		nextErr: c.state.rowsNextErr,
	}, nil
}

type stubDriverTx struct {
	state *stubDriverState
}

func (t *stubDriverTx) Commit() error {
	t.state.mu.Lock()
	defer t.state.mu.Unlock()
	t.state.committed = true
	return t.state.commitErr
}

func (t *stubDriverTx) Rollback() error {
	t.state.mu.Lock()
	defer t.state.mu.Unlock()
	t.state.rolledBack = true
	return t.state.rollbackErr
}

type stubDriverRows struct {
	cols    []string
	data    [][]driver.Value
	idx     int
	nextErr error
}

func (r *stubDriverRows) Columns() []string { return r.cols }
func (r *stubDriverRows) Close() error      { return nil }
func (r *stubDriverRows) Next(dest []driver.Value) error {
	if r.idx < len(r.data) {
		copy(dest, r.data[r.idx])
		r.idx++
		return nil
	}
	if r.nextErr != nil {
		return r.nextErr
	}
	return io.EOF
}

func openStubDB(t *testing.T, state *stubDriverState) *sql.DB {
	t.Helper()
	database := sql.OpenDB(stubDriverConnector{state: state})
	t.Cleanup(func() { _ = database.Close() })
	return database
}

func TestDBAndTxAdapters(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	state := &stubDriverState{
		rowsCols: []string{"val"},
		rowsData: [][]driver.Value{{"ok"}},
	}
	adapter := DB{Database: openStubDB(t, state)}

	if _, err := adapter.ExecContext(ctx, "SELECT 1"); err != nil {
		t.Fatalf("ExecContext() error = %v", err)
	}
	rows, err := adapter.QueryContext(ctx, "SELECT 'ok'")
	if err != nil {
		t.Fatalf("QueryContext() error = %v", err)
	}
	if !rows.Next() {
		t.Fatal("QueryContext() returned no rows")
	}
	var got string
	if err := rows.Scan(&got); err != nil || got != "ok" {
		t.Fatalf("Scan() = %q, %v; want ok, nil", got, err)
	}
	_ = rows.Close()

	conn, err := adapter.Conn(ctx)
	if err != nil {
		t.Fatalf("Conn() error = %v", err)
	}
	_ = conn.Close()

	tx, err := adapter.Begin(ctx)
	if err != nil {
		t.Fatalf("Begin() error = %v", err)
	}
	if _, err := tx.ExecContext(ctx, "SELECT 2"); err != nil {
		t.Fatalf("Tx.ExecContext() error = %v", err)
	}
	txRows, err := tx.QueryContext(ctx, "SELECT 'ok'")
	if err != nil {
		t.Fatalf("Tx.QueryContext() error = %v", err)
	}
	_ = txRows.Close()
	if err := tx.Commit(); err != nil {
		t.Fatalf("Tx.Commit() error = %v", err)
	}
	if !state.committed {
		t.Fatal("Commit() did not reach underlying tx")
	}

	tx2, err := adapter.Begin(ctx)
	if err != nil {
		t.Fatalf("second Begin() error = %v", err)
	}
	if err := tx2.Rollback(); err != nil {
		t.Fatalf("Tx.Rollback() error = %v", err)
	}
	if !state.rolledBack {
		t.Fatal("Rollback() did not reach underlying tx")
	}

	beginBoom := errors.New("begin failed")
	failAdapter := DB{Database: openStubDB(t, &stubDriverState{beginErr: beginBoom})}
	if _, err := failAdapter.Begin(ctx); !errors.Is(err, beginBoom) {
		t.Fatalf("Begin() error = %v, want %v", err, beginBoom)
	}
}

func TestFactRecordsForeignKeysAndOrphanCensus(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	fkState := &stubDriverState{
		rowsCols: []string{"name"},
		rowsData: [][]driver.Value{{"child.fk_a"}, {"child.fk_b"}},
	}
	gotFKs := FactRecordsForeignKeys(t, ctx, openStubDB(t, fkState))
	if !slices.Equal(gotFKs, []string{"child.fk_a", "child.fk_b"}) {
		t.Fatalf("FactRecordsForeignKeys() = %v", gotFKs)
	}
	if len(fkState.queries) != 1 || !strings.Contains(fkState.queries[0], "to_regclass(format('%I.%I', current_schema(), 'fact_records'))") {
		t.Fatalf("FactRecordsForeignKeys() query = %q, want schema-qualified to_regclass(format(...))", fkState.queries)
	}

	censusState := &stubDriverState{
		rowsCols: []string{"table", "scope", "generation", "orphans"},
		rowsData: [][]driver.Value{{"fact_key_files", "scope-1", "gen-1", int64(3)}},
	}
	gotCensus := FactKeyOrphanCensus(t, ctx, openStubDB(t, censusState))
	wantCensus := []FactKeyCensusRow{{Table: "fact_key_files", Scope: "scope-1", Generation: "gen-1", Orphans: 3}}
	if !slices.Equal(gotCensus, wantCensus) {
		t.Fatalf("FactKeyOrphanCensus() = %+v, want %+v", gotCensus, wantCensus)
	}

	if len(FactRecordPartitions) != 8 {
		t.Fatalf("len(FactRecordPartitions) = %d, want 8", len(FactRecordPartitions))
	}
}

func TestApplyShippedMigrationsAndDriftSeeders(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)

	okState := &stubDriverState{}
	if err := ApplyShippedMigrations(ctx, openStubDB(t, okState)); err != nil {
		t.Fatalf("ApplyShippedMigrations() error = %v", err)
	}
	if len(okState.execs) == 0 {
		t.Fatal("ApplyShippedMigrations() executed no definitions")
	}

	boom := errors.New("ddl boom")
	failState := &stubDriverState{execErrOn: 1, execErr: boom}
	err := ApplyShippedMigrations(ctx, openStubDB(t, failState))
	if !errors.Is(err, boom) || !strings.Contains(err.Error(), "apply ") {
		t.Fatalf("ApplyShippedMigrations() error = %v, want wrapped %v", err, boom)
	}

	seedState := &stubDriverState{}
	db := openStubDB(t, seedState)
	SeedAWSCloudRuntimeDriftScope(t, ctx, db, "aws:1", "aws", "", now)
	SeedAWSCloudRuntimeDriftScope(t, ctx, db, "aws:2", "aws", "gen-2", now)
	SeedAWSCloudRuntimeDriftGeneration(t, ctx, db, "gen-p", "aws:1", "pending", now)
	SeedAWSCloudRuntimeDriftGeneration(t, ctx, db, "gen-a", "aws:2", "active", now)

	if len(seedState.execs) != 4 {
		t.Fatalf("recorded execs = %d, want 4", len(seedState.execs))
	}
	if seedState.execs[0].args[3].Value != nil {
		t.Fatalf("empty activeGenerationID arg = %#v, want nil", seedState.execs[0].args[3].Value)
	}
	if seedState.execs[1].args[3].Value != "gen-2" {
		t.Fatalf("non-empty activeGenerationID arg = %#v, want gen-2", seedState.execs[1].args[3].Value)
	}
	if seedState.execs[2].args[4].Value != nil {
		t.Fatalf("pending activatedAt arg = %#v, want nil", seedState.execs[2].args[4].Value)
	}
	if seedState.execs[3].args[4].Value != now {
		t.Fatalf("active activatedAt arg = %#v, want %v", seedState.execs[3].args[4].Value, now)
	}

	var visited []string
	plan := DriftARNPlanNode{
		NodeType: "Hash Join",
		Plans: []DriftARNPlanNode{
			{NodeType: "Index Scan", IndexName: "idx_a"},
			{NodeType: "Bitmap Heap Scan", Plans: []DriftARNPlanNode{{NodeType: "Bitmap Index Scan"}}},
		},
	}
	plan.Walk(func(n DriftARNPlanNode) { visited = append(visited, n.NodeType) })
	wantVisited := []string{"Hash Join", "Index Scan", "Bitmap Heap Scan", "Bitmap Index Scan"}
	if !slices.Equal(visited, wantVisited) {
		t.Fatalf("Walk() visited = %v, want %v", visited, wantVisited)
	}
}

func TestDBQueryRowContext(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	state := &stubDriverState{
		rowsCols: []string{"schema"},
		rowsData: [][]driver.Value{{"eshu_isolated_proof"}},
	}
	adapter := DB{Database: openStubDB(t, state)}

	var got string
	if err := adapter.QueryRowContext(ctx, "SELECT current_schema()").Scan(&got); err != nil {
		t.Fatalf("QueryRowContext().Scan() error = %v", err)
	}
	if got != "eshu_isolated_proof" {
		t.Fatalf("QueryRowContext().Scan() = %q, want eshu_isolated_proof", got)
	}
	if len(state.queries) != 1 || state.queries[0] != "SELECT current_schema()" {
		t.Fatalf("recorded queries = %v, want [SELECT current_schema()]", state.queries)
	}
}

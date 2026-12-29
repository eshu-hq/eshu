// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// This file hosts the scripted database/sql driver behind the
// bootstrap-mutation unit tests. schemaConnectionExecutor works against a
// *sql.Conn, which has no exported constructor, so unit tests that must
// drive the ledger load, baseline adoption/promotion, and tracked-apply
// paths without a live Postgres register this stdlib-only fake driver and
// script its answers per query substring. Production code is untouched:
// the driver lives entirely in test files and is never referenced outside
// them.

const scriptedDriverName = "eshu-bootstrap-scripted"

var scriptedDriverRegisterOnce sync.Once

func registerScriptedDriver() {
	scriptedDriverRegisterOnce.Do(func() {
		sql.Register(scriptedDriverName, &scriptedDriver{})
	})
}

// scriptedRule answers one query shape. Rules match by substring in test
// order; the first match wins. An unmatched query fails the call loudly so
// a test that forgets a script breaks instead of passing vacuously.
type scriptedRule struct {
	match    string
	columns  []string
	rows     [][]driver.Value
	queryErr error
	// rowErr surfaces once from Next after every staged row, driving
	// rows.Err() down the production error path.
	rowErr error
	// execRows is the RowsAffected of a matching Exec; execErr fails it.
	execRows int64
	execErr  error
	// rowsByCall overrides rows by zero-based match number for this rule,
	// so a probe the code calls twice (content validity in adoption, then
	// in promotion) can answer differently per call.
	rowsByCall map[int][][]driver.Value
}

// scriptedDB is one test's scripted database: its rules plus the exec log
// the test asserts on (DDL executed vs skipped is the observable outcome
// for the recorded-plan mutants).
type scriptedDB struct {
	mu     sync.Mutex
	rules  []scriptedRule
	execs  []string
	qcalls map[int]int
}

var scriptedRegistry = struct {
	sync.Mutex
	dbs  map[string]*scriptedDB
	next uint64
}{dbs: map[string]*scriptedDB{}}

type scriptedDriver struct{}

func (scriptedDriver) Open(name string) (driver.Conn, error) {
	scriptedRegistry.Lock()
	defer scriptedRegistry.Unlock()
	db, ok := scriptedRegistry.dbs[name]
	if !ok {
		return nil, fmt.Errorf("scripted driver: unknown database %q", name)
	}
	return &scriptedConn{db: db}, nil
}

type scriptedConn struct {
	db *scriptedDB
}

func (c *scriptedConn) Prepare(string) (driver.Stmt, error) {
	return nil, fmt.Errorf("scripted driver: Prepare is not supported")
}

func (c *scriptedConn) Close() error { return nil }

// CheckNamedValue renders []string bind arguments (used for ANY($1::text[])
// probes) as Postgres array literals; every other type keeps database/sql's
// default conversion. Matching ignores arguments, so this only keeps the
// driver contract satisfied.
func (c *scriptedConn) CheckNamedValue(nv *driver.NamedValue) error {
	if ss, ok := nv.Value.([]string); ok {
		nv.Value = "{" + strings.Join(ss, ",") + "}"
		return nil
	}
	return driver.ErrSkip
}

func (c *scriptedConn) Begin() (driver.Tx, error) {
	return nil, fmt.Errorf("scripted driver: Begin is not supported")
}

func (c *scriptedConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.db.mu.Lock()
	defer c.db.mu.Unlock()
	for i := range c.db.rules {
		rule := &c.db.rules[i]
		if !strings.Contains(query, rule.match) {
			continue
		}
		if rule.queryErr != nil {
			// database/sql drops rows when err is non-nil, so the
			// caller only ever sees the error. A mutant that skips the
			// error check dereferences the nil rows in its deferred
			// Close; the probe tests recover that panic into a clean
			// failure (see the query-error subtests).
			return nil, rule.queryErr
		}
		rows := rule.rows
		if rule.rowsByCall != nil {
			if override, ok := rule.rowsByCall[c.db.qcalls[i]]; ok {
				rows = override
			}
		}
		c.db.qcalls[i]++
		return &bootstrapScriptedRows{columns: rule.columns, values: rows, rowErr: rule.rowErr}, nil
	}
	return nil, fmt.Errorf("scripted driver: no query script for %.120q", query)
}

func (c *scriptedConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	c.db.mu.Lock()
	defer c.db.mu.Unlock()
	for _, rule := range c.db.rules {
		if !strings.Contains(query, rule.match) {
			continue
		}
		if rule.execErr != nil {
			return nil, rule.execErr
		}
		c.db.execs = append(c.db.execs, query)
		return scriptedResult{rows: rule.execRows}, nil
	}
	c.db.execs = append(c.db.execs, query)
	return scriptedResult{}, nil
}

type bootstrapScriptedRows struct {
	columns []string
	values  [][]driver.Value
	pos     int
	rowErr  error
	sentErr bool
}

func (r *bootstrapScriptedRows) Columns() []string { return r.columns }

func (r *bootstrapScriptedRows) Close() error { return nil }

func (r *bootstrapScriptedRows) Next(dest []driver.Value) error {
	if r.pos < len(r.values) {
		copy(dest, r.values[r.pos])
		r.pos++
		return nil
	}
	if r.rowErr != nil && !r.sentErr {
		r.sentErr = true
		return r.rowErr
	}
	return io.EOF
}

type scriptedResult struct{ rows int64 }

func (r scriptedResult) LastInsertId() (int64, error) { return 0, nil }

func (r scriptedResult) RowsAffected() (int64, error) { return r.rows, nil }

// scriptedExecutor builds a schemaConnectionExecutor over a fresh scripted
// database. It returns the executor, the database handle for conn cleanup,
// and the scripted database holding the exec log.
func scriptedExecutor(t *testing.T, rules ...scriptedRule) (schemaConnectionExecutor, *sql.DB, *scriptedDB) {
	t.Helper()
	registerScriptedDriver()

	key := fmt.Sprintf("%s-%d", t.Name(), atomic.AddUint64(&scriptedRegistry.next, 1))
	db := &scriptedDB{rules: rules, qcalls: map[int]int{}}
	scriptedRegistry.Lock()
	scriptedRegistry.dbs[key] = db
	scriptedRegistry.Unlock()
	t.Cleanup(func() {
		scriptedRegistry.Lock()
		delete(scriptedRegistry.dbs, key)
		scriptedRegistry.Unlock()
	})

	sqldb, err := sql.Open(scriptedDriverName, key)
	if err != nil {
		t.Fatalf("sql.Open(scripted) error = %v", err)
	}
	t.Cleanup(func() { _ = sqldb.Close() })
	conn, err := sqldb.Conn(context.Background())
	if err != nil {
		t.Fatalf("scripted conn error = %v", err)
	}
	// Deliberately no conn.Close cleanup: a mutant that returns early can
	// leave rows open on this handle, and Conn.Close blocks until every
	// in-flight query on it finishes. Closing only the pool here keeps a
	// kill signal a fast failure instead of a wedged suite; the fake
	// connection holds no real resources. database/sql's DB.Close never
	// waits for checked-out connections.

	executor := schemaConnectionExecutor{
		database: SQLDB{DB: sqldb},
		conn:     conn,
		logger:   slog.New(slog.DiscardHandler),
	}
	return executor, sqldb, db
}

// scriptedExecs returns a copy of the exec log.
func scriptedExecs(db *scriptedDB) []string {
	db.mu.Lock()
	defer db.mu.Unlock()
	return append([]string(nil), db.execs...)
}

// execLogContains reports whether any executed statement contains substr.
func execLogContains(db *scriptedDB, substr string) bool {
	for _, exec := range scriptedExecs(db) {
		if strings.Contains(exec, substr) {
			return true
		}
	}
	return false
}

// ledgerReceiptValues renders receipt map entries as driver rows in
// (path, variant, checksum_sha256) column order.
func ledgerReceiptValues(applied map[schemaMigrationKey]string) [][]driver.Value {
	rows := make([][]driver.Value, 0, len(applied))
	for key, checksum := range applied {
		rows = append(rows, []driver.Value{key.path, key.variant, checksum})
	}
	return rows
}

// ledgerLoadRules scripts the three ledger-load queries: current_schema,
// to_regclass, and the receipt SELECT.
func ledgerLoadRules(schema string, table string, receipts [][]driver.Value) []scriptedRule {
	return []scriptedRule{
		{match: "SELECT current_schema()", columns: []string{"current_schema"}, rows: [][]driver.Value{{schema}}},
		{match: "SELECT to_regclass", columns: []string{"to_regclass"}, rows: [][]driver.Value{{table}}},
		{
			match:   "SELECT path, variant, checksum_sha256 FROM ",
			columns: []string{"path", "variant", "checksum_sha256"},
			rows:    receipts,
		},
	}
}

// invalidIndexProbeRule scripts the invalid-concurrent-index probe with the
// given index names (empty for none).
func invalidIndexProbeRule(names ...string) scriptedRule {
	rows := make([][]driver.Value, 0, len(names))
	for _, name := range names {
		rows = append(rows, []driver.Value{name})
	}
	return scriptedRule{
		match:   "AND i.indisvalid = FALSE",
		columns: []string{"relname"},
		rows:    rows,
	}
}

// contentValidRule scripts the eshu_content_substring_indexes_valid probe.
func contentValidRule(valid bool) scriptedRule {
	return scriptedRule{
		match:   "eshu_content_substring_indexes_valid()",
		columns: []string{"valid"},
		rows:    [][]driver.Value{{valid}},
	}
}

// catalogProofRule scripts the fact_records catalog proof with the given
// (partitioned, pk, notNull) triple.
func catalogProofRule(partitioned, pk, notNull bool) scriptedRule {
	return scriptedRule{
		match:   "c.relname = 'fact_records' AND c.relkind = 'p'",
		columns: []string{"partitioned", "pk", "notnull"},
		rows:    [][]driver.Value{{partitioned, pk, notNull}},
	}
}

// invalidNamesRule scripts the invalid-indexes-for-adoption probe.
func invalidNamesRule(names ...string) scriptedRule {
	rows := make([][]driver.Value, 0, len(names))
	for _, name := range names {
		rows = append(rows, []driver.Value{name})
	}
	return scriptedRule{
		match:   "NOT i.indisvalid ORDER BY 1",
		columns: []string{"relname"},
		rows:    rows,
	}
}

// retiredTablesRule scripts the retired-webhook-trigger-tables probe.
func retiredTablesRule(names ...string) scriptedRule {
	rows := make([][]driver.Value, 0, len(names))
	for _, name := range names {
		rows = append(rows, []driver.Value{name})
	}
	return scriptedRule{
		match:   "IN ('aws_freshness_triggers'",
		columns: []string{"relname"},
		rows:    rows,
	}
}

// rolePolicyRule scripts the eshu_security.role_policy_state probe.
func rolePolicyRule(exists bool) scriptedRule {
	return scriptedRule{
		match:   "role_policy_state",
		columns: []string{"exists"},
		rows:    [][]driver.Value{{exists}},
	}
}

// successProbeRules scripts every adoption probe for the happy path:
// catalog proven, no invalid indexes, no retired tables, and a content
// validity verdict.
func successProbeRules(contentValid bool) []scriptedRule {
	return []scriptedRule{
		catalogProofRule(true, true, true),
		invalidNamesRule(),
		retiredTablesRule(),
		contentValidRule(contentValid),
		rolePolicyRule(true),
	}
}

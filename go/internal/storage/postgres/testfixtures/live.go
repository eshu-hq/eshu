// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testfixtures

import (
	"context"
	"database/sql"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	factkeys "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/keys"
)

// DB adapts a *sql.DB into the storage interface surface the live proofs
// need: db.ExecQueryer for reads and writes plus db.Beginner for the
// transactions the stores under proof open. It mirrors the root postgres
// SQLDB adapter so subpackage live tests moved out of the root package keep
// the same handle without importing the root package. Test-only: no
// production code may import this package.
type DB struct {
	Database *sql.DB
}

// QueryContext implements db.Queryer against the live pool.
func (d DB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return d.Database.QueryContext(ctx, query, args...)
}

// DB must keep the single-row probe root's isolated bootstrap type-asserts
// for; dropping it silently re-applies the public-only baseline.
var _ interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
} = DB{}

// QueryRowContext runs a single-row query against the live pool. Root's
// bootstrap probes current_schema() through this method to skip the
// public-only baseline in isolated test schemas, exactly as it does for the
// root SQLDB adapter; without it an isolated bootstrap applies 002 and its
// public-schema guard aborts the build.
func (d DB) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return d.Database.QueryRowContext(ctx, query, args...)
}

// ExecContext implements db.Executor against the live pool.
func (d DB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return d.Database.ExecContext(ctx, query, args...)
}

// Conn returns a single dedicated connection from the live pool for callers
// that require session-scoped state such as EXPLAIN plans on a pinned
// connection.
func (d DB) Conn(ctx context.Context) (*sql.Conn, error) {
	return d.Database.Conn(ctx)
}

// Begin opens a transaction against the live pool.
func (d DB) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := d.Database.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	return Tx{Tx: tx}, nil
}

// FactRecordsForeignKeys names every foreign key that references the
// fact_records table on the session's search_path.
func FactRecordsForeignKeys(t *testing.T, ctx context.Context, database *sql.DB) []string {
	t.Helper()
	rows, err := database.QueryContext(ctx, `
SELECT conrelid::regclass::text || '.' || conname
FROM pg_constraint
WHERE contype = 'f' AND confrelid = to_regclass(format('%I.%I', current_schema(), 'fact_records'))
ORDER BY 1`)
	if err != nil {
		t.Fatalf("list fact_records foreign keys: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan fact_records foreign key: %v", err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read fact_records foreign keys: %v", err)
	}
	return names
}

// FactRecordPartitions is the eight fact_records domain families the
// retention corpus seeders iterate so any unpruned partition scan shows up
// clearly.
var FactRecordPartitions = []string{
	string(facts.DomainFamilyCode), string(facts.DomainFamilyDocumentation),
	string(facts.DomainFamilyCloudInfra), string(facts.DomainFamilyIdentitySecrets),
	string(facts.DomainFamilyKubernetesRuntime), string(facts.DomainFamilySupplyChain),
	string(facts.DomainFamilyOperations), string(facts.DomainFamilyReducerDerived),
}

// FactKeyCensusRow is one row of the fact key sidecar orphan census.
type FactKeyCensusRow struct {
	Table      string
	Scope      string
	Generation string
	Orphans    int64
}

// FactKeyOrphanCensus runs the shipped operator census.
func FactKeyOrphanCensus(t *testing.T, ctx context.Context, database *sql.DB) []FactKeyCensusRow {
	t.Helper()
	rows, err := database.QueryContext(ctx, factkeys.OrphanCensusSQL)
	if err != nil {
		t.Fatalf("run key sidecar orphan census: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var census []FactKeyCensusRow
	for rows.Next() {
		var row FactKeyCensusRow
		if err := rows.Scan(&row.Table, &row.Scope, &row.Generation, &row.Orphans); err != nil {
			t.Fatalf("scan key sidecar orphan census: %v", err)
		}
		census = append(census, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read key sidecar orphan census: %v", err)
	}
	return census
}

// Tx adapts a *sql.Tx into db.Transaction for the live proofs.
type Tx struct {
	Tx *sql.Tx
}

// QueryContext implements db.Queryer against the live transaction.
func (t Tx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return t.Tx.QueryContext(ctx, query, args...)
}

// ExecContext implements db.Executor against the live transaction.
func (t Tx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return t.Tx.ExecContext(ctx, query, args...)
}

// Commit commits the live transaction.
func (t Tx) Commit() error { return t.Tx.Commit() }

// Rollback aborts the live transaction.
func (t Tx) Rollback() error { return t.Tx.Rollback() }

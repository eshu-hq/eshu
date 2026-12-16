// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func openFactRecordsDomainFamilyNotNullLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #11944 Stage 2B PR3 live PG18 NOT NULL proof")
	}
	db := postgresproof.OpenIsolatedSchema(t, dsn, "domain_family_515", func(ctx context.Context, database *sql.DB) error {
		applyPre515BootstrapWithoutContentSearchIndexes(t, ctx, database)
		return nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	return ctx, db
}

func seedNotNullLiveScopeGen(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID string) {
	t.Helper()
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, payload)
		VALUES ($1, 'repository', 'git', $1, 'git', $1, $2, $2, 'active', '{}'::jsonb)`,
		scopeID, now); err != nil {
		t.Fatalf("seed ingestion_scopes: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
		VALUES ($1, $2, 'synthetic', $3, $3, 'active', $3, '{}'::jsonb)`,
		genID, scopeID, now); err != nil {
		t.Fatalf("seed scope_generations: %v", err)
	}
}

func insertNotNullLiveFact(t *testing.T, ctx context.Context, db *sql.DB, factID, scopeID, genID, kind string, domainFamily any) {
	t.Helper()
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		VALUES ($1, $2, $3, $4, $5, $1, 'git', $1, $6, $6, FALSE, '{}'::jsonb)`,
		factID, scopeID, genID, kind, domainFamily, now); err != nil {
		t.Fatalf("insert fact_record %s (%s): %v", factID, kind, err)
	}
}

// readNotNullLiveCatalog reads the 515/516 constraint and column catalog
// state in one row: contype, convalidated, and attnotnull.
func readNotNullLiveCatalog(t *testing.T, ctx context.Context, db *sql.DB) (contype string, convalidated, attnotnull bool) {
	t.Helper()
	if err := db.QueryRowContext(ctx, `
		SELECT c.contype::text, c.convalidated, a.attnotnull
		FROM pg_constraint c
		JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attname = 'domain_family' AND NOT a.attisdropped
		WHERE c.conrelid = 'fact_records'::regclass
		  AND c.conname = 'fact_records_domain_family_not_null'`,
	).Scan(&contype, &convalidated, &attnotnull); err != nil {
		t.Fatalf("read NOT NULL catalog state: %v", err)
	}
	return contype, convalidated, attnotnull
}

// snapshotNotNullLiveConstraints renders the proof fact_records
// constraint rows (name, type, validated) in name order for
// before/after comparison.
func snapshotNotNullLiveConstraints(t *testing.T, ctx context.Context, tx *sql.Tx) string {
	t.Helper()
	rows, err := tx.QueryContext(ctx, `
		SELECT conname, contype::text, convalidated
		FROM pg_constraint
		WHERE conrelid = 'fact_records'::regclass
		ORDER BY conname`)
	if err != nil {
		t.Fatalf("snapshot proof constraints: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var sb strings.Builder
	for rows.Next() {
		var name, contype string
		var validated bool
		if err := rows.Scan(&name, &contype, &validated); err != nil {
			t.Fatalf("scan proof constraint row: %v", err)
		}
		fmt.Fprintf(&sb, "%s|%s|%v\n", name, contype, validated)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate proof constraint rows: %v", err)
	}
	return sb.String()
}

func notNullLiveSchemaDSN(t *testing.T, ctx context.Context, db *sql.DB) string {
	t.Helper()
	var schema string
	if err := db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
		t.Fatalf("read isolated schema: %v", err)
	}
	parsed, err := url.Parse(strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN")))
	if err != nil {
		t.Fatalf("parse ESHU_POSTGRES_DSN: %v", err)
	}
	q := parsed.Query()
	q.Set("search_path", schema+",public")
	parsed.RawQuery = q.Encode()
	return parsed.String()
}

// TestFactRecordsDomainFamilyNotNullLive proves #11944 Stage 2B PR3
// (migrations 515/516) on live PostgreSQL 18: 515 installs the named
// NOT NULL constraint NOT VALID with zero scan while old NULL rows
// exist, new NULL writes fail closed with 23502 immediately, 516 fails
// closed with 23502 while a NULL row remains, the PR2b backfill plus
// 516 converges with only SHARE UPDATE EXCLUSIVE (a concurrent open
// writer never blocks), re-apply is a clean no-op, and the guards are
// a no-op on PR4's partitioned shape.
func TestFactRecordsDomainFamilyNotNullLive(t *testing.T) {
	ctx, db := openFactRecordsDomainFamilyNotNullLiveDB(t)
	const scopeID = "git-repository-scope:domain-family-515-live"
	const genID = "generation:domain-family-515-live"
	seedNotNullLiveScopeGen(t, ctx, db, scopeID, genID)

	migration515SQL := postgres.MigrationSQL("fact_records_domain_family_not_null_not_valid")
	migration516SQL := postgres.MigrationSQL("fact_records_domain_family_not_null_validate")

	// (a) Pre-515 schema with 1 NULL row + 1 non-NULL row: applying 515
	// succeeds immediately with zero scan, and the catalog shows
	// contype='n', convalidated=false, attnotnull=true.
	insertNotNullLiveFact(t, ctx, db, "nn-null-1", scopeID, genID, "file", nil)
	insertNotNullLiveFact(t, ctx, db, "nn-code-1", scopeID, genID, "file", "code")
	start515 := time.Now()
	if _, err := db.ExecContext(ctx, migration515SQL); err != nil {
		t.Fatalf("apply migration 515 with NULL row present: %v", err)
	}
	t.Logf("migration 515 applied in %s with a residual NULL row present", time.Since(start515))
	if contype, convalidated, attnotnull := readNotNullLiveCatalog(t, ctx, db); contype != "n" || convalidated || !attnotnull {
		t.Fatalf("post-515 catalog = (contype=%q, convalidated=%v, attnotnull=%v), want ('n', false, true)",
			contype, convalidated, attnotnull)
	}

	// (b) Immediately after 515 (before 516): a new NULL INSERT and an
	// UPDATE SET NULL both fail closed with 23502, while a valid
	// non-NULL INSERT succeeds.
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	_, nullInsertErr := db.ExecContext(ctx, `
		INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		VALUES ('nn-null-2', $1, $2, 'file', NULL, 'nn-null-2', 'git', 'nn-null-2', $3, $3, FALSE, '{}'::jsonb)`,
		scopeID, genID, now)
	nullInsertPG := requireSQLState(t, nullInsertErr, "23502", "post-515 NULL INSERT")
	if nullInsertPG.TableName != "fact_records" || nullInsertPG.ColumnName != "domain_family" {
		t.Fatalf("NULL INSERT error = (table=%q, column=%q), want (fact_records, domain_family)",
			nullInsertPG.TableName, nullInsertPG.ColumnName)
	}
	_, nullUpdateErr := db.ExecContext(ctx, `UPDATE fact_records SET domain_family = NULL WHERE fact_id = 'nn-code-1'`)
	nullUpdatePG := requireSQLState(t, nullUpdateErr, "23502", "post-515 UPDATE SET NULL")
	if nullUpdatePG.TableName != "fact_records" || nullUpdatePG.ColumnName != "domain_family" {
		t.Fatalf("NULL UPDATE error = (table=%q, column=%q), want (fact_records, domain_family)",
			nullUpdatePG.TableName, nullUpdatePG.ColumnName)
	}
	insertNotNullLiveFact(t, ctx, db, "nn-code-2", scopeID, genID, "collector-aws-cloud.record", "cloud_infra")

	// (c) Applying 516 while the pre-existing NULL row remains fails
	// closed with 23502 and leaves convalidated = false.
	_, validateErr := db.ExecContext(ctx, migration516SQL)
	requireSQLState(t, validateErr, "23502", "516 VALIDATE with NULL row present")
	if _, convalidated, _ := readNotNullLiveCatalog(t, ctx, db); convalidated {
		t.Fatal("post-failed-516 convalidated = true, want false")
	}

	// (d) Backfilling the NULL row via the PR2b pass, then applying 516
	// while a concurrent open writer holds ROW EXCLUSIVE on a separate
	// connection, succeeds: 516 takes only SHARE UPDATE EXCLUSIVE, so
	// the writer never blocks it (a 2s lock_timeout fails the proof
	// loudly instead of hanging if it ever did).
	store := postgres.SQLDB{DB: db}
	rep, err := postgres.RunFactRecordsDomainFamilyBackfillPass(ctx, store, postgres.FactRecordsDomainFamilyBackfillOptions{BatchesPerPass: 5, PageSize: 10})
	if err != nil {
		t.Fatalf("PR2b backfill pass: %v", err)
	}
	if rep.RowsUpdated != 1 {
		t.Fatalf("PR2b backfill RowsUpdated = %d, want 1", rep.RowsUpdated)
	}
	var remainingNulls int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM fact_records WHERE domain_family IS NULL`).Scan(&remainingNulls); err != nil || remainingNulls != 0 {
		t.Fatalf("remaining NULLs after backfill = (%d, %v), want (0, nil)", remainingNulls, err)
	}
	writerDB, err := sql.Open("pgx", notNullLiveSchemaDSN(t, ctx, db))
	if err != nil {
		t.Fatalf("open writer db: %v", err)
	}
	defer func() { _ = writerDB.Close() }()
	writerDB.SetMaxOpenConns(1)
	writerTx, err := writerDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin concurrent writer: %v", err)
	}
	defer func() { _ = writerTx.Rollback() }()
	if _, err := writerTx.ExecContext(ctx, `
		INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		VALUES ('nn-writer-open', $1, $2, 'file', 'code', 'nn-writer-open', 'git', 'nn-writer-open', $3, $3, FALSE, '{}'::jsonb)`,
		scopeID, genID, now); err != nil {
		t.Fatalf("concurrent writer INSERT: %v", err)
	}
	validateTx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin 516 validate tx: %v", err)
	}
	defer func() { _ = validateTx.Rollback() }()
	if _, err := validateTx.ExecContext(ctx, `SET LOCAL lock_timeout = '2s'`); err != nil {
		t.Fatalf("SET LOCAL lock_timeout: %v", err)
	}
	start516 := time.Now()
	if _, err := validateTx.ExecContext(ctx, migration516SQL); err != nil {
		t.Fatalf("apply migration 516 beside an open writer: %v", err)
	}
	if err := validateTx.Commit(); err != nil {
		t.Fatalf("commit 516 validate tx: %v", err)
	}
	t.Logf("migration 516 validated in %s beside an uncommitted concurrent writer", time.Since(start516))
	if err := writerTx.Rollback(); err != nil {
		t.Fatalf("rollback concurrent writer: %v", err)
	}
	if contype, convalidated, attnotnull := readNotNullLiveCatalog(t, ctx, db); contype != "n" || !convalidated || !attnotnull {
		t.Fatalf("post-516 catalog = (contype=%q, convalidated=%v, attnotnull=%v), want ('n', true, true)",
			contype, convalidated, attnotnull)
	}

	// (e) Re-running 515 and 516 plus repeated full ApplyBootstrap is a
	// clean idempotent no-op with the constraint still validated.
	if _, err := db.ExecContext(ctx, migration515SQL); err != nil {
		t.Fatalf("re-execute migration 515 SQL (idempotency): %v", err)
	}
	if _, err := db.ExecContext(ctx, migration516SQL); err != nil {
		t.Fatalf("re-execute migration 516 SQL (idempotency): %v", err)
	}
	if err := postgres.ApplyBootstrapWithoutContentSearchIndexes(ctx, store); err != nil {
		t.Fatalf("first full bootstrap re-apply (515/516 idempotency): %v", err)
	}
	if err := postgres.ApplyBootstrapWithoutContentSearchIndexes(ctx, store); err != nil {
		t.Fatalf("second full bootstrap re-apply (515/516 idempotency): %v", err)
	}
	if contype, convalidated, attnotnull := readNotNullLiveCatalog(t, ctx, db); contype != "n" || !convalidated || !attnotnull {
		t.Fatalf("post-reapply catalog = (contype=%q, convalidated=%v, attnotnull=%v), want ('n', true, true)",
			contype, convalidated, attnotnull)
	}

	// (f) Forward-compatibility: on PR4's partitioned shape (PARTITION BY
	// LIST (domain_family) with domain_family TEXT NOT NULL at CREATE
	// time), both guards skip. The proof creates a throwaway schema
	// holding a table literally named fact_records, pins that schema
	// first on search_path inside a rolled-back transaction, and
	// executes the actual migration515SQL/migration516SQL strings
	// against it: both must succeed and leave the constraint catalog
	// byte-identical (PostgreSQL 18 records inline NOT NULL on a
	// partitioned table as system-named pg_constraint rows, so a
	// validated fact_records_domain_family_not_null row already exists
	// at CREATE time; 515 must not add a second one and 516 must not
	// touch it). The schema name is a fixed prefix plus UnixNano, so
	// it needs no identifier quoting and never collides across runs.
	proofSchema := fmt.Sprintf("domain_family_pr4_proof_%d", time.Now().UnixNano())
	proofTx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin PR4 forward-compat proof tx: %v", err)
	}
	defer func() { _ = proofTx.Rollback() }()
	if _, err := proofTx.ExecContext(ctx, `CREATE SCHEMA `+proofSchema); err != nil {
		t.Fatalf("create PR4 forward-compat schema: %v", err)
	}
	if _, err := proofTx.ExecContext(ctx, `SET LOCAL search_path = `+proofSchema+`, pg_catalog`); err != nil {
		t.Fatalf("SET LOCAL search_path to PR4 proof schema: %v", err)
	}
	for _, stmt := range []string{
		`CREATE TABLE fact_records (
			fact_id text NOT NULL,
			domain_family text NOT NULL,
			payload jsonb NOT NULL DEFAULT '{}'::jsonb,
			PRIMARY KEY (domain_family, fact_id)
		) PARTITION BY LIST (domain_family)`,
		`CREATE TABLE fact_records_code PARTITION OF fact_records FOR VALUES IN ('code')`,
		`CREATE TABLE fact_records_default PARTITION OF fact_records DEFAULT`,
		`INSERT INTO fact_records (fact_id, domain_family) VALUES ('parted-1', 'code')`,
	} {
		if _, err := proofTx.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed PR4 partitioned forward-compat table: %v", err)
		}
	}
	// Sanity: the fixture really carries attnotnull, so a skip below
	// proves the attnotnull guard branch fired rather than a silent
	// no-op against an unexpected shape.
	var proofAttnotnull bool
	if err := proofTx.QueryRowContext(ctx, `
		SELECT a.attnotnull
		FROM pg_attribute a
		WHERE a.attrelid = 'fact_records'::regclass
		  AND a.attname = 'domain_family'
		  AND NOT a.attisdropped`).Scan(&proofAttnotnull); err != nil || !proofAttnotnull {
		t.Fatalf("PR4 proof domain_family attnotnull = (%v, %v), want (true, nil)", proofAttnotnull, err)
	}
	// The CREATE-time row must exist and already be validated, or the
	// byte-identical assertion below would prove nothing.
	var createTimeValidated bool
	if err := proofTx.QueryRowContext(ctx, `
		SELECT c.convalidated
		FROM pg_constraint c
		WHERE c.conrelid = 'fact_records'::regclass
		  AND c.conname = 'fact_records_domain_family_not_null'`).Scan(&createTimeValidated); err != nil || !createTimeValidated {
		t.Fatalf("PR4 proof CREATE-time constraint validated = (%v, %v), want (true, nil)", createTimeValidated, err)
	}
	constraintsBefore := snapshotNotNullLiveConstraints(t, ctx, proofTx)
	if _, err := proofTx.ExecContext(ctx, migration515SQL); err != nil {
		t.Fatalf("apply migration 515 to PR4 partitioned shape: %v", err)
	}
	if _, err := proofTx.ExecContext(ctx, migration516SQL); err != nil {
		t.Fatalf("apply migration 516 to PR4 partitioned shape: %v", err)
	}
	if constraintsAfter := snapshotNotNullLiveConstraints(t, ctx, proofTx); constraintsAfter != constraintsBefore {
		t.Fatalf("PR4 proof constraints changed: before %q, after %q", constraintsBefore, constraintsAfter)
	}
	if err := proofTx.Rollback(); err != nil {
		t.Fatalf("rollback PR4 forward-compat proof tx: %v", err)
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill/domain/family"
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

	// (e) Re-running 515 and 516 is a clean idempotent no-op with the
	// constraint still validated, while a repeated full ApplyBootstrap
	// applies 515/516/517/517b/519/520/521 idempotently and then fails
	// closed at the 522 cutover: this populated schema never converged
	// the partition backfill, so 522's ready-marker pre-check refuses
	// with live fact_records untouched (the dedicated PR4b cutover live
	// proof covers the converged path end to end).
	if _, err := db.ExecContext(ctx, migration515SQL); err != nil {
		t.Fatalf("re-execute migration 515 SQL (idempotency): %v", err)
	}
	if _, err := db.ExecContext(ctx, migration516SQL); err != nil {
		t.Fatalf("re-execute migration 516 SQL (idempotency): %v", err)
	}
	for _, step := range []string{"first", "second"} {
		err := postgres.ApplyBootstrapWithoutContentSearchIndexes(ctx, store)
		if err == nil || !strings.Contains(err.Error(), "ready marker fact_records_partition_shadow_ready_v1 is absent") {
			t.Fatalf("%s full bootstrap re-apply = %v, want the 522 ready-marker refusal", step, err)
		}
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

// TestFactRecordsDomainFamilyUpgradeDeferralAndCTIDBackfillLive proves #12911
// on live PG18: 515/516/517/517b defer (with live ON CONFLICT DO UPDATE
// succeeding on unbackfilled NULL rows), Tid Range/Tid Scan backfill
// converges from a legacy hex cursor, ctid frontier probe & WARN fallback
// work, and the next ApplyBootstrap applies 515/516/517/517b and then fails
// closed at the 522 cutover (the partition backfill never converged here,
// so 522's ready-marker pre-check refuses). PR4b fail-closed: 522 is never
// deferred and /readyz never falls back to 514 for it, so a PR4b binary
// (ON CONFLICT (domain_family, fact_id), 42P10 until 522 commits) cannot
// serve traffic before the cutover: the first bootstrap refuses at 522
// with the shadow absent, and CheckStatusReadiness errors both while
// 515/516/517/517b defer and after the post-backfill bootstrap stops at
// 522's ready-marker refusal.
func TestFactRecordsDomainFamilyUpgradeDeferralAndCTIDBackfillLive(t *testing.T) {
	ctx, db := openFactRecordsDomainFamilyNotNullLiveDB(t)
	const scopeID = "git-repository-scope:domain-family-12911-live"
	const genID = "generation:domain-family-12911-live"
	seedNotNullLiveScopeGen(t, ctx, db, scopeID, genID)

	for i := 1; i <= 6; i++ {
		insertNotNullLiveFact(t, ctx, db, fmt.Sprintf("df12911-null-%02d", i), scopeID, genID, "file", nil)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		SELECT 'df12911-set-' || lpad(g::text, 4, '0'), $1, $2, 'collector-aws-cloud.record', 'cloud_infra', 's-' || g, 'aws', 's-' || g, NOW(), NOW(), FALSE, jsonb_build_object('pad', repeat('x', 300))
		FROM generate_series(1, 600) AS g`, scopeID, genID); err != nil {
		t.Fatalf("seed multi-block non-null facts: %v", err)
	}
	if _, err := db.ExecContext(ctx, `ANALYZE fact_records`); err != nil {
		t.Fatalf("analyze fact_records: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO fact_records_domain_family_backfill_progress (marker_name, cursor_fact_id, sweep_rows_updated, sweep_number)
		VALUES ($1, '5ebc3cdd23d40ac2c3ad815ef18178967ba6073b915ae22c2a1e97c9a0c7bace', 100, 1)
		ON CONFLICT (marker_name) DO UPDATE SET cursor_fact_id = EXCLUDED.cursor_fact_id, sweep_rows_updated = EXCLUDED.sweep_rows_updated, sweep_number = 1`,
		family.MarkerName); err != nil {
		t.Fatalf("seed legacy hex cursor: %v", err)
	}

	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	store := postgres.SQLDB{DB: db}
	opts := postgres.BootstrapOptions{DeferContentSearchIndexes: true, Logger: logger}
	// PR4b fail-closed: 522 is never deferred, so the first bootstrap
	// defers 515/516/517/517b, applies 519-521, then refuses at the 522
	// cutover because 517's shadow is absent.
	if err := postgres.ApplyBootstrapWithOptions(ctx, store, opts); err == nil ||
		!strings.Contains(err.Error(), "partition cutover refused") ||
		!strings.Contains(err.Error(), "apply migration 517 first") {
		t.Fatalf("first ApplyBootstrap with residual NULL domain_family rows = %v, want the 522 shadow-absent refusal", err)
	}
	var notNullConstraintExists bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'fact_records'::regclass AND conname = 'fact_records_domain_family_not_null')`).Scan(&notNullConstraintExists); err != nil || notNullConstraintExists {
		t.Fatalf("deferred-515 constraint exists = (%v, %v), want (false, nil)", notNullConstraintExists, err)
	}
	// Regression proof: ON CONFLICT (fact_id) DO UPDATE touching an unbackfilled NULL row
	// without assigning domain_family must succeed while 515 is deferred (PG18 ExecConstraints
	// would raise SQLSTATE 23502 if 515 NOT VALID had applied before backfill completion).
	if _, err := db.ExecContext(ctx, `
		INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		VALUES ('df12911-null-01', $1, $2, 'file', 'code', 'df12911-null-01', 'git', 'df12911-null-01', NOW(), NOW(), FALSE, '{}'::jsonb)
		ON CONFLICT (fact_id) DO UPDATE SET ingested_at = EXCLUDED.ingested_at`, scopeID, genID); err != nil {
		t.Fatalf("ON CONFLICT DO UPDATE on unbackfilled NULL row must not hit 23502 while 515 is deferred: %v", err)
	}
	for _, want := range []string{"event_name=bootstrap.postgres.migration.deferred", "515_fact_records_domain_family_not_null_not_valid.sql", "516_fact_records_domain_family_not_null_validate.sql", "517_fact_records_partition_shadow.sql", "517b_fact_records_partition_delta_trigger.sql"} {
		if !strings.Contains(buf.String(), want) {
			t.Fatalf("bootstrap log missing %q:\n%s", want, buf.String())
		}
	}
	for line := range strings.Lines(buf.String()) {
		if strings.Contains(line, "migration.deferred") && strings.Contains(line, "522_fact_records_partition_cutover.sql") {
			t.Fatalf("bootstrap log must not defer 522:\n%s", buf.String())
		}
	}
	// PR4b fail-closed: /readyz never falls back to 514 for 522, so it
	// errors while 515/516/517/517b defer (522 uncommitted).
	if err := postgres.NewStatusStore(store).CheckStatusReadiness(ctx); err == nil {
		t.Fatal("CheckStatusReadiness while 515/516/517/517b deferred = nil, want fail-closed error (522 uncommitted)")
	}
	var triggerExists, deltaTableExists bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid = 'fact_records'::regclass AND tgname = 'fact_records_partition_delta_capture_trg' AND NOT tgisinternal), to_regclass(format('%I.fact_records_partition_delta', current_schema())) IS NOT NULL`).Scan(&triggerExists, &deltaTableExists); err != nil || triggerExists || deltaTableExists {
		t.Fatalf("517/517b state while NULL rows remain = (trigger=%v, delta=%v, err=%v), want (false, false, nil)", triggerExists, deltaTableExists, err)
	}
	const deferredReceiptCountSQL = `SELECT COUNT(*) FROM eshu_schema_migrations WHERE path LIKE '%515_fact_records_domain_family_not_null_not_valid.sql' OR path LIKE '%516_fact_records_domain_family_not_null_validate.sql' OR path LIKE '%517_fact_records_partition_shadow.sql' OR path LIKE '%517b_fact_records_partition_delta_trigger.sql'`
	var deferredReceipts int
	if err := db.QueryRowContext(ctx, deferredReceiptCountSQL).Scan(&deferredReceipts); err != nil || deferredReceipts != 0 {
		t.Fatalf("deferred migration receipts = (%d, %v), want (0, nil)", deferredReceipts, err)
	}
	// 519-521 apply before the 522 refusal; 522 itself records nothing.
	var midReceipts, cutoverReceipts int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM eshu_schema_migrations WHERE path LIKE '%519_collector_evidence_summary_materialization.sql' OR path LIKE '%520_collector_evidence_summary_fillfactor.sql' OR path LIKE '%521_drop_collector_evidence_summary_scope_gen_idx.sql'`).Scan(&midReceipts); err != nil || midReceipts != 3 {
		t.Fatalf("519-521 receipts after first bootstrap = (%d, %v), want (3, nil)", midReceipts, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM eshu_schema_migrations WHERE path LIKE '%522_fact_records_partition_cutover.sql'`).Scan(&cutoverReceipts); err != nil || cutoverReceipts != 0 {
		t.Fatalf("522 receipts after first bootstrap = (%d, %v), want (0, nil)", cutoverReceipts, err)
	}

	// Prove Tid Range Scan on SELECT and Tid Scan on UPDATE via EXPLAIN.
	var selPlan, updPlan string
	explainTx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin explain tx: %v", err)
	}
	if err := explainTx.QueryRowContext(ctx, `
		EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)
		SELECT ctid::text AS row_ctid, fact_id, fact_kind
		FROM fact_records
		WHERE ctid > '(0,0)'::tid AND ctid < '(4,1)'::tid AND domain_family IS NULL
		ORDER BY ctid ASC LIMIT 100`).Scan(&selPlan); err != nil {
		_ = explainTx.Rollback()
		t.Fatalf("EXPLAIN ctid select: %v", err)
	}
	var sampleCTID, sampleID, sampleKind string
	if err := explainTx.QueryRowContext(ctx, `SELECT ctid::text, fact_id, fact_kind FROM fact_records WHERE domain_family IS NULL LIMIT 1`).Scan(&sampleCTID, &sampleID, &sampleKind); err != nil {
		_ = explainTx.Rollback()
		t.Fatalf("read sample ctid: %v", err)
	}
	if err := explainTx.QueryRowContext(ctx, `
		EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)
		UPDATE fact_records AS f SET domain_family = v.domain_family
		FROM unnest($1::tid[], $2::text[], $3::text[], $4::text[]) AS v(row_ctid, fact_id, fact_kind, domain_family)
		WHERE f.ctid = v.row_ctid AND f.fact_id = v.fact_id AND f.domain_family IS NULL AND f.fact_kind = v.fact_kind`,
		array.StringArray{sampleCTID}, array.StringArray{sampleID}, array.StringArray{sampleKind}, array.StringArray{"code"}).Scan(&updPlan); err != nil {
		_ = explainTx.Rollback()
		t.Fatalf("EXPLAIN ctid update: %v", err)
	}
	_ = explainTx.Rollback()
	if !strings.Contains(selPlan, `"Node Type": "Tid Range Scan"`) {
		t.Fatalf("ctid SELECT did not use Tid Range Scan:\n%s", selPlan)
	}
	if !strings.Contains(updPlan, `"Node Type": "Tid Scan"`) {
		t.Fatalf("ctid UPDATE did not use Tid Scan:\n%s", updPlan)
	}

	// Partial batch 1 persists a real ctid: cursor with 4 NULL rows past it; re-running
	// bootstrap exercises the ctid frontier probe and malformed-ctid WARN fallback.
	repMid, err := family.RunPass(ctx, store, family.Options{BatchesPerPass: 1, PageSize: 2, BlocksPerBatch: 16})
	if err != nil || repMid.RowsUpdated != 2 || repMid.SweepComplete || !strings.HasPrefix(repMid.Cursor, "ctid:") {
		t.Fatalf("ctid partial batch = (%+v, %v), want RowsUpdated=2 SweepComplete=false ctid cursor", repMid, err)
	}
	if err := postgres.ApplyBootstrapWithOptions(ctx, store, opts); err == nil || !strings.Contains(err.Error(), "apply migration 517 first") {
		t.Fatalf("mid-backfill ApplyBootstrap (ctid frontier) = %v, want the 522 shadow-absent refusal", err)
	}
	if err := db.QueryRowContext(ctx, deferredReceiptCountSQL).Scan(&deferredReceipts); err != nil || deferredReceipts != 0 {
		t.Fatalf("ctid-frontier deferred receipts = (%d, %v), want (0, nil)", deferredReceipts, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE fact_records_domain_family_backfill_progress SET cursor_fact_id = 'ctid:(bad)' WHERE marker_name = $1`, family.MarkerName); err != nil {
		t.Fatalf("seed malformed ctid cursor: %v", err)
	}
	if err := postgres.ApplyBootstrapWithOptions(ctx, store, opts); err == nil || !strings.Contains(err.Error(), "apply migration 517 first") {
		t.Fatalf("mid-backfill ApplyBootstrap (malformed ctid) = %v, want the 522 shadow-absent refusal", err)
	}
	if !strings.Contains(buf.String(), "event_name=bootstrap.postgres.migration.deferral_frontier_probe_failed") {
		t.Fatalf("expected frontier probe warning in log:\n%s", buf.String())
	}
	if _, err := db.ExecContext(ctx, `UPDATE fact_records_domain_family_backfill_progress SET cursor_fact_id = $2 WHERE marker_name = $1`, family.MarkerName, repMid.Cursor); err != nil {
		t.Fatalf("restore ctid cursor: %v", err)
	}
	// Remainder of sweep 1 backfills the last 4 NULL rows; sweep 2 marks ready.
	rep1, err := family.RunPass(ctx, store, family.Options{BatchesPerPass: 10, PageSize: 2, BlocksPerBatch: 16})
	if err != nil || !rep1.SweepComplete || rep1.Ready || rep1.RowsUpdated != 4 || rep1.SweepNumber != 2 {
		t.Fatalf("ctid sweep 1 = (%+v, %v), want SweepComplete=true Ready=false RowsUpdated=4 SweepNumber=2", rep1, err)
	}
	// Sweep 2 sees 0 NULL rows -> stamps fact_records_domain_family_v1.
	rep2, err := family.RunPass(ctx, store, family.Options{BatchesPerPass: 10, PageSize: 2, BlocksPerBatch: 16})
	if err != nil || !rep2.SweepComplete || !rep2.Ready || !rep2.MarkedReady || rep2.RowsUpdated != 0 {
		t.Fatalf("ctid sweep 2 = (%+v, %v), want Ready=true MarkedReady=true RowsUpdated=0", rep2, err)
	}
	// Post-convergence fast path and readiness before second bootstrap.
	rep3, err := family.RunPass(ctx, store, family.Options{})
	if err != nil || !rep3.AlreadyReady || !rep3.Ready {
		t.Fatalf("ctid fast path = (%+v, %v), want AlreadyReady=true Ready=true", rep3, err)
	}
	// PR4b fail-closed: the domain backfill converging does not make a
	// 522 binary ready; only the 522 receipt does.
	if err := postgres.NewStatusStore(store).CheckStatusReadiness(ctx); err == nil {
		t.Fatal("CheckStatusReadiness after backfill ready before second bootstrap = nil, want fail-closed error (522 uncommitted)")
	}

	// Second ApplyBootstrap now applies 515 + 516 + 517 + 517b, records
	// all four receipts, and then fails closed at the 522 cutover: the
	// partition backfill never ran here, so 522's ready-marker pre-check
	// refuses with the heap, the validated NOT NULL constraint, and the
	// live 517b delta trigger untouched.
	if err := postgres.ApplyBootstrapWithoutContentSearchIndexes(ctx, store); err == nil || !strings.Contains(err.Error(), "ready marker fact_records_partition_shadow_ready_v1 is absent") {
		t.Fatalf("post-backfill ApplyBootstrap = %v, want the 522 ready-marker refusal", err)
	}
	// PR4b fail-closed: stopping at 522's ready-marker refusal still
	// leaves the binary not-ready; 519-521 applying is not enough.
	if err := postgres.NewStatusStore(store).CheckStatusReadiness(ctx); err == nil {
		t.Fatal("CheckStatusReadiness after post-backfill ApplyBootstrap = nil, want fail-closed error (522 uncommitted)")
	}
	if contype, convalidated, attnotnull := readNotNullLiveCatalog(t, ctx, db); contype != "n" || !convalidated || !attnotnull {
		t.Fatalf("post-backfill catalog = (%q, %v, %v), want ('n', true, true)", contype, convalidated, attnotnull)
	}
	if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid = 'fact_records'::regclass AND tgname = 'fact_records_partition_delta_capture_trg' AND NOT tgisinternal)`).Scan(&triggerExists); err != nil || !triggerExists {
		t.Fatalf("post-backfill 517b trigger exists = (%v, %v), want (true, nil)", triggerExists, err)
	}
	if err := db.QueryRowContext(ctx, deferredReceiptCountSQL).Scan(&deferredReceipts); err != nil || deferredReceipts != 4 {
		t.Fatalf("post-backfill migration receipts = (%d, %v), want (4, nil)", deferredReceipts, err)
	}
	insertNotNullLiveFact(t, ctx, db, "df12911-delta-1", scopeID, genID, "file", "code")
	var deltaRows int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM fact_records_partition_delta WHERE fact_id = 'df12911-delta-1' AND domain_family = 'code' AND op = 'I'`).Scan(&deltaRows); err != nil || deltaRows != 1 {
		t.Fatalf("517b delta capture count = (%d, %v), want (1, nil)", deltaRows, err)
	}
}

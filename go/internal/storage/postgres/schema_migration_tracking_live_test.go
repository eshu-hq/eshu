// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build integration

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
)

func TestBootstrapSkipsAppliedMigrationsUnderReaderLockLive(t *testing.T) {
	dsn := os.Getenv("ESHU_POSTGRES_TEST_DSN")
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to a disposable PostgreSQL database")
	}

	applyDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open apply connection: %v", err)
	}
	t.Cleanup(func() { _ = applyDB.Close() })
	blockerDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open blocker connection: %v", err)
	}
	t.Cleanup(func() { _ = blockerDB.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := ApplyBootstrap(ctx, SQLDB{DB: applyDB}); err != nil {
		t.Fatalf("first ApplyBootstrap: %v", err)
	}

	blocker, err := blockerDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin reader transaction: %v", err)
	}
	defer func() { _ = blocker.Rollback() }()
	var rows int
	if err := blocker.QueryRowContext(ctx, "SELECT count(*) FROM scope_generations").Scan(&rows); err != nil {
		t.Fatalf("hold scope_generations read lock: %v", err)
	}

	replayCtx, replayCancel := context.WithTimeout(ctx, 10*time.Second)
	defer replayCancel()
	if err := ApplyBootstrap(replayCtx, SQLDB{DB: applyDB}); err != nil {
		t.Fatalf("reapply completed schema while a reader holds ACCESS SHARE: %v", err)
	}
}

func TestBootstrapLedgerUsesCurrentSchemaLive(t *testing.T) {
	dsn := os.Getenv("ESHU_POSTGRES_TEST_DSN")
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to a disposable PostgreSQL database")
	}
	adminDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open admin connection: %v", err)
	}
	t.Cleanup(func() { _ = adminDB.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := ApplyBootstrap(ctx, SQLDB{DB: adminDB}); err != nil {
		t.Fatalf("apply public schema: %v", err)
	}
	schema := fmt.Sprintf("eshu_6738_ledger_scope_%d", time.Now().UnixNano())
	if _, err := adminDB.ExecContext(ctx, "CREATE SCHEMA "+quoteSQLIdentifier(schema)); err != nil {
		t.Fatalf("create isolated schema: %v", err)
	}
	t.Cleanup(func() {
		_, err := adminDB.ExecContext(context.Background(),
			"DROP SCHEMA IF EXISTS "+quoteSQLIdentifier(schema)+" CASCADE")
		if err != nil {
			t.Errorf("drop isolated schema: %v", err)
		}
	})
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse admin DSN: %v", err)
	}
	query := parsed.Query()
	query.Set("search_path", schema+",public")
	parsed.RawQuery = query.Encode()
	isolatedDB, err := sql.Open("pgx", parsed.String())
	if err != nil {
		t.Fatalf("open isolated schema: %v", err)
	}
	t.Cleanup(func() { _ = isolatedDB.Close() })
	if err := ApplyBootstrap(ctx, SQLDB{DB: isolatedDB}); err != nil {
		t.Fatalf("apply isolated schema: %v", err)
	}
	var receipts int
	if err := isolatedDB.QueryRowContext(ctx,
		"SELECT count(*) FROM "+quoteSQLIdentifier(schema)+".eshu_schema_migrations",
	).Scan(&receipts); err != nil {
		t.Fatalf("count isolated schema receipts: %v", err)
	}
	wantReceipts := 0
	for _, def := range BootstrapDefinitions() {
		if !def.PublicOnly {
			wantReceipts++
		}
	}
	if receipts != wantReceipts {
		t.Fatalf("isolated schema receipts = %d, want %d (PublicOnly 002 skipped)", receipts, wantReceipts)
	}
}

func TestBootstrapRejectsChangedRecordedMigrationBeforeDDLLive(t *testing.T) {
	dsn := os.Getenv("ESHU_POSTGRES_TEST_DSN")
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to a disposable PostgreSQL database")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := ApplyBootstrap(ctx, SQLDB{DB: db}); err != nil {
		t.Fatalf("apply bootstrap: %v", err)
	}

	definitions := BootstrapDefinitions()
	last := definitions[len(definitions)-1]
	if _, err := db.ExecContext(ctx,
		"UPDATE eshu_schema_migrations SET checksum_sha256 = $1 WHERE path = $2 AND variant = 'full'",
		strings.Repeat("0", 64), last.Path,
	); err != nil {
		t.Fatalf("plant checksum drift: %v", err)
	}
	t.Cleanup(func() {
		_, err := db.ExecContext(context.Background(),
			"UPDATE eshu_schema_migrations SET checksum_sha256 = $1 WHERE path = $2 AND variant = 'full'",
			migrationChecksum(last.SQL), last.Path,
		)
		if err != nil {
			t.Errorf("restore checksum: %v", err)
		}
	})

	reader, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin reader: %v", err)
	}
	defer func() { _ = reader.Rollback() }()
	var rows int
	if err := reader.QueryRowContext(ctx, "SELECT count(*) FROM scope_generations").Scan(&rows); err != nil {
		t.Fatalf("hold read lock: %v", err)
	}

	applyCtx, applyCancel := context.WithTimeout(ctx, 8*time.Second)
	defer applyCancel()
	err = ApplyBootstrap(applyCtx, SQLDB{DB: db})
	if err == nil || !strings.Contains(err.Error(), "checksum changed") {
		t.Fatalf("ApplyBootstrap() error = %v, want checksum drift before DDL", err)
	}
}

func TestBootstrapDeferredContentMigrationUpgradesToFullLive(t *testing.T) {
	dsn := os.Getenv("ESHU_POSTGRES_DEFERRED_TEST_DSN")
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DEFERRED_TEST_DSN to an empty disposable PostgreSQL database")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := ApplyBootstrapWithoutContentSearchIndexes(ctx, SQLDB{DB: db}); err != nil {
		t.Fatalf("apply deferred bootstrap: %v", err)
	}
	var exists bool
	if err := db.QueryRowContext(ctx,
		"SELECT to_regclass('content_files_content_trgm_idx') IS NOT NULL",
	).Scan(&exists); err != nil {
		t.Fatalf("inspect deferred index: %v", err)
	}
	if exists {
		t.Fatal("deferred bootstrap unexpectedly built the content trigram index")
	}

	reader, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin reader: %v", err)
	}
	var rows int
	if err := reader.QueryRowContext(ctx, "SELECT count(*) FROM content_files").Scan(&rows); err != nil {
		_ = reader.Rollback()
		t.Fatalf("hold content read lock: %v", err)
	}
	if err := ApplyBootstrapWithoutContentSearchIndexes(ctx, SQLDB{DB: db}); err != nil {
		_ = reader.Rollback()
		t.Fatalf("reapply deferred bootstrap under reader lock: %v", err)
	}
	if err := reader.Rollback(); err != nil {
		t.Fatalf("release reader: %v", err)
	}

	// Wave 2A (C6): a full bootstrap leaves a non-valid deferred receipt
	// untouched; EnsureContentSearchIndexes builds the indexes and the
	// following full bootstrap promotes the receipt ledger-only.
	if err := EnsureContentSearchIndexes(ctx, SQLDB{DB: db}); err != nil {
		t.Fatalf("build deferred content indexes: %v", err)
	}
	if err := ApplyBootstrap(ctx, SQLDB{DB: db}); err != nil {
		t.Fatalf("upgrade deferred bootstrap to full: %v", err)
	}
	if err := db.QueryRowContext(ctx,
		"SELECT to_regclass('content_files_content_trgm_idx') IS NOT NULL",
	).Scan(&exists); err != nil {
		t.Fatalf("inspect full index: %v", err)
	}
	if !exists {
		t.Fatal("full bootstrap omitted the content trigram index")
	}
	if err := db.QueryRowContext(ctx,
		"SELECT to_regclass('content_entities_name_trgm_idx') IS NOT NULL",
	).Scan(&exists); err != nil {
		t.Fatalf("inspect full entity-name index: %v", err)
	}
	if !exists {
		t.Fatal("full bootstrap omitted the entity-name trigram index")
	}
	var state string
	if err := db.QueryRowContext(ctx,
		"SELECT state FROM content_substring_index_state WHERE singleton",
	).Scan(&state); err != nil {
		t.Fatalf("inspect content index lifecycle: %v", err)
	}
	if state != "ready" {
		t.Fatalf("content index lifecycle = %q, want ready", state)
	}
	if err := db.QueryRowContext(ctx,
		"SELECT eshu_require_content_substring_indexes_ready()",
	).Scan(&exists); err != nil || !exists {
		t.Fatalf("content index readiness check = %t, %v", exists, err)
	}
	if err := ApplyBootstrapWithoutContentSearchIndexes(ctx, SQLDB{DB: db}); err != nil {
		t.Fatalf("deferred bootstrap after full schema: %v", err)
	}

	content := Definition{Name: "baseline", SQL: baselineSQLForTest()}
	for _, def := range BootstrapDefinitions() {
		if def.Path == "go/internal/storage/postgres/migrations/001_baseline.sql" {
			content = def
			break
		}
	}
	if _, err := db.ExecContext(ctx,
		"UPDATE eshu_schema_migrations SET checksum_sha256 = $1 WHERE path = $2 AND variant = 'full'",
		strings.Repeat("0", 64), content.Path,
	); err != nil {
		t.Fatalf("plant full checksum drift: %v", err)
	}
	t.Cleanup(func() {
		_, err := db.ExecContext(context.Background(),
			"UPDATE eshu_schema_migrations SET checksum_sha256 = $1 WHERE path = $2 AND variant = 'full'",
			migrationChecksum(content.SQL), content.Path,
		)
		if err != nil {
			t.Errorf("restore full checksum: %v", err)
		}
	})
	if err := ApplyBootstrapWithoutContentSearchIndexes(ctx, SQLDB{DB: db}); err == nil || !strings.Contains(err.Error(), "checksum changed") {
		t.Fatalf("deferred bootstrap error = %v, want full checksum drift", err)
	}
}

func TestBootstrapReplaysUntrackedExistingDatabaseOnceLive(t *testing.T) {
	dsn := os.Getenv("ESHU_POSTGRES_LEGACY_TEST_DSN")
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_LEGACY_TEST_DSN to an empty disposable PostgreSQL database")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	definitions := BootstrapDefinitions()
	if err := ApplyDefinitions(ctx, SQLDB{DB: db}, definitions); err != nil {
		t.Fatalf("apply legacy schema without migration ledger: %v", err)
	}
	legacyStarted := time.Now()
	if err := ApplyDefinitions(ctx, SQLDB{DB: db}, definitions); err != nil {
		t.Fatalf("replay legacy schema without migration ledger: %v", err)
	}
	t.Logf("empty-corpus legacy replay duration: %s", time.Since(legacyStarted))
	if err := ApplyBootstrap(ctx, SQLDB{DB: db}); err != nil {
		t.Fatalf("replay and track legacy schema: %v", err)
	}
	var recorded int
	if err := db.QueryRowContext(ctx,
		"SELECT count(*) FROM eshu_schema_migrations WHERE variant = 'full'",
	).Scan(&recorded); err != nil {
		t.Fatalf("count recorded migrations: %v", err)
	}
	if recorded != len(definitions) {
		t.Fatalf("recorded migrations = %d, want %d", recorded, len(definitions))
	}

	reader, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin reader: %v", err)
	}
	defer func() { _ = reader.Rollback() }()
	var rows int
	if err := reader.QueryRowContext(ctx, "SELECT count(*) FROM scope_generations").Scan(&rows); err != nil {
		t.Fatalf("hold scope_generations read lock: %v", err)
	}
	trackedStarted := time.Now()
	if err := ApplyBootstrap(ctx, SQLDB{DB: db}); err != nil {
		t.Fatalf("reapply recorded schema under reader lock: %v", err)
	}
	t.Logf("empty-corpus tracked replay duration: %s", time.Since(trackedStarted))
}

func TestBootstrapPreservesReceiptsAfterLaterMigrationFailureLive(t *testing.T) {
	dsn := os.Getenv("ESHU_POSTGRES_RETRY_TEST_DSN")
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_RETRY_TEST_DSN to an empty disposable PostgreSQL database")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	definitions := []Definition{
		{Name: "first", Path: "test/001_first.sql", SQL: "CREATE TABLE first_migration (id INT)"},
		{Name: "second", Path: "test/002_second.sql", SQL: "INVALID SQL"},
	}
	if err := applyBootstrapDefinitionsWith(ctx, SQLDB{DB: db}, definitions, slog.Default(), schemaBootstrapCoordination{}); err == nil {
		t.Fatal("first apply unexpectedly succeeded")
	}
	var recorded int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM eshu_schema_migrations").Scan(&recorded); err != nil {
		t.Fatalf("count retained receipts: %v", err)
	}
	if recorded != 1 {
		t.Fatalf("retained receipts = %d, want 1", recorded)
	}
	definitions[1].SQL = "CREATE TABLE second_migration (id INT)"
	if err := applyBootstrapDefinitionsWith(ctx, SQLDB{DB: db}, definitions, slog.Default(), schemaBootstrapCoordination{}); err != nil {
		t.Fatalf("resume after later migration failure: %v", err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM eshu_schema_migrations").Scan(&recorded); err != nil {
		t.Fatalf("count final receipts: %v", err)
	}
	if recorded != 2 {
		t.Fatalf("final receipts = %d, want 2", recorded)
	}
}

// seedLegacySquashLedger rewrites a freshly bootstrapped baseline ledger
// into its pre-squash shape: baseline receipts removed, legacy 004/555b/
// 557 receipts planted at their shipped pins. The catalog itself already
// matches the final pre-squash state (the baseline is equivalent), which
// is exactly the QA environment clone situation adoption must recognize.
func seedLegacySquashLedger(t *testing.T, ctx context.Context, db *sql.DB, deferred004 bool) {
	t.Helper()
	if _, err := db.ExecContext(ctx, "DELETE FROM eshu_schema_migrations"); err != nil {
		t.Fatalf("clear baseline receipts: %v", err)
	}
	rows := []struct{ path, variant, checksum string }{
		{legacy557Path, "full", legacy557Checksum},
		{legacy559Path, "full", legacy559Checksum},
		{legacy555BPath, "full", legacy555BChecksum},
	}
	if deferred004 {
		rows = append(rows, struct{ path, variant, checksum string }{
			legacy004Path, "deferred", legacy004DeferredAliasChecksum,
		})
	} else {
		rows = append(rows, struct{ path, variant, checksum string }{
			legacy004Path, "full", "236862da7ff45760fad77bd97d7bb82d323f0f3509e52032def81da77476b1cc",
		})
	}
	for _, row := range rows {
		if _, err := db.ExecContext(ctx,
			"INSERT INTO eshu_schema_migrations (path, variant, checksum_sha256) VALUES ($1, $2, $3)",
			row.path, row.variant, row.checksum,
		); err != nil {
			t.Fatalf("plant legacy receipt %s: %v", row.path, err)
		}
	}
}

func baselineReceiptCount(t *testing.T, ctx context.Context, db *sql.DB, path string) (full, deferred int) {
	t.Helper()
	for _, variant := range []string{"full", "deferred"} {
		var n int
		if err := db.QueryRowContext(ctx,
			"SELECT count(*) FROM eshu_schema_migrations WHERE path = $1 AND variant = $2", path, variant,
		).Scan(&n); err != nil {
			t.Fatalf("count %s/%s receipts: %v", path, variant, err)
		}
		if variant == "full" {
			full = n
		} else {
			deferred = n
		}
	}
	return full, deferred
}

// TestBootstrapAdoptsV1BaselinesOnPreSquashSchemaLive is the Wave 2A
// clone drill (C3-C5, C11.4): a database at the pre-squash tip adopts
// 001+002 ledger-only (zero DDL, proven by a dropped index staying
// dropped), applies 003, keeps every legacy receipt, and is idempotent.
func TestBootstrapAdoptsV1BaselinesOnPreSquashSchemaLive(t *testing.T) {
	dsn := os.Getenv("ESHU_POSTGRES_TEST_DSN")
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to a disposable PostgreSQL database")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	// These adoption proofs share the DSN database with sibling proofs;
	// start from a clean ledger so leftover legacy rows from an earlier
	// proof in the same run cannot route the fresh apply into adoption.
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS eshu_schema_migrations (
		path TEXT NOT NULL, variant TEXT NOT NULL, checksum_sha256 TEXT NOT NULL,
		applied_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp())`); err != nil {
		t.Fatalf("ensure ledger table: %v", err)
	}
	if _, err := db.ExecContext(ctx, "DELETE FROM eshu_schema_migrations"); err != nil {
		t.Fatalf("clear leftover ledger rows: %v", err)
	}
	if _, err := db.ExecContext(ctx, "DROP TABLE IF EXISTS aws_freshness_triggers, gcp_freshness_triggers, incident_freshness_triggers, cicd_actions_deliveries"); err != nil {
		t.Fatalf("drop leftover retired tables: %v", err)
	}
	if err := ApplyBootstrap(ctx, SQLDB{DB: db}); err != nil {
		t.Fatalf("apply fresh baseline: %v", err)
	}
	seedLegacySquashLedger(t, ctx, db, false)
	// Zero-DDL proof: drop a baseline index; ledger-only adoption must
	// NOT recreate it (an executing 001 would).
	if _, err := db.ExecContext(ctx, "DROP INDEX content_files_content_trgm_idx"); err != nil {
		t.Fatalf("drop sentinel index: %v", err)
	}
	if err := ApplyBootstrap(ctx, SQLDB{DB: db}); err != nil {
		t.Fatalf("adopt baselines: %v", err)
	}
	var exists bool
	if err := db.QueryRowContext(ctx, "SELECT to_regclass('content_files_content_trgm_idx') IS NOT NULL").Scan(&exists); err != nil {
		t.Fatalf("inspect sentinel index: %v", err)
	}
	if exists {
		t.Fatal("adoption executed 001 DDL (sentinel index recreated); want ledger-only adoption")
	}
	if full, deferred := baselineReceiptCount(t, ctx, db, migrations.BaselinePath); full != 1 || deferred != 0 {
		t.Fatalf("001 receipts full=%d deferred=%d, want 1/0", full, deferred)
	}
	if full, deferred := baselineReceiptCount(t, ctx, db, migrations.BaselinePublicOnlyPath); full != 1 || deferred != 0 {
		t.Fatalf("002 receipts full=%d deferred=%d, want 1/0", full, deferred)
	}
	const path003 = "go/internal/storage/postgres/migrations/003_kubernetes_live_object_ownership_current.sql"
	if full, _ := baselineReceiptCount(t, ctx, db, path003); full != 1 {
		t.Fatalf("003 receipts full=%d, want 1 (applied idempotently)", full)
	}
	if full, _ := baselineReceiptCount(t, ctx, db, migrations.CurrentPath); full != 1 {
		t.Fatalf("current migration receipts full=%d, want 1 (applied idempotently)", full)
	}
	if full, _ := baselineReceiptCount(t, ctx, db, legacy557Path); full != 1 {
		t.Fatalf("legacy 557 receipt lost: full=%d", full)
	}
	if err := ApplyBootstrap(ctx, SQLDB{DB: db}); err != nil {
		t.Fatalf("second (idempotent) ApplyBootstrap: %v", err)
	}
	// 597-row starting point: a database that already applied pre-squash
	// 558 (byte-identical to 003, same checksum pin) instead of 003.
	// Adoption state is already in place; 003 must re-apply cleanly as a
	// no-op and the 558 receipt must survive untouched.
	if _, err := db.ExecContext(ctx, "DELETE FROM eshu_schema_migrations WHERE path = $1", path003); err != nil {
		t.Fatalf("rewind 003 receipt: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		"INSERT INTO eshu_schema_migrations (path, variant, checksum_sha256) VALUES ($1, 'full', $2)",
		"go/internal/storage/postgres/migrations/558_kubernetes_live_object_ownership_current.sql",
		migrationChecksum(migrationSQLForCurrent003()),
	); err != nil {
		t.Fatalf("plant 558 receipt: %v", err)
	}
	if err := ApplyBootstrap(ctx, SQLDB{DB: db}); err != nil {
		t.Fatalf("apply over 597-row ledger: %v", err)
	}
	if full, _ := baselineReceiptCount(t, ctx, db, path003); full != 1 {
		t.Fatalf("003 receipts after 597 drill full=%d, want 1", full)
	}
	if full, _ := baselineReceiptCount(t, ctx, db, "go/internal/storage/postgres/migrations/558_kubernetes_live_object_ownership_current.sql"); full != 1 {
		t.Fatalf("558 receipt lost in 597 drill: full=%d", full)
	}
	if err := statusstore.NewStatusStore(statusstore.SQLQueryer{DB: db}).CheckStatusReadiness(ctx); err != nil {
		t.Fatalf("readiness after adoption: %v", err)
	}
}

// TestBootstrapAdoptsDeferredBaselineOnDeferred004Live covers C4.5/C6:
// a pre-squash database whose only 004 receipt is the (pre-#8028 aliased)
// deferred variant, with no valid trigram indexes, adopts 001 as
// deferred -- never full. EnsureContentSearchIndexes then builds the
// indexes and the next full bootstrap promotes ledger-only.
func TestBootstrapAdoptsDeferredBaselineOnDeferred004Live(t *testing.T) {
	dsn := os.Getenv("ESHU_POSTGRES_TEST_DSN")
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to a disposable PostgreSQL database")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	// These adoption proofs share the DSN database with sibling proofs;
	// start from a clean ledger so leftover legacy rows from an earlier
	// proof in the same run cannot route the fresh apply into adoption.
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS eshu_schema_migrations (
		path TEXT NOT NULL, variant TEXT NOT NULL, checksum_sha256 TEXT NOT NULL,
		applied_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp())`); err != nil {
		t.Fatalf("ensure ledger table: %v", err)
	}
	if _, err := db.ExecContext(ctx, "DELETE FROM eshu_schema_migrations"); err != nil {
		t.Fatalf("clear leftover ledger rows: %v", err)
	}
	if _, err := db.ExecContext(ctx, "DROP TABLE IF EXISTS aws_freshness_triggers, gcp_freshness_triggers, incident_freshness_triggers, cicd_actions_deliveries"); err != nil {
		t.Fatalf("drop leftover retired tables: %v", err)
	}
	if err := ApplyBootstrap(ctx, SQLDB{DB: db}); err != nil {
		t.Fatalf("apply fresh baseline: %v", err)
	}
	seedLegacySquashLedger(t, ctx, db, true)
	for _, idx := range []string{
		"content_files_content_trgm_idx", "content_entities_source_trgm_idx",
		"content_entities_name_trgm_idx", "content_files_relative_path_trgm_idx",
	} {
		if _, err := db.ExecContext(ctx, "DROP INDEX IF EXISTS "+idx); err != nil {
			t.Fatalf("drop %s: %v", idx, err)
		}
	}
	if _, err := db.ExecContext(ctx,
		"UPDATE content_substring_index_state SET state = 'not_built', build_completed_at = NULL WHERE singleton",
	); err != nil {
		t.Fatalf("reset content index state: %v", err)
	}
	if err := ApplyBootstrap(ctx, SQLDB{DB: db}); err != nil {
		t.Fatalf("adopt deferred baseline: %v", err)
	}
	if full, deferred := baselineReceiptCount(t, ctx, db, migrations.BaselinePath); full != 0 || deferred != 1 {
		t.Fatalf("001 receipts full=%d deferred=%d, want 0/1 (deferred adoption)", full, deferred)
	}
	if err := EnsureContentSearchIndexes(ctx, SQLDB{DB: db}); err != nil {
		t.Fatalf("EnsureContentSearchIndexes: %v", err)
	}
	// Sentinel: drop a non-trigram index; ledger-only promotion must not
	// recreate it.
	if _, err := db.ExecContext(ctx, "DROP INDEX content_files_content_trgm_idx"); err != nil {
		t.Fatalf("drop sentinel index: %v", err)
	}
	if err := EnsureContentSearchIndexes(ctx, SQLDB{DB: db}); err != nil {
		t.Fatalf("rebuild sentinel index: %v", err)
	}
	if _, err := db.ExecContext(ctx, "DROP INDEX ingestion_scopes_pkey"); err != nil {
		// pkey cannot drop; use a plain index instead when present.
		if _, err2 := db.ExecContext(ctx, "DROP INDEX IF EXISTS scope_generations_active_pending_activity_idx"); err2 != nil {
			t.Fatalf("drop sentinel: %v / %v", err, err2)
		}
	}
	if err := ApplyBootstrap(ctx, SQLDB{DB: db}); err != nil {
		t.Fatalf("promote deferred baseline: %v", err)
	}
	if full, deferred := baselineReceiptCount(t, ctx, db, migrations.BaselinePath); full != 1 || deferred != 1 {
		t.Fatalf("001 receipts after promotion full=%d deferred=%d, want 1/1", full, deferred)
	}
	var exists bool
	if err := db.QueryRowContext(ctx,
		"SELECT to_regclass('scope_generations_active_pending_activity_idx') IS NOT NULL",
	).Scan(&exists); err != nil {
		t.Fatalf("inspect promotion sentinel: %v", err)
	}
	if exists {
		t.Fatal("promotion executed 001 DDL (sentinel index recreated); want ledger-only promotion")
	}
	if err := statusstore.NewStatusStore(statusstore.SQLQueryer{DB: db}).CheckStatusReadiness(ctx); err != nil {
		t.Fatalf("readiness after promotion: %v", err)
	}
}

// TestBootstrapAdoptionFailsClosedOnInvalidIndexLive covers the C4
// invalid-index predicate: adoption refuses and names the index.
func TestBootstrapAdoptionFailsClosedOnInvalidIndexLive(t *testing.T) {
	dsn := os.Getenv("ESHU_POSTGRES_TEST_DSN")
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to a disposable PostgreSQL database")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	// These adoption proofs share the DSN database with sibling proofs;
	// start from a clean ledger so leftover legacy rows from an earlier
	// proof in the same run cannot route the fresh apply into adoption.
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS eshu_schema_migrations (
		path TEXT NOT NULL, variant TEXT NOT NULL, checksum_sha256 TEXT NOT NULL,
		applied_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp())`); err != nil {
		t.Fatalf("ensure ledger table: %v", err)
	}
	if _, err := db.ExecContext(ctx, "DELETE FROM eshu_schema_migrations"); err != nil {
		t.Fatalf("clear leftover ledger rows: %v", err)
	}
	if _, err := db.ExecContext(ctx, "DROP TABLE IF EXISTS aws_freshness_triggers, gcp_freshness_triggers, incident_freshness_triggers, cicd_actions_deliveries"); err != nil {
		t.Fatalf("drop leftover retired tables: %v", err)
	}
	if err := ApplyBootstrap(ctx, SQLDB{DB: db}); err != nil {
		t.Fatalf("apply fresh baseline: %v", err)
	}
	seedLegacySquashLedger(t, ctx, db, false)
	if _, err := db.ExecContext(ctx,
		"UPDATE pg_index SET indisvalid = false WHERE indexrelid = 'content_files_content_trgm_idx'::regclass",
	); err != nil {
		t.Fatalf("plant invalid index: %v", err)
	}
	err = ApplyBootstrap(ctx, SQLDB{DB: db})
	if err == nil || !strings.Contains(err.Error(), "content_files_content_trgm_idx") {
		t.Fatalf("ApplyBootstrap() error = %v, want fail-closed naming the invalid index", err)
	}
	if _, err := db.ExecContext(ctx,
		"UPDATE pg_index SET indisvalid = true WHERE indexrelid = 'content_files_content_trgm_idx'::regclass",
	); err != nil {
		t.Fatalf("restore index validity: %v", err)
	}
}

// TestBootstrapAdoptionFailsClosedWithout559Live covers the 559
// predicate: a pre-squash database that stopped before 559 (no 559
// receipt, retired webhook trigger table still present) must fail
// closed instead of adopting 001 over the orphaned table.
func TestBootstrapAdoptionFailsClosedWithout559Live(t *testing.T) {
	dsn := os.Getenv("ESHU_POSTGRES_TEST_DSN")
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to a disposable PostgreSQL database")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	// These adoption proofs share the DSN database with sibling proofs;
	// start from a clean ledger so leftover legacy rows from an earlier
	// proof in the same run cannot route the fresh apply into adoption.
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS eshu_schema_migrations (
		path TEXT NOT NULL, variant TEXT NOT NULL, checksum_sha256 TEXT NOT NULL,
		applied_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp())`); err != nil {
		t.Fatalf("ensure ledger table: %v", err)
	}
	if _, err := db.ExecContext(ctx, "DELETE FROM eshu_schema_migrations"); err != nil {
		t.Fatalf("clear leftover ledger rows: %v", err)
	}
	if _, err := db.ExecContext(ctx, "DROP TABLE IF EXISTS aws_freshness_triggers, gcp_freshness_triggers, incident_freshness_triggers, cicd_actions_deliveries"); err != nil {
		t.Fatalf("drop leftover retired tables: %v", err)
	}
	if err := ApplyBootstrap(ctx, SQLDB{DB: db}); err != nil {
		t.Fatalf("apply fresh baseline: %v", err)
	}
	seedLegacySquashLedger(t, ctx, db, false)
	if _, err := db.ExecContext(ctx, "DELETE FROM eshu_schema_migrations WHERE path = $1", legacy559Path); err != nil {
		t.Fatalf("remove 559 receipt: %v", err)
	}
	if _, err := db.ExecContext(ctx, "CREATE TABLE aws_freshness_triggers (id INT)"); err != nil {
		t.Fatalf("plant retired table: %v", err)
	}
	defer func() {
		if _, err := db.ExecContext(ctx, "DROP TABLE IF EXISTS aws_freshness_triggers"); err != nil {
			t.Logf("cleanup retired table: %v", err)
		}
	}()
	err = ApplyBootstrap(ctx, SQLDB{DB: db})
	if err == nil || !strings.Contains(err.Error(), "559") {
		t.Fatalf("ApplyBootstrap() error = %v, want fail-closed naming 559", err)
	}
	if full, deferred := baselineReceiptCount(t, ctx, db, migrations.BaselinePath); full != 0 || deferred != 0 {
		t.Fatalf("001 receipts full=%d deferred=%d after refused adoption, want none", full, deferred)
	}
}

// TestBootstrapAdoptionFailsClosedOnUnknownDeferred004Live covers the
// deferred-004 predicate: a deferred 004 receipt whose checksum
// matches neither known pin must fail closed rather than fall through
// to adopting 001 as full.
func TestBootstrapAdoptionFailsClosedOnUnknownDeferred004Live(t *testing.T) {
	dsn := os.Getenv("ESHU_POSTGRES_TEST_DSN")
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to a disposable PostgreSQL database")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	// These adoption proofs share the DSN database with sibling proofs;
	// start from a clean ledger so leftover legacy rows from an earlier
	// proof in the same run cannot route the fresh apply into adoption.
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS eshu_schema_migrations (
		path TEXT NOT NULL, variant TEXT NOT NULL, checksum_sha256 TEXT NOT NULL,
		applied_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp())`); err != nil {
		t.Fatalf("ensure ledger table: %v", err)
	}
	if _, err := db.ExecContext(ctx, "DELETE FROM eshu_schema_migrations"); err != nil {
		t.Fatalf("clear leftover ledger rows: %v", err)
	}
	if _, err := db.ExecContext(ctx, "DROP TABLE IF EXISTS aws_freshness_triggers, gcp_freshness_triggers, incident_freshness_triggers, cicd_actions_deliveries"); err != nil {
		t.Fatalf("drop leftover retired tables: %v", err)
	}
	if err := ApplyBootstrap(ctx, SQLDB{DB: db}); err != nil {
		t.Fatalf("apply fresh baseline: %v", err)
	}
	seedLegacySquashLedger(t, ctx, db, true)
	if _, err := db.ExecContext(ctx,
		"UPDATE eshu_schema_migrations SET checksum_sha256 = $1 WHERE path = $2 AND variant = 'deferred'",
		strings.Repeat("0", 64), legacy004Path,
	); err != nil {
		t.Fatalf("tamper deferred 004 checksum: %v", err)
	}
	err = ApplyBootstrap(ctx, SQLDB{DB: db})
	if err == nil || !strings.Contains(err.Error(), "deferred 004") {
		t.Fatalf("ApplyBootstrap() error = %v, want fail-closed naming deferred 004", err)
	}
	if full, deferred := baselineReceiptCount(t, ctx, db, migrations.BaselinePath); full != 0 || deferred != 0 {
		t.Fatalf("001 receipts full=%d deferred=%d after refused adoption, want none", full, deferred)
	}
}

func migrationSQLForCurrent003() string {
	for _, def := range BootstrapDefinitions() {
		if def.Path == "go/internal/storage/postgres/migrations/003_kubernetes_live_object_ownership_current.sql" {
			return def.SQL
		}
	}
	return ""
}

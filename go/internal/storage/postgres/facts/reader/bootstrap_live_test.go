// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reader

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// TestApplyBootstrapActiveFactKindIndexIdempotentAndReadyLive proves a first
// and second ApplyBootstrap leave migration 017 recorded and
// StatusStore.CheckStatusReadiness passing.
func TestApplyBootstrapActiveFactKindIndexIdempotentAndReadyLive(t *testing.T) {
	db := postgresproof.OpenIsolatedSchema(t, liveDSN(t), "factreaderboot", func(ctx context.Context, db *sql.DB) error {
		return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: db})
	})
	ctx := context.Background()
	if err := postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("second ApplyBootstrap: %v", err)
	}
	if err := statusstore.NewStatusStore(statusstore.SQLQueryer{DB: db}).CheckStatusReadiness(ctx); err != nil {
		t.Fatalf("CheckStatusReadiness() after migration 017: %v", err)
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM eshu_schema_migrations WHERE path = $1`, migrations.CurrentPath).Scan(&n); err != nil {
		t.Fatalf("count current migration receipt: %v", err)
	}
	if n != 1 {
		t.Fatalf("current migration receipts = %d, want 1", n)
	}
	if got := mustCount(t, db, `SELECT count(*) FROM pg_inherits WHERE inhparent = to_regclass(format('%I.%I', current_schema(), 'fact_records_active_fact_kind_idx'))`); got != 8 {
		t.Fatalf("attached leaf indexes = %d, want 8", got)
	}
	var parentValid bool
	if err := db.QueryRowContext(ctx, `SELECT indisvalid FROM pg_index WHERE indexrelid = to_regclass(format('%I.%I', current_schema(), 'fact_records_active_fact_kind_idx'))`).Scan(&parentValid); err != nil {
		t.Fatalf("read parent index validity: %v", err)
	}
	if !parentValid {
		t.Fatal("fact_records_active_fact_kind_idx indisvalid = false after migration 017")
	}

	t.Run("migration_017_fails_closed_when_leaf_index_is_missing", func(t *testing.T) {
		incomplete := postgresproof.OpenIsolatedSchema(t, liveDSN(t), "factreader017fail", func(ctx context.Context, db *sql.DB) error {
			return applyLiveSchemaThrough(ctx, db, "015_fact_records_reducer_derived_active_fact_kind_idx.sql")
		})
		var attachSQL string
		for _, def := range migrations.BootstrapDefinitions() {
			if def.Path == migrations.CurrentPath {
				attachSQL = def.SQL
				break
			}
		}
		if attachSQL == "" {
			t.Fatalf("missing migration %s", migrations.CurrentPath)
		}
		if _, err := incomplete.ExecContext(ctx, attachSQL); err == nil {
			t.Fatal("executing migration 017 with missing leaf 016 succeeded, want fail-closed RAISE EXCEPTION")
		}
	})
}

// TestConcurrentFactWriterDuringActiveFactKindIndexBuildLive holds a DML
// writer transaction open on fact_records_code until migration 010's
// CREATE INDEX CONCURRENTLY is visible in pg_stat_progress_create_index, then
// requires a second writer to insert under a 500ms lock_timeout. Schema and
// receipts are applied through 009 so ApplyBootstrap starts at 010: a
// fact_records_code writer also stalls 009's concurrent build.
func TestConcurrentFactWriterDuringActiveFactKindIndexBuildLive(t *testing.T) {
	db := postgresproof.OpenIsolatedSchema(t, liveDSN(t), "factreaderwriter", func(ctx context.Context, db *sql.DB) error {
		return applyLiveSchemaThrough(ctx, db, "009_fact_records_cloud_infra_active_fact_kind_idx.sql")
	})
	insertLiveScope(t, db, "writer-scope", "writer-gen")
	insertLiveGeneration(t, db, "writer-gen", "writer-scope", "active", false, "c1", "")
	insertLiveFact(t, db, "writer-seed", "writer-scope", "writer-gen", "file", "seed", false, `{}`)

	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("begin writer: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`INSERT INTO fact_records_code
		(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		VALUES ('writer-open', 'writer-scope', 'writer-gen', 'file', fact_domain_family('file'), 'open', 'git', 'open', now(), now(), FALSE, '{}'::jsonb)`); err != nil {
		t.Fatalf("writer insert before bootstrap: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		done <- postgres.ApplyBootstrap(context.Background(), postgres.SQLDB{DB: db})
	}()

	waitForConcurrentIndexBuild(t, db, "fact_records_code", done, 30*time.Second)
	time.Sleep(200 * time.Millisecond)
	var stillRunning bool
	if err := db.QueryRow(`
SELECT EXISTS (
	SELECT 1
	FROM pg_stat_progress_create_index AS progress
	JOIN pg_class AS rel ON rel.oid = progress.relid
	JOIN pg_namespace AS ns ON ns.oid = rel.relnamespace
	WHERE ns.nspname = current_schema()
	  AND rel.relname = 'fact_records_code'
	  AND progress.command = 'CREATE INDEX CONCURRENTLY'
)`).Scan(&stillRunning); err != nil {
		t.Fatalf("recheck 010 progress: %v", err)
	}
	if !stillRunning {
		t.Fatal("010 finished while the fact_records_code writer was still open")
	}

	writer2, err := db.Begin()
	if err != nil {
		t.Fatalf("begin second writer: %v", err)
	}
	defer func() { _ = writer2.Rollback() }()
	if _, err := writer2.Exec(`SET LOCAL lock_timeout = '500ms'`); err != nil {
		t.Fatalf("set second writer lock_timeout: %v", err)
	}
	started := time.Now()
	if _, err := writer2.Exec(`INSERT INTO fact_records_code
		(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		VALUES ('writer-during', 'writer-scope', 'writer-gen', 'file', fact_domain_family('file'), 'during', 'git', 'during', now(), now(), FALSE, '{}'::jsonb)`); err != nil {
		t.Fatalf("second writer blocked or failed while 010 held fact_records_code: %v", err)
	}
	if elapsed := time.Since(started); elapsed > 500*time.Millisecond {
		t.Fatalf("second writer insert took %s, want under 500ms lock_timeout", elapsed)
	}
	if err := writer2.Commit(); err != nil {
		t.Fatalf("second writer commit: %v", err)
	}
	select {
	case err := <-done:
		t.Fatalf("ApplyBootstrap finished before held writer committed: %v", err)
	default:
	}

	if err := tx.Commit(); err != nil {
		t.Fatalf("writer commit: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ApplyBootstrap during concurrent writer: %v", err)
		}
	case <-time.After(4 * time.Minute):
		t.Fatal("ApplyBootstrap did not finish after the concurrent writer committed")
	}

	ctx := context.Background()
	if err := statusstore.NewStatusStore(statusstore.SQLQueryer{DB: db}).CheckStatusReadiness(ctx); err != nil {
		t.Fatalf("CheckStatusReadiness() after concurrent 008-017: %v", err)
	}
	if got := mustCount(t, db, `SELECT count(*) FROM pg_inherits WHERE inhparent = to_regclass(format('%I.%I', current_schema(), 'fact_records_active_fact_kind_idx'))`); got != 8 {
		t.Fatalf("attached leaf indexes = %d, want 8", got)
	}
	var parentValid bool
	if err := db.QueryRowContext(ctx, `SELECT indisvalid FROM pg_index WHERE indexrelid = to_regclass(format('%I.%I', current_schema(), 'fact_records_active_fact_kind_idx'))`).Scan(&parentValid); err != nil {
		t.Fatalf("read parent index validity: %v", err)
	}
	if !parentValid {
		t.Fatal("fact_records_active_fact_kind_idx indisvalid = false after migration 017")
	}
}

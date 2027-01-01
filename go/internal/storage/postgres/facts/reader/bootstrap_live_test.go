// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reader

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// TestApplyBootstrapActiveFactKindIndexIdempotentAndReadyLive proves a first
// and second ApplyBootstrap leave migration 028 recorded and
// StatusStore.CheckStatusReadiness passing, that upgrading from an existing
// 001-017 database (or an interrupted 009-016 state with detached v1 leaves)
// replaces the v1 domain_family-led index with the v2 shape, and that
// migration 028 fails closed when a leaf index is missing.
func TestApplyBootstrapActiveFactKindIndexIdempotentAndReadyLive(t *testing.T) {
	db := postgresproof.OpenIsolatedSchema(t, liveDSN(t), "factreaderboot", func(ctx context.Context, db *sql.DB) error {
		return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: db})
	})
	ctx := context.Background()
	if err := postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("second ApplyBootstrap: %v", err)
	}
	if err := statusstore.NewStatusStore(statusstore.SQLQueryer{DB: db}).CheckStatusReadiness(ctx); err != nil {
		t.Fatalf("CheckStatusReadiness() after migration 028: %v", err)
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
		t.Fatal("fact_records_active_fact_kind_idx indisvalid = false after migration 028")
	}
	var parentDef string
	if err := db.QueryRowContext(ctx, `SELECT pg_get_indexdef(to_regclass(format('%I.%I', current_schema(), 'fact_records_active_fact_kind_idx')))`).Scan(&parentDef); err != nil {
		t.Fatalf("read parent indexdef: %v", err)
	}
	if strings.Contains(parentDef, "(domain_family,") || !strings.Contains(parentDef, "(fact_kind, scope_id, generation_id, observed_at, fact_id)") || !strings.Contains(parentDef, "domain_family = ANY") {
		t.Fatalf("parent indexdef = %q, want (fact_kind, scope_id, generation_id, observed_at, fact_id) with domain_family partial predicate", parentDef)
	}

	t.Run("upgrade_from_017_replaces_v1_and_018_replay_is_noop", func(t *testing.T) {
		upgraded := postgresproof.OpenIsolatedSchema(t, liveDSN(t), "factreader017up", func(ctx context.Context, db *sql.DB) error {
			return applyLiveSchemaThrough(ctx, db, "017_fact_records_active_fact_kind_idx_attach.sql")
		})
		var v1Def string
		if err := upgraded.QueryRowContext(ctx, `SELECT pg_get_indexdef(to_regclass(format('%I.%I', current_schema(), 'fact_records_supply_chain_active_fact_kind_idx')))`).Scan(&v1Def); err != nil {
			t.Fatalf("read v1 supply_chain indexdef: %v", err)
		}
		if !strings.Contains(v1Def, "(domain_family, fact_kind,") {
			t.Fatalf("pre-upgrade v1 indexdef = %q, want leading domain_family", v1Def)
		}
		if err := postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: upgraded}); err != nil {
			t.Fatalf("upgrade ApplyBootstrap from 017: %v", err)
		}
		var v2Def string
		if err := upgraded.QueryRowContext(ctx, `SELECT pg_get_indexdef(to_regclass(format('%I.%I', current_schema(), 'fact_records_supply_chain_active_fact_kind_idx')))`).Scan(&v2Def); err != nil {
			t.Fatalf("read v2 supply_chain indexdef: %v", err)
		}
		if strings.Contains(v2Def, "(domain_family,") || !strings.Contains(v2Def, "(fact_kind, scope_id, generation_id, observed_at, fact_id)") || !strings.Contains(v2Def, "domain_family = ANY") {
			t.Fatalf("post-upgrade v2 indexdef = %q, want (fact_kind, scope_id, generation_id, observed_at, fact_id) with domain_family partial predicate", v2Def)
		}
		var dropV1SQL string
		for _, def := range migrations.BootstrapDefinitions() {
			if strings.HasSuffix(def.Path, "/018_fact_records_active_fact_kind_idx_drop_v1.sql") {
				dropV1SQL = def.SQL
				break
			}
		}
		if dropV1SQL == "" {
			t.Fatal("missing 018_fact_records_active_fact_kind_idx_drop_v1.sql")
		}
		if _, err := upgraded.ExecContext(ctx, dropV1SQL); err != nil {
			t.Fatalf("replaying 018 on v2 failed: %v", err)
		}
		if got := mustCount(t, upgraded, `SELECT count(*) FROM pg_inherits WHERE inhparent = to_regclass(format('%I.%I', current_schema(), 'fact_records_active_fact_kind_idx'))`); got != 8 {
			t.Fatalf("attached leaf indexes after 018 replay on v2 = %d, want 8", got)
		}
	})

	t.Run("interrupted_v1_detached_leaves_replaced_by_018", func(t *testing.T) {
		detached := postgresproof.OpenIsolatedSchema(t, liveDSN(t), "factreader016det", func(ctx context.Context, db *sql.DB) error {
			return applyLiveSchemaThrough(ctx, db, "016_fact_records_supply_chain_active_fact_kind_idx.sql")
		})
		// Simulate an interrupted 009-016 state where the parent was dropped
		// before 017 attached the eight v1 leaves, then mark 017 applied so
		// ApplyBootstrap starts at 018 with all eight v1 leaves detached.
		if _, err := detached.ExecContext(ctx, `DROP INDEX fact_records_active_fact_kind_idx`); err != nil {
			t.Fatalf("drop unattached v1 parent: %v", err)
		}
		var attachV1Def migrations.Definition
		for _, def := range migrations.BootstrapDefinitions() {
			if strings.HasSuffix(def.Path, "/017_fact_records_active_fact_kind_idx_attach.sql") {
				attachV1Def = def
				break
			}
		}
		if attachV1Def.Path == "" {
			t.Fatal("missing 017_fact_records_active_fact_kind_idx_attach.sql")
		}
		if _, err := detached.ExecContext(ctx,
			`INSERT INTO eshu_schema_migrations (path, variant, checksum_sha256) VALUES ($1, $2, $3)`,
			attachV1Def.Path, "full", migrations.Checksum(attachV1Def.SQL)); err != nil {
			t.Fatalf("record 017 receipt: %v", err)
		}
		if err := postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: detached}); err != nil {
			t.Fatalf("ApplyBootstrap over detached v1 leaves: %v", err)
		}
		if got := mustCount(t, detached, `SELECT count(*) FROM pg_inherits WHERE inhparent = to_regclass(format('%I.%I', current_schema(), 'fact_records_active_fact_kind_idx'))`); got != 8 {
			t.Fatalf("attached leaf indexes after detached-v1 recovery = %d, want 8", got)
		}
		var v2LeafDef string
		if err := detached.QueryRowContext(ctx, `SELECT pg_get_indexdef(to_regclass(format('%I.%I', current_schema(), 'fact_records_supply_chain_active_fact_kind_idx')))`).Scan(&v2LeafDef); err != nil {
			t.Fatalf("read recovered supply_chain leaf indexdef: %v", err)
		}
		if strings.Contains(v2LeafDef, "(domain_family,") || !strings.Contains(v2LeafDef, "(fact_kind, scope_id, generation_id, observed_at, fact_id)") || !strings.Contains(v2LeafDef, "domain_family = ANY") {
			t.Fatalf("recovered leaf indexdef = %q, want v2 shape without leading domain_family", v2LeafDef)
		}
	})

	t.Run("migration_028_fails_closed_when_leaf_index_is_missing", func(t *testing.T) {
		incomplete := postgresproof.OpenIsolatedSchema(t, liveDSN(t), "factreader028fail", func(ctx context.Context, db *sql.DB) error {
			return applyLiveSchemaThrough(ctx, db, "026_fact_records_reducer_derived_active_fact_kind_idx_v2.sql")
		})
		const migration028Attach = "go/internal/storage/postgres/migrations/028_fact_records_active_fact_kind_idx_v2_attach.sql"
		var attachSQL string
		for _, def := range migrations.BootstrapDefinitions() {
			if def.Path == migration028Attach {
				attachSQL = def.SQL
				break
			}
		}
		if attachSQL == "" {
			t.Fatalf("missing migration %s", migration028Attach)
		}
		if _, err := incomplete.ExecContext(ctx, attachSQL); err == nil {
			t.Fatal("executing migration 028 with missing leaf 027 succeeded, want fail-closed RAISE EXCEPTION")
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
		t.Fatalf("CheckStatusReadiness() after concurrent 020-027: %v", err)
	}
	if got := mustCount(t, db, `SELECT count(*) FROM pg_inherits WHERE inhparent = to_regclass(format('%I.%I', current_schema(), 'fact_records_active_fact_kind_idx'))`); got != 8 {
		t.Fatalf("attached leaf indexes = %d, want 8", got)
	}
	var parentValid bool
	if err := db.QueryRowContext(ctx, `SELECT indisvalid FROM pg_index WHERE indexrelid = to_regclass(format('%I.%I', current_schema(), 'fact_records_active_fact_kind_idx'))`).Scan(&parentValid); err != nil {
		t.Fatalf("read parent index validity: %v", err)
	}
	if !parentValid {
		t.Fatal("fact_records_active_fact_kind_idx indisvalid = false after migration 028")
	}
}

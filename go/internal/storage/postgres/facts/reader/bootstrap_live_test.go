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
}

// TestConcurrentFactWriterDuringActiveFactKindIndexBuildLive holds a DML
// writer transaction open on fact_records while migrations 008-017 apply and
// requires the writer to keep making progress.
func TestConcurrentFactWriterDuringActiveFactKindIndexBuildLive(t *testing.T) {
	db := postgresproof.OpenIsolatedSchema(t, liveDSN(t), "factreaderwriter", func(ctx context.Context, db *sql.DB) error {
		return applyLiveSchemaThrough(ctx, db, "007_harden_security_definer_search_path.sql")
	})
	insertLiveScope(t, db, "writer-scope", "writer-gen")
	insertLiveGeneration(t, db, "writer-gen", "writer-scope", "active", false, "c1", "")
	insertLiveFact(t, db, "writer-seed", "writer-scope", "writer-gen", "file", "seed", false, `{}`)

	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("begin writer: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`INSERT INTO fact_records
		(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		VALUES ('writer-open', 'writer-scope', 'writer-gen', 'file', fact_domain_family('file'), 'open', 'git', 'open', now(), now(), FALSE, '{}'::jsonb)`); err != nil {
		t.Fatalf("writer insert before bootstrap: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		done <- postgres.ApplyBootstrap(context.Background(), postgres.SQLDB{DB: db})
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := tx.ExecContext(ctx, `INSERT INTO fact_records
		(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		VALUES ('writer-during', 'writer-scope', 'writer-gen', 'file', fact_domain_family('file'), 'during', 'git', 'during', now(), now(), FALSE, '{}'::jsonb)`); err != nil {
		t.Fatalf("concurrent writer blocked or failed during 008-017: %v", err)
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
}

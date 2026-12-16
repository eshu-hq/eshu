// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"log/slog"
	"testing"
)

// applyBootstrapThrough514AndBackfillDomainFamily simulates the mandatory
// #11944 Stage 2B PR2b backfill prerequisite for upgrade-restart proofs
// that seed pre-506 fact_records rows (no domain_family column) and then
// run a full ApplyBootstrap: it applies bootstrap definitions through
// migration 514 (pre-515 schema) via applyBootstrapDefinitionsWith so
// eshu_schema_migrations ledger writes and bootstrap coordination mirror
// the real upgrade path, backfills every NULL domain_family via the
// immutable fact_domain_family resolver, and fails closed unless zero
// NULL rows remain. Callers then run the full ApplyBootstrap (515/516)
// and its repeats. Public-only definitions are skipped on isolated test
// schemas exactly as ApplyBootstrapWithOptions does.
func applyBootstrapThrough514AndBackfillDomainFamily(t *testing.T, ctx context.Context, exec SQLDB, db *sql.DB) {
	t.Helper()
	definitions := skipPublicOnlyDefinitionsForIsolatedTestBootstrap(ctx, exec, BootstrapDefinitions(), slog.Default())
	cut := -1
	for i, def := range definitions {
		if def.Name == "fact_records_domain_family_not_null_not_valid" {
			cut = i
			break
		}
	}
	if cut < 0 {
		t.Fatal("migration 515 fact_records_domain_family_not_null_not_valid missing from bootstrap definitions")
	}
	if err := applyBootstrapDefinitionsWith(ctx, exec, definitions[:cut], slog.Default(), schemaBootstrapCoordination{}); err != nil {
		t.Fatalf("apply bootstrap definitions through 514: %v", err)
	}
	var notNullExists bool
	if err := db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM pg_constraint
			WHERE conrelid = 'fact_records'::regclass
			  AND conname = 'fact_records_domain_family_not_null'
		)`).Scan(&notNullExists); err != nil {
		t.Fatalf("probe 515 constraint absence: %v", err)
	}
	if notNullExists {
		t.Fatal("fact_records_domain_family_not_null exists after pre-515 bootstrap, want absent")
	}
	if _, err := db.ExecContext(ctx, `
		UPDATE fact_records
		SET domain_family = fact_domain_family(fact_kind)
		WHERE domain_family IS NULL`); err != nil {
		t.Fatalf("PR2b prerequisite backfill UPDATE: %v", err)
	}
	var remaining int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM fact_records WHERE domain_family IS NULL`).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("remaining NULL domain_family rows = (%d, %v), want (0, nil)", remaining, err)
	}
}

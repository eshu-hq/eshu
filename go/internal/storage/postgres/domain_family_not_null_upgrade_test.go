// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

var (
	errPartitionCutoverDefinitionMissing = errors.New("migration 522 fact_records_partition_cutover missing from bootstrap definitions")
	errPartitionCutoverUnexpectedRelkind = errors.New("live fact_records relkind after 522-skipped bootstrap is not heap 'r'")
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

// applyBootstrapSkippingPartitionCutover replays the full bootstrap except
// migration 524's cutover and 531's post-soak scaffolding drop, for
// upgrade-restart proofs whose contract predates partitioning (index
// OID/state stability across restarts on a populated heap). A populated
// pre-cutover schema fails 524's ready-marker pre-check by design, and the
// cutover itself moves indexes to leaves, so running it here would break
// the proof's own stability comparisons; 531 likewise refuses on an
// unpartitioned heap so its receipt can never be recorded before the
// cutover lands. The dedicated cutover live proofs cover populated
// upgrades end to end.
func applyBootstrapSkippingPartitionCutover(t *testing.T, ctx context.Context, exec db.Executor, db *sql.DB) {
	t.Helper()
	if err := bootstrapSkippingPartitionCutover(ctx, exec, db); err != nil {
		t.Fatalf("apply bootstrap skipping 522: %v", err)
	}
}

// applyBootstrapSkippingPartitionCutoverBefore529 replays pre-529 bootstrap
// definitions skipping 524, for historical 088+513 migration convergence
// proofs that assert 513's row guard before migration 529 drops it.
func applyBootstrapSkippingPartitionCutoverBefore529(t *testing.T, ctx context.Context, exec db.Executor, db *sql.DB) {
	t.Helper()
	definitions := skipPublicOnlyDefinitionsForIsolatedTestBootstrap(ctx, exec, BootstrapDefinitions(), slog.Default())
	kept := make([]Definition, 0, len(definitions))
	for _, def := range definitions {
		if def.Name == "drop_fact_work_item_leases_and_obsolete_triggers" {
			break
		}
		if def.Name == "fact_records_partition_cutover" {
			continue
		}
		kept = append(kept, def)
	}
	if err := applyBootstrapDefinitionsWith(ctx, exec, kept, slog.Default(), schemaBootstrapCoordination{}); err != nil {
		t.Fatalf("apply pre-529 bootstrap skipping 524: %v", err)
	}
	_ = db
}

// bootstrapSkippingPartitionCutover is the error-returning core behind
// applyBootstrapSkippingPartitionCutover, for concurrent re-bootstrap
// proofs that cannot call t.Fatal off the test goroutine.
func bootstrapSkippingPartitionCutover(ctx context.Context, exec db.Executor, db *sql.DB) error {
	definitions := skipPublicOnlyDefinitionsForIsolatedTestBootstrap(ctx, exec, BootstrapDefinitions(), slog.Default())
	kept := make([]Definition, 0, len(definitions))
	sawCutover := false
	for _, def := range definitions {
		if def.Name == "fact_records_partition_cutover" {
			sawCutover = true
			continue
		}
		if def.Name == "drop_fact_records_partition_cutover_scaffolding" {
			continue
		}
		kept = append(kept, def)
	}
	if !sawCutover {
		return errPartitionCutoverDefinitionMissing
	}
	if err := applyBootstrapDefinitionsWith(ctx, exec, kept, slog.Default(), schemaBootstrapCoordination{}); err != nil {
		return err
	}
	var relkind string
	if err := db.QueryRowContext(ctx, `SELECT relkind::text FROM pg_class WHERE oid = 'fact_records'::regclass`).Scan(&relkind); err != nil {
		return err
	}
	if relkind != "r" {
		return errPartitionCutoverUnexpectedRelkind
	}
	return nil
}

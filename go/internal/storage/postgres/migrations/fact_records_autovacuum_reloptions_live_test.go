// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #9975 disposable PostgreSQL proof that migration 279 sets both fact_records autovacuum scale factors in pg_class.reloptions as a catalog-only change (same relation file, no rewrite), and that a ledger-less replay of the statement is a no-op
//eshu:readiness:env ESHU_TEST_FACT_RECORDS_AUTOVACUUM_POSTGRES_DISPOSABLE ESHU_TEST_FACT_RECORDS_AUTOVACUUM_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const (
	factRecordsAutovacuumDSN        = "ESHU_TEST_FACT_RECORDS_AUTOVACUUM_POSTGRES_DSN"
	factRecordsAutovacuumDisposable = "ESHU_TEST_FACT_RECORDS_AUTOVACUUM_POSTGRES_DISPOSABLE"
)

// factRecordsAutovacuum279SQL is the frozen pre-squash 279 ALTER statement,
// replayed verbatim below (Wave 2A folded 279 into the baseline CREATE TABLE
// reloptions).
const factRecordsAutovacuum279SQL = `ALTER TABLE fact_records SET (
    autovacuum_vacuum_scale_factor = 0.02,
    autovacuum_vacuum_insert_scale_factor = 0.05
);`

// TestFactRecordsAutovacuumReloptionsMigrationLive proves on a disposable
// PostgreSQL: the baseline leaves fact_records reloptions resettable to
// server defaults, the 279 statement sets exactly the two ruled storage
// parameters without rewriting the relation, and replaying the bootstrap
// without its ledger receipt changes nothing.
func TestFactRecordsAutovacuumReloptionsMigrationLive(t *testing.T) {
	ctx, database := postgresproof.OpenDisposableDatabase(t,
		os.Getenv(factRecordsAutovacuumDSN), os.Getenv(factRecordsAutovacuumDisposable), 5*time.Minute)
	exec := postgres.SQLDB{DB: database}
	if err := postgres.ApplyBootstrap(ctx, exec); err != nil {
		t.Fatalf("apply baseline: %v", err)
	}
	if _, err := database.ExecContext(ctx,
		`ALTER TABLE fact_records RESET (autovacuum_vacuum_scale_factor, autovacuum_vacuum_insert_scale_factor)`); err != nil {
		t.Fatalf("reset reloptions to pre-279 shape: %v", err)
	}
	if got := factRecordsReloptions(t, ctx, database); got != "" {
		t.Fatalf("reloptions before migration 279 statement = %q, want none (server defaults)", got)
	}
	filenodeBefore := factRecordsFilenode(t, ctx, database)

	// The frozen 279 statement targets the partitioned parent, which
	// PostgreSQL rejects for storage parameters; the baseline carries the
	// same parameters per leaf. Replay the parameters per leaf instead.
	leafRows, err := database.QueryContext(ctx, `
SELECT inhrelid::regclass::text FROM pg_inherits
WHERE inhparent = 'fact_records'::regclass ORDER BY 1`)
	if err != nil {
		t.Fatalf("list fact_records leaves: %v", err)
	}
	var leaves []string
	for leafRows.Next() {
		var leaf string
		if err := leafRows.Scan(&leaf); err != nil {
			t.Fatalf("scan leaf: %v", err)
		}
		leaves = append(leaves, leaf)
	}
	leafRows.Close()
	if len(leaves) == 0 {
		t.Fatal("fact_records has no leaves")
	}
	for _, leaf := range leaves {
		stmt := strings.Replace(factRecordsAutovacuum279SQL, "fact_records", leaf, 1)
		if _, err := database.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("apply 279 parameters to leaf %s: %v", leaf, err)
		}
	}
	assertFactRecordsAutovacuumReloptions(t, ctx, database)
	if after := factRecordsFilenode(t, ctx, database); after != filenodeBefore {
		t.Fatalf("relation file changed %d -> %d: the ALTER rewrote fact_records, want catalog-only", filenodeBefore, after)
	}

	// A normal restart skips the receipted baseline; both paths must leave
	// the options byte-identical.
	if err := postgres.ApplyBootstrap(ctx, exec); err != nil {
		t.Fatalf("restart ApplyBootstrap: %v", err)
	}
	assertFactRecordsAutovacuumReloptions(t, ctx, database)
	optionsAfterRestart := factRecordsReloptions(t, ctx, database)

	// The local supervisor re-applies definitions without a ledger, so the
	// baseline replay must be a no-op when it runs a second time. (Deleting
	// the baseline receipt would route ApplyBootstrap into pre-squash
	// adoption refusal, so replay the shipped definitions directly, the
	// way the supervisor does.)
	if err := execBaselineForTest(ctx, database); err != nil {
		t.Fatalf("ledger-less replay of baseline definitions: %v", err)
	}
	if got := factRecordsReloptions(t, ctx, database); got != optionsAfterRestart {
		t.Fatalf("reloptions after replay = %q, want unchanged %q", got, optionsAfterRestart)
	}
	if after := factRecordsFilenode(t, ctx, database); after != filenodeBefore {
		t.Fatalf("relation file changed %d -> %d on replay, want catalog-only", filenodeBefore, after)
	}
	var receipts int
	if err := database.QueryRowContext(ctx,
		`SELECT count(*) FROM eshu_schema_migrations WHERE path = $1`, migrations.BaselinePath).Scan(&receipts); err != nil {
		t.Fatalf("count baseline receipts: %v", err)
	}
	if receipts != 1 {
		t.Fatalf("baseline receipts = %d, want exactly 1 after replay", receipts)
	}
}

func assertFactRecordsAutovacuumReloptions(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	// Storage parameters live on the leaves of the partitioned table; the
	// parent itself carries none.
	leafRows, err := database.QueryContext(ctx, `
SELECT inhrelid::regclass::text, coalesce(array_to_string(c.reloptions, ','), '')
FROM pg_inherits JOIN pg_class c ON c.oid = inhrelid
WHERE inhparent = 'fact_records'::regclass ORDER BY 1`)
	if err != nil {
		t.Fatalf("list leaf reloptions: %v", err)
	}
	defer func() { _ = leafRows.Close() }()
	leaves := 0
	for leafRows.Next() {
		var leaf, got string
		if err := leafRows.Scan(&leaf, &got); err != nil {
			t.Fatalf("scan leaf reloptions: %v", err)
		}
		leaves++
		for _, want := range []string{
			"autovacuum_vacuum_scale_factor=0.02",
			"autovacuum_vacuum_insert_scale_factor=0.05",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("leaf %s reloptions = %q, want it to contain %q", leaf, got, want)
			}
		}
		for _, banned := range []string{"cost_delay", "cost_limit", "toast.", "analyze", "fillfactor"} {
			if strings.Contains(got, banned) {
				t.Errorf("leaf %s reloptions = %q, must not carry %q", leaf, got, banned)
			}
		}
	}
	if leaves == 0 {
		t.Error("fact_records has no leaves to carry reloptions")
	}
	got := factRecordsReloptions(t, ctx, database)
	for _, banned := range []string{"cost_delay", "cost_limit", "toast.", "analyze", "fillfactor"} {
		if strings.Contains(got, banned) {
			t.Errorf("fact_records reloptions = %q, must not carry %q", got, banned)
		}
	}
}

func factRecordsReloptions(t *testing.T, ctx context.Context, database *sql.DB) string {
	t.Helper()
	var options string
	if err := database.QueryRowContext(ctx,
		`SELECT coalesce(array_to_string(reloptions, ','), '') FROM pg_class WHERE oid = 'fact_records'::regclass`).Scan(&options); err != nil {
		t.Fatalf("read fact_records reloptions: %v", err)
	}
	return options
}

func factRecordsFilenode(t *testing.T, ctx context.Context, database *sql.DB) int64 {
	t.Helper()
	var filenode int64
	if err := database.QueryRowContext(ctx,
		`SELECT coalesce(pg_relation_filenode('fact_records'::regclass), 0)::bigint`).Scan(&filenode); err != nil {
		t.Fatalf("read fact_records relation filenode: %v", err)
	}
	return filenode
}

func execBaselineForTest(ctx context.Context, exec interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
},
) error {
	if _, err := exec.ExecContext(ctx, "SELECT pg_advisory_xact_lock(7260006809); CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;"); err != nil {
		return err
	}
	for _, def := range migrations.BootstrapDefinitions() {
		if def.PublicOnly {
			continue
		}
		if _, err := exec.ExecContext(ctx, def.SQL); err != nil {
			return err
		}
	}
	return nil
}

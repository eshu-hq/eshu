// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package latencygate

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// recordingExecer records every statement and returns a fixed error.
type recordingExecer struct {
	statements []string
	err        error
}

func (r *recordingExecer) Exec(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
	r.statements = append(r.statements, sql)
	return pgconn.CommandTag{}, r.err
}

// TestSeededTablesMaintenanceSQLVacuumsAndAnalyzesTheSeededTables pins the one
// maintenance statement the seed ends with (#11224): VACUUM (ANALYZE) over every
// bulk-written table, in the pinned table order. VACUUM sets the visibility map,
// which an Index Only Scan reads: without it the entity search walk read 32 to
// 512 buffers depending on how far autovacuum had got when the sweep started.
func TestSeededTablesMaintenanceSQLVacuumsAndAnalyzesTheSeededTables(t *testing.T) {
	t.Parallel()

	sql := seededTablesMaintenanceSQL()
	if !strings.HasPrefix(sql, "VACUUM (ANALYZE) ") {
		t.Fatalf("statement %q must start with VACUUM (ANALYZE)", sql)
	}
	if strings.Contains(strings.ToUpper(sql), "FULL") {
		t.Fatalf("statement %q must not be VACUUM FULL (it rewrites the tables and takes an exclusive lock)", sql)
	}
	want := "VACUUM (ANALYZE) " + strings.Join(analyzedSeededTables(), ", ")
	if sql != want {
		t.Fatalf("statement = %q, want %q", sql, want)
	}
	// The two read-model tables the seed fills before the vacuum (the infra read
	// model by the backfill stand-in, the winners table by ResweepWinners) are read
	// by budgeted routes, so they need the same steady-state visibility map.
	for _, table := range []string{
		"content_entities", "content_files", "fact_records",
		"infra_resource_entities", "supply_chain_impact_canonical_winners",
	} {
		if !strings.Contains(sql, table) {
			t.Errorf("statement %q lacks bulk-written table %s", sql, table)
		}
	}
}

func TestVacuumAnalyzeSeededTablesRunsExactlyOneStatement(t *testing.T) {
	t.Parallel()

	db := &recordingExecer{}
	if err := VacuumAnalyzeSeededTables(context.Background(), db); err != nil {
		t.Fatalf("VacuumAnalyzeSeededTables error = %v", err)
	}
	if len(db.statements) != 1 || db.statements[0] != seededTablesMaintenanceSQL() {
		t.Fatalf("statements = %q, want exactly [%q]", db.statements, seededTablesMaintenanceSQL())
	}

	boom := errors.New("vacuum failed")
	err := VacuumAnalyzeSeededTables(context.Background(), &recordingExecer{err: boom})
	if !errors.Is(err, boom) {
		t.Fatalf("error = %v, want it to wrap %v: a failed maintenance step must fail the seed", err, boom)
	}
}

func TestSeedAndRebuildWinnersFailClosedOnClosedDB(t *testing.T) {
	t.Parallel()

	db, err := sql.Open("pgx", "postgres://127.0.0.1:1/test?sslmode=disable")
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("db.Close() error = %v", err)
	}

	err = SeedWinnersSupports(context.Background(), db, nil, time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC))
	if err == nil || !strings.Contains(err.Error(), "begin winners supports seed") || !strings.Contains(err.Error(), "sql: database is closed") {
		t.Fatalf("SeedWinnersSupports(closed db) error = %v, want wrapped begin winners supports seed / sql: database is closed", err)
	}

	_, _, _, _, err = RebuildWinnersReadModel(context.Background(), db)
	if err == nil || !strings.Contains(err.Error(), "rebuild supply chain impact winners") || !strings.Contains(err.Error(), "sql: database is closed") {
		t.Fatalf("RebuildWinnersReadModel(closed db) error = %v, want wrapped rebuild supply chain impact winners / sql: database is closed", err)
	}
}

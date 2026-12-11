// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/security"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	pgcollectors "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/collectors"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// TestCollectorReadinessSummaryLive proves PostgresCollectorReadinessSummaryStore
// against real PostgreSQL 18 DDL:
//  1. Accurately classifies live, zero_observations, degraded (with DISTINCT
//     deduplication across multiple failed_terminal work items), and disabled
//     (enabled=false or deactivated_at IS NOT NULL, taking precedence over
//     failed_terminal) collector_instances rows.
//  2. Runs EXPLAIN (ANALYZE, BUFFERS) on the exact production SQL constant
//     pgcollectors.CollectorReadinessSummarySQL, proving index-led execution on
//     workflow_work_items_failed_terminal_instance_updated_idx with zero
//     Seq Scan on workflow_work_items and zero access to fact_records.
func TestCollectorReadinessSummaryLive(t *testing.T) {
	ctx, db := postgresproof.OpenDisposableDatabase(
		t,
		os.Getenv("ESHU_TEST_CONTENT_INDEX_POSTGRES_DSN"),
		os.Getenv("ESHU_TEST_CONTENT_INDEX_POSTGRES_DISPOSABLE"),
		2*time.Minute,
	)
	if err := storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("ApplyBootstrap(): %v", err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	epoch := time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)

	seedCollectorReadinessFixtures(t, ctx, db, now, epoch)

	store := security.NewPostgresCollectorReadinessSummaryStoreWithReadStore(storagepostgres.SQLDB{DB: db})
	got, err := store.SummarizeCollectorReadiness(ctx)
	if err != nil {
		t.Fatalf("SummarizeCollectorReadiness(): %v", err)
	}
	want := security.PostureCollectorReadiness{
		Total:            8,
		Live:             4,
		ZeroObservations: 1,
		Degraded:         1,
		Disabled:         2,
		Available:        true,
	}
	if got != want {
		t.Fatalf("SummarizeCollectorReadiness() = %+v, want %+v", got, want)
	}

	// Seed 2,000 completed workflow_work_items rows so the planner chooses the
	// partial failed_terminal index instead of a tiny-table Seq Scan.
	if _, err := db.ExecContext(ctx, `
INSERT INTO workflow_work_items (
    work_item_id, run_id, collector_kind, collector_instance_id, source_system,
    scope_id, acceptance_unit_id, source_run_id, generation_id, status,
    created_at, updated_at
)
SELECT
    'wi-filler-' || i,
    'run-readiness-live',
    'aws',
    'inst-live-1',
    'aws',
    'scope:aws:filler-' || i,
    'unit-' || i,
    'srun-' || i,
    'gen-' || i,
    'completed',
    $1,
    $1
FROM generate_series(1, 2000) AS i
`, now); err != nil {
		t.Fatalf("seed filler workflow_work_items: %v", err)
	}
	if _, err := db.ExecContext(ctx, "ANALYZE collector_instances, workflow_work_items"); err != nil {
		t.Fatalf("ANALYZE: %v", err)
	}

	plan := explainCollectorReadinessPlan(t, ctx, db, now.Add(-pgcollectors.DefaultDegradedWindow))
	t.Logf("EXPLAIN (ANALYZE, BUFFERS) collectorReadinessSummarySQL:\n%s", plan)

	if strings.Contains(plan, "fact_records") {
		t.Fatalf("plan must never reference fact_records:\n%s", plan)
	}
	if strings.Contains(plan, "Seq Scan on workflow_work_items") {
		t.Fatalf("expected index-backed scan on workflow_work_items, got Seq Scan:\n%s", plan)
	}
	if !strings.Contains(plan, "workflow_work_items_failed_terminal_instance_updated_idx") {
		t.Fatalf("expected workflow_work_items_failed_terminal_instance_updated_idx in plan:\n%s", plan)
	}
}

func seedCollectorReadinessFixtures(t *testing.T, ctx context.Context, db *sql.DB, now, epoch time.Time) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO workflow_runs (run_id, trigger_kind, status, created_at, updated_at)
VALUES ('run-readiness-live', 'scheduled', 'running', $1, $1)
`, now); err != nil {
		t.Fatalf("seed workflow_runs: %v", err)
	}

	type instanceSeed struct {
		id           string
		kind         string
		enabled      bool
		lastObserved time.Time
		deactivated  *time.Time
	}
	deact := now.Add(-time.Hour)
	instances := []instanceSeed{
		{id: "inst-live-1", kind: "aws", enabled: true, lastObserved: now},
		{id: "inst-live-2", kind: "git", enabled: true, lastObserved: now},
		{id: "inst-aged-fail-1", kind: "aws", enabled: true, lastObserved: now},
		{id: "inst-recovered-1", kind: "aws", enabled: true, lastObserved: now},
		{id: "inst-zero-1", kind: "kubernetes", enabled: true, lastObserved: epoch},
		{id: "inst-degraded-1", kind: "aws", enabled: true, lastObserved: now},
		{id: "inst-disabled-1", kind: "aws", enabled: false, lastObserved: now},
		{id: "inst-deactivated-1", kind: "git", enabled: true, lastObserved: now, deactivated: &deact},
	}
	for _, inst := range instances {
		if _, err := db.ExecContext(ctx, `
INSERT INTO collector_instances (
    instance_id, collector_kind, mode, enabled, configuration,
    last_observed_at, deactivated_at, created_at, updated_at
) VALUES ($1, $2, 'continuous', $3, '{}'::jsonb, $4, $5, $6, $6)
`, inst.id, inst.kind, inst.enabled, inst.lastObserved, inst.deactivated, now); err != nil {
			t.Fatalf("seed collector_instance %s: %v", inst.id, err)
		}
	}

	workItems := []struct {
		id        string
		kind      string
		instID    string
		scopeID   string
		status    string
		updatedAt time.Time
	}{
		{id: "wi-live-ok", kind: "aws", instID: "inst-live-1", scopeID: "scope:aws:wi-live-ok", status: "completed", updatedAt: now},
		{id: "wi-deg-1", kind: "aws", instID: "inst-degraded-1", scopeID: "scope:aws:wi-deg-1", status: "failed_terminal", updatedAt: now.Add(-5 * time.Minute)},
		{id: "wi-deg-2", kind: "aws", instID: "inst-degraded-1", scopeID: "scope:aws:wi-deg-2", status: "failed_terminal", updatedAt: now.Add(-2 * time.Minute)},
		{id: "wi-aged-fail", kind: "aws", instID: "inst-aged-fail-1", scopeID: "scope:aws:wi-aged", status: "failed_terminal", updatedAt: now.Add(-2 * time.Hour)},
		{id: "wi-rec-fail", kind: "aws", instID: "inst-recovered-1", scopeID: "scope:aws:wi-rec", status: "failed_terminal", updatedAt: now.Add(-10 * time.Minute)},
		{id: "wi-rec-ok", kind: "aws", instID: "inst-recovered-1", scopeID: "scope:aws:wi-rec", status: "completed", updatedAt: now.Add(-2 * time.Minute)},
		{id: "wi-dis-fail", kind: "aws", instID: "inst-disabled-1", scopeID: "scope:aws:wi-dis-fail", status: "failed_terminal", updatedAt: now},
	}
	for _, wi := range workItems {
		if _, err := db.ExecContext(ctx, `
INSERT INTO workflow_work_items (
    work_item_id, run_id, collector_kind, collector_instance_id, source_system,
    scope_id, acceptance_unit_id, source_run_id, generation_id, status,
    created_at, updated_at
) VALUES ($1, 'run-readiness-live', $2, $3, $2, $4, $1, 'srun-1', 'gen-1', $5, $6, $6)
`, wi.id, wi.kind, wi.instID, wi.scopeID, wi.status, wi.updatedAt); err != nil {
			t.Fatalf("seed workflow_work_item %s: %v", wi.id, err)
		}
	}
}

func explainCollectorReadinessPlan(t *testing.T, ctx context.Context, db *sql.DB, cutoff time.Time) string {
	t.Helper()
	rows, err := db.QueryContext(ctx, fmt.Sprintf("EXPLAIN (ANALYZE, BUFFERS) %s", pgcollectors.CollectorReadinessSummarySQL), cutoff)
	if err != nil {
		t.Fatalf("EXPLAIN collectorReadinessSummarySQL: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan EXPLAIN line: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("EXPLAIN rows.Err: %v", err)
	}
	return strings.Join(lines, "\n")
}

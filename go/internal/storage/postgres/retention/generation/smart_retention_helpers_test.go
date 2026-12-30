// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generation_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"
)

func execSQL(t *testing.T, ctx context.Context, database *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := database.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

func explainTextLines(t *testing.T, ctx context.Context, database *sql.DB, query string, args ...any) string {
	t.Helper()
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan explain: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("explain rows: %v", err)
	}
	return strings.Join(lines, "\n")
}

func seedSmartRetentionPlanFixture(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	steps := []string{
		`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, payload)
SELECT 'repo-' || n, 'repository', 'git', 'repo-' || n, 'git', 'repo-' || n, now(), now(), 'active', '{}'::jsonb
FROM generate_series(1, 100) AS n
UNION ALL
SELECT 'vuln-' || n, 'vulnerability_intelligence', 'vulnerability_intelligence', 'vuln-' || n, 'vulnerability_intelligence', 'vuln-' || n, now(), now(), 'active', '{}'::jsonb
FROM generate_series(1, 50) AS n
UNION ALL
SELECT 'deact-' || n, 'repository', 'git', 'deact-' || n, 'git', 'deact-' || n, now(), now(), 'active', '{}'::jsonb
FROM generate_series(1, 50) AS n`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
SELECT scope_id || '-active', scope_id, 'snapshot', now(), now(), 'active', now()
FROM ingestion_scopes WHERE scope_id LIKE 'repo-%' OR scope_id LIKE 'vuln-%'`,
		`UPDATE ingestion_scopes SET active_generation_id = scope_id || '-active' WHERE scope_id LIKE 'repo-%' OR scope_id LIKE 'vuln-%'`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, superseded_at)
SELECT 'repo-' || s || '-g' || g, 'repo-' || s, 'snapshot',
    now() - ((15 - g) || ' days')::interval, now() - ((15 - g) || ' days')::interval,
    'superseded', now() - ((15 - g) || ' days')::interval, now() - ((15 - g) || ' days')::interval
FROM generate_series(1, 100) AS s, generate_series(1, 10) AS g
UNION ALL
SELECT 'vuln-' || s || '-g' || g, 'vuln-' || s, 'snapshot',
    now() - ((15 - g) || ' days')::interval, now() - ((15 - g) || ' days')::interval,
    'superseded', now() - ((15 - g) || ' days')::interval, now() - ((15 - g) || ' days')::interval
FROM generate_series(1, 50) AS s, generate_series(1, 8) AS g
UNION ALL
SELECT 'deact-' || s || '-g' || g, 'deact-' || s, 'snapshot',
    CASE WHEN s <= 25 THEN now() - interval '36 hours' - (g || ' hours')::interval ELSE now() - interval '6 hours' - (g || ' hours')::interval END,
    CASE WHEN s <= 25 THEN now() - interval '36 hours' - (g || ' hours')::interval ELSE now() - interval '6 hours' - (g || ' hours')::interval END,
    'superseded',
    CASE WHEN s <= 25 THEN now() - interval '36 hours' - (g || ' hours')::interval ELSE now() - interval '6 hours' - (g || ' hours')::interval END,
    CASE WHEN s <= 25 THEN now() - interval '36 hours' - (g || ' hours')::interval ELSE now() - interval '6 hours' - (g || ' hours')::interval END
FROM generate_series(1, 50) AS s, generate_series(1, 4) AS g`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, superseded_at)
SELECT 'repo-' || s || '-fail-old', 'repo-' || s, 'snapshot', now() - interval '10 days', now() - interval '10 days', 'failed', NULL, NULL
FROM generate_series(1, 50) AS s`,
		`INSERT INTO supply_chain_impact_finding_supports (
    fact_id, canonical_key, scope_id, generation_id, finding_id, has_payload_finding_id,
    priority_score, source_confidence, suppression_state, payload
)
SELECT 'sup-' || s || '-' || g || '-' || lpad(n::text, 5, '0'),
    'ck-' || n, 'vuln-' || s, 'vuln-' || s || '-g' || g, 'f-' || s || '-' || g || '-' || n, 1,
    50, 'exact', 'active', '{}'::jsonb
FROM generate_series(1, 25) AS s, generate_series(1, 2) AS g, generate_series(1, 1000) AS n`,
		`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, created_at, updated_at)
SELECT 'work-' || n, 'repo-' || n, 'repo-' || n || '-fail-old', 'projector', 'source_local', 'running', now(), now()
FROM generate_series(1, 5) AS n`,
		`ANALYZE ingestion_scopes, scope_generations, fact_records, fact_work_items, supply_chain_impact_finding_supports`,
	}
	for i, step := range steps {
		if _, err := database.ExecContext(ctx, step); err != nil {
			t.Fatalf("seed step %d: %v", i, err)
		}
	}
}

func seedRetentionScopeRow(t *testing.T, ctx context.Context, database *sql.DB, scopeID, scopeKind, sourceSystem, collectorKind, activeGenID string) {
	t.Helper()
	execSQL(t, ctx, database, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, payload)
VALUES ($1, $2, $3, $1, $4, $1, now(), now(), 'active', '{}'::jsonb)`, scopeID, scopeKind, sourceSystem, collectorKind)
	if activeGenID != "" {
		execSQL(t, ctx, database, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
VALUES ($1, $2, 'snapshot', now(), now(), 'active', now())`, activeGenID, scopeID)
		execSQL(t, ctx, database, `UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`, activeGenID, scopeID)
	}
}

func seedSupersededGenRow(t *testing.T, ctx context.Context, database *sql.DB, scopeID, genID string, at time.Time) {
	t.Helper()
	execSQL(t, ctx, database, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, superseded_at)
VALUES ($1, $2, 'snapshot', $3, $3, 'superseded', $3, $3)`, genID, scopeID, at)
}

func seedFailedGenRow(t *testing.T, ctx context.Context, database *sql.DB, scopeID, genID string, ingestedAt time.Time, writeStartedAt *time.Time) {
	t.Helper()
	execSQL(t, ctx, database, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, superseded_at, projection_write_started_at)
VALUES ($1, $2, 'snapshot', $3, $3, 'failed', NULL, NULL, $4)`, genID, scopeID, ingestedAt, writeStartedAt)
}

func assertGenExists(t *testing.T, ctx context.Context, database *sql.DB, genID string, want bool) {
	t.Helper()
	var count int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM scope_generations WHERE generation_id = $1`, genID).Scan(&count); err != nil {
		t.Fatalf("count generation %s: %v", genID, err)
	}
	if (count > 0) != want {
		t.Errorf("generation %s exists = %v, want %v", genID, count > 0, want)
	}
}

func seedSupportRows(t *testing.T, ctx context.Context, database *sql.DB, scopeID, genID string, count int) {
	t.Helper()
	execSQL(t, ctx, database, `
INSERT INTO supply_chain_impact_finding_supports (
    fact_id, canonical_key, scope_id, generation_id, finding_id, has_payload_finding_id,
    priority_score, source_confidence, suppression_state, payload
)
SELECT $2 || '-sup-' || lpad(n::text, 6, '0'),
    'ck-' || $1 || '-' || n, $1, $2, $2 || '-f-' || n, 1,
    50, 'exact', 'active', '{}'::jsonb
FROM generate_series(1, $3) AS n`, scopeID, genID, count)
}

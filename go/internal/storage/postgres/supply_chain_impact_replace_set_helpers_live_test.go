// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

var replaceSetLiveNow = time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)

// replaceSetWriter builds the production writer over the live isolated schema.
func replaceSetWriter(db *sql.DB) supplychaincore.PostgresSupplyChainImpactWriter {
	return supplychaincore.PostgresSupplyChainImpactWriter{
		DB:  postgres.SupplyChainImpactBeginner{Beginner: postgres.SQLDB{DB: db}},
		Now: func() time.Time { return replaceSetLiveNow },
	}
}

func replaceSetSeedScope(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
  scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload
) VALUES ($1, 'vulnerability_intelligence', 'synthetic', $1, 'synthetic',
          $1, $2, $2, 'active', '{}'::jsonb)`,
		replaceSetLiveScope, replaceSetLiveNow,
	); err != nil {
		t.Fatalf("insert scope: %v", err)
	}
	for _, generation := range []struct{ id, status string }{
		{replaceSetLiveGeneration + ":prior", "superseded"},
		{replaceSetLiveGeneration, "active"},
	} {
		if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
  generation_id, scope_id, trigger_kind, observed_at, ingested_at,
  status, activated_at, payload
) VALUES ($1, $2, 'synthetic', $3, $3, $4, $3, '{}'::jsonb)`,
			generation.id, replaceSetLiveScope, replaceSetLiveNow, generation.status,
		); err != nil {
			t.Fatalf("insert generation %s: %v", generation.id, err)
		}
	}
	if _, err := db.ExecContext(ctx,
		`UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`,
		replaceSetLiveGeneration, replaceSetLiveScope,
	); err != nil {
		t.Fatalf("activate generation: %v", err)
	}
}

// mirrorReplaceSetSupportsToFactTwins plants one finding-fact twin per
// support the C2 writer wrote in one (scope, generation), so the frozen
// fact_records oracles in the C1 reader proofs keep reading the writer's
// rows on an armed database. The writer plants no finding facts there (#10880
// PR-C2), so without the twins the oracle side would read back empty. Each
// twin carries the support's payload and stable_fact_key verbatim and the
// fact columns the in-file plant precedents carry; the insert is missing-only
// (WHERE NOT EXISTS), so re-seeding or retracting never rewrites a twin. The
// generation scope is load-bearing: a later mirror must not re-plant a twin
// an earlier leg deliberately deleted (the StoredRead no-twin case), so call
// it after every writer pass a proof's oracles must see with that pass's
// generation, never before a retraction the oracle must not see.
func mirrorReplaceSetSupportsToFactTwins(t *testing.T, ctx context.Context, db *sql.DB, now time.Time, scopeID, generationID string) int64 {
	t.Helper()
	result, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
  schema_version, collector_kind, fencing_token, source_confidence,
  source_system, source_fact_key, observed_at, ingested_at, is_tombstone,
  payload
)
SELECT s.fact_id, s.scope_id, s.generation_id,
  'reducer_supply_chain_impact_finding', fact_domain_family('reducer_supply_chain_impact_finding'), s.stable_fact_key,
  '1.0.0', 'reducer', 0, 'exact',
  'vulnerability_intelligence', s.fact_id, $1, $1, FALSE, s.payload
FROM supply_chain_impact_finding_supports AS s
WHERE s.scope_id = $2
  AND s.generation_id = $3
  AND NOT EXISTS (SELECT 1 FROM fact_records AS f WHERE f.fact_id = s.fact_id)`,
		now, scopeID, generationID,
	)
	if err != nil {
		t.Fatalf("mirror supports to fact twins: %v", err)
	}
	mirrored, err := result.RowsAffected()
	if err != nil {
		t.Fatalf("mirror supports to fact twins rows: %v", err)
	}
	return mirrored
}

// replaceSetPlantRow inserts one active fact row directly, bypassing the
// writer, so a test can place a row the pass under test must leave alone.
func replaceSetPlantRow(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	factID, scopeID, generationID, factKind string,
	fencingToken int64,
) {
	t.Helper()
	if factKind == "reducer_other_finding" {
		factKind = "reducer_code_drifted_finding"
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
  source_system, source_fact_key, observed_at, ingested_at, is_tombstone,
  payload, fencing_token
) VALUES ($1, $2, $3, $4, fact_domain_family($4), $1, 'synthetic', $1, $5, $5, FALSE, '{}'::jsonb, $6)`,
		factID, scopeID, generationID, factKind, replaceSetLiveNow, fencingToken,
	); err != nil {
		t.Fatalf("plant row %s: %v", factID, err)
	}
}

// replaceSetActiveRepositories returns the repository_id of every support in
// the test's (scope, generation), sorted. The C2 writer upserts supports only
// and never writes finding fact rows
// (reducer/supplychain/core/writer_supports.go: WriteSupplyChainImpactFindingRows),
// so the supports table is the active-set truth; fact_records holds no writer
// output on this path.
func replaceSetActiveRepositories(t *testing.T, ctx context.Context, db *sql.DB) []string {
	t.Helper()
	rows, err := db.QueryContext(ctx, `
SELECT COALESCE(repository_id, '')
FROM supply_chain_impact_finding_supports
WHERE scope_id = $1 AND generation_id = $2
ORDER BY 1, fact_id`,
		replaceSetLiveScope, replaceSetLiveGeneration,
	)
	if err != nil {
		t.Fatalf("list active supports: %v", err)
	}
	defer func() { _ = rows.Close() }()
	out := []string{}
	for rows.Next() {
		var repositoryID string
		if err := rows.Scan(&repositoryID); err != nil {
			t.Fatalf("scan active support: %v", err)
		}
		out = append(out, repositoryID)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate active supports: %v", err)
	}
	return out
}

// replaceSetSupportsCount counts the supports in the test's (scope,
// generation). The pass retraction deletes superseded supports instead of
// tombstoning finding rows
// (reducer/supplychain/core/writer_retract.go: retractSupersededSupplyChainImpactFindingsQuery),
// so a retracting pass shrinks this count; the writer result's FactsRetracted
// is the retraction proof.
func replaceSetSupportsCount(t *testing.T, ctx context.Context, db *sql.DB) int {
	t.Helper()
	var count int
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM supply_chain_impact_finding_supports
WHERE scope_id = $1 AND generation_id = $2`,
		replaceSetLiveScope, replaceSetLiveGeneration,
	).Scan(&count); err != nil {
		t.Fatalf("count supports: %v", err)
	}
	return count
}

func replaceSetIsTombstone(t *testing.T, ctx context.Context, db *sql.DB, factID string) bool {
	t.Helper()
	var tombstone bool
	if err := db.QueryRowContext(ctx,
		`SELECT is_tombstone FROM fact_records WHERE fact_id = $1`, factID,
	).Scan(&tombstone); err != nil {
		t.Fatalf("read row %s: %v", factID, err)
	}
	return tombstone
}

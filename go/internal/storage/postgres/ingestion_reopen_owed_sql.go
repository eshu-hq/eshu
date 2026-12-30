// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// deferredMaintenanceReopenOwedSchemaSQL is the Go copy of migration 369
// (#11728). The schema Job applies the migration; this constant exists so the
// DDL parity guard (TestDDLMigrationParity) and
// TestDeferredMaintenanceReopenOwedSchemaMatchesMigration pin the two in
// lockstep. See the migration for the column contract.
const deferredMaintenanceReopenOwedSchemaSQL = `CREATE TABLE IF NOT EXISTS deferred_maintenance_reopen_owed (
    domain TEXT NOT NULL,
    scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    generation_id TEXT NOT NULL REFERENCES scope_generations(generation_id) ON DELETE CASCADE,
    owed_since TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (domain, scope_id, generation_id)
);
-- Serves the generation cascade and the retention row-count arm, which both
-- probe by generation_id (the primary key leads with domain).
CREATE INDEX IF NOT EXISTS deferred_maintenance_reopen_owed_generation_idx
    ON deferred_maintenance_reopen_owed (generation_id, scope_id);
`

// DeferredMaintenanceReopenOwedSchemaSQL returns the DDL for the #11728
// owed set, byte-identical to the body of migration 369.
func DeferredMaintenanceReopenOwedSchemaSQL() string {
	return deferredMaintenanceReopenOwedSchemaSQL
}

// listMaintenanceReopenOwedQuery reads one domain's owed partitions oldest
// first. It takes no row lock: the reopen transaction locks fact_work_items
// rows before any owed row (ruling lock order), and the owed writes below
// lock only the keys they change. The table holds only deferred debt, so the
// sequential scan it plans is over a small table (measured: 900 rows, 9
// buffers, 0.17 ms).
const listMaintenanceReopenOwedQuery = `
SELECT scope_id, generation_id, owed_since
FROM deferred_maintenance_reopen_owed
WHERE domain = $1
ORDER BY owed_since ASC, scope_id ASC, generation_id ASC
`

// listMaintenanceReopenInFlightQuery lists one domain's reducer rows that a
// maintenance reopen put back to work and that have not finished: the
// reopen-attributable in-flight the wave budget subtracts. It returns ids,
// not a count, because the succeeded listing ran as an earlier READ COMMITTED
// statement: a concurrent pass that commits between the two would otherwise
// be counted twice (still listed and also in flight). The wave drops these ids
// from the listing before it plans. It is not
// countInFlightReducerWorkByDomainQuery, whose NOT IN counts failed and
// superseded rows forever. reducerqueue.ReopenSucceededReducerSetClause stamps
// last_requeue_reason = 'maintenance_reopen' and the claim path carries it,
// so a reopened row stays listed here until it finishes; a retry or a waiting
// wake restamps the reason, after which it no longer does. EXPLAIN (ANALYZE,
// BUFFERS) on PostgreSQL 18.6, 16,200 reducer rows over nine domains,
// generic plan: Index Scan on fact_work_items_stage_domain_status_idx, 2
// index searches, 144 shared buffers, 0.38 ms with the sort, no sequential
// scan.
const listMaintenanceReopenInFlightQuery = `
SELECT work_item_id
FROM fact_work_items
WHERE stage = 'reducer'
  AND domain = $1
  AND status IN ('pending', 'retrying', 'claimed', 'running')
  AND last_requeue_reason = 'maintenance_reopen'
ORDER BY work_item_id
`

// insertMaintenanceReopenOwedQuery records deferred partitions. It selects
// through scope_generations, so a generation retention already deleted drops
// out of the insert instead of failing the foreign key and rolling back the
// whole reopen pass. ON CONFLICT DO NOTHING keeps the oldest owed_since. The
// ORDER BY makes the insert take key locks in primary-key order.
const insertMaintenanceReopenOwedQuery = `
INSERT INTO deferred_maintenance_reopen_owed (domain, scope_id, generation_id, owed_since)
SELECT $1, generation.scope_id, generation.generation_id, $4
FROM unnest($2::text[], $3::text[]) AS target(scope_id, generation_id)
JOIN scope_generations AS generation
  ON generation.generation_id = target.generation_id
 AND generation.scope_id = target.scope_id
ORDER BY generation.scope_id, generation.generation_id
ON CONFLICT (domain, scope_id, generation_id) DO NOTHING
`

// deleteMaintenanceReopenOwedQuery clears owed partitions the pass replayed
// or that no longer list a succeeded item. The locking subquery takes the row
// locks in primary-key order before the delete.
const deleteMaintenanceReopenOwedQuery = `
DELETE FROM deferred_maintenance_reopen_owed AS owed
USING (
    SELECT locked.domain, locked.scope_id, locked.generation_id
    FROM deferred_maintenance_reopen_owed AS locked
    JOIN unnest($2::text[], $3::text[]) AS target(scope_id, generation_id)
      ON locked.scope_id = target.scope_id
     AND locked.generation_id = target.generation_id
    WHERE locked.domain = $1
    ORDER BY locked.scope_id, locked.generation_id
    FOR UPDATE OF locked
) AS doomed
WHERE owed.domain = doomed.domain
  AND owed.scope_id = doomed.scope_id
  AND owed.generation_id = doomed.generation_id
`

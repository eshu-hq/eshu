-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12415: Covering partial B-tree index on supply_chain_impact_canonical_winners
-- serving the unscoped posture aggregate rollup
-- (AggregateWinnersUnscopedCombinedCountQuery) via Index Only Scan without
-- reading inline JSONB payload heap pages.
--
-- Lock profile: builds concurrently in autocommit mode under SHARE UPDATE
-- EXCLUSIVE on supply_chain_impact_canonical_winners (allows concurrent
-- SELECT/INSERT/UPDATE/DELETE; blocks only concurrent DDL/VACUUM/ANALYZE) as
-- the sole statement in this migration file.
--
-- Write-amplification and index-size notes: supply_chain_impact_canonical_winners
-- holds one materialized row per canonical finding (~91k rows on a representative
-- deployment), maintained by the reducer winners maintainer rather than
-- append-only fact_records churn. The partial predicate matches the static
-- winner predicate (winner_scope_id NOT LIKE 'image://derived/%') and INCLUDEs
-- only the five small non-key columns needed for distinct repo/package counts,
-- suppression state/expiry evaluation, and static association exclusion.
-- Dropping this index (DROP INDEX CONCURRENTLY) is safe and preserves exactness.
CREATE INDEX CONCURRENTLY IF NOT EXISTS supply_chain_impact_winners_rollup_cover_idx
    ON supply_chain_impact_canonical_winners (impact_status, severity_bucket, priority_bucket)
    INCLUDE (repository_id, package_id, suppression_state, suppression_expires_at, winner_fact_id)
    WHERE winner_scope_id NOT LIKE 'image://derived/%';

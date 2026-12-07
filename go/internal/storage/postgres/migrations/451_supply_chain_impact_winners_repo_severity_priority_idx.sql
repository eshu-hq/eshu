-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12313: Composite B-tree index on supply_chain_impact_canonical_winners for
-- equality filters on (repository_id, severity_bucket) ordered by
-- (priority_score DESC, finding_id ASC) in BuildListFindingsFromWinnersQuery.
--
-- Lock profile: builds concurrently in autocommit mode under SHARE UPDATE
-- EXCLUSIVE on supply_chain_impact_canonical_winners (allows concurrent
-- SELECT/INSERT/UPDATE/DELETE; blocks only concurrent DDL/VACUUM/ANALYZE) as
-- the sole statement in this migration file.
--
-- Write-amplification and index-size notes: supply_chain_impact_canonical_winners
-- holds one materialized row per canonical finding (~87k rows in QA), updated by
-- the reducer winners maintainer rather than append-only fact_records churn. The
-- index is non-partial so Postgres proves Index Cond on (repository_id,
-- severity_bucket) for both custom and generic plans (`$1`, `$2` bind params)
-- under pgx QueryExecModeCacheDescribe without requiring extra `<> ''` guards.
-- Dropping this index (`DROP INDEX CONCURRENTLY`) is safe and preserves
-- exactness, reverting to the single-column repository/severity indexes.
CREATE INDEX CONCURRENTLY IF NOT EXISTS supply_chain_impact_winners_repo_severity_priority_idx
    ON supply_chain_impact_canonical_winners (repository_id, severity_bucket, priority_score DESC, finding_id);

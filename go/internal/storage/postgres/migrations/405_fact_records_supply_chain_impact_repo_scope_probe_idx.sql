-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12011: repository_scope probes reducer_package_consumption_correlation and
-- reducer_ci_cd_run_correlation by (scope_id, generation_id). Without a
-- kind-partial index leading on (scope_id, generation_id), PostgreSQL 18's
-- generic plan flips onto fact_records_scope_generation_keyset_idx and scans
-- millions of monorepo file/code rows.
-- Generated text: factimpact.NewIndexes; TestNewIndexStatementsMatchMigrations pins
-- it. Keep this the only statement in the file (CONCURRENTLY cannot run inside a
-- multi-statement string, and the runner lifts lock_timeout only for a sole
-- concurrent index statement).
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_supply_chain_impact_repo_scope_probe_idx
    ON fact_records (scope_id, generation_id, fact_kind, fact_id)
    WHERE fact_kind IN ('reducer_package_consumption_correlation', 'reducer_ci_cd_run_correlation')
      AND is_tombstone = FALSE;

-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #10643: covering btree for the advisory_id loose index scan arm of the holder fan-out read.
-- Keyed on (advisory_id, scope_id, generation_id) partial on non-empty advisory_id so a
-- WITH RECURSIVE skip-scan jumps directly to each distinct (scope_id, generation_id) pair
-- via Index Only Scan instead of scanning every matching support row. The existing
-- supply_chain_impact_finding_supports_advisory_idx (advisory_id, fact_id) stays in place
-- during rollout and is retired in a follow-up cleanup PR after QA verification.
--
-- CONCURRENTLY, so the build does not block writers on the supports table.
-- Single statement: a concurrent build cannot run inside a transaction block. A
-- failed build leaves an INVALID index; the schema apply path drops it by name
-- before re-running this file (concurrentIndexNamesForInvalidCleanup). The schema
-- Job returns only after the build is valid, and the reducer that reads the index
-- rolls out after the Job. The build waits for transactions older than its
-- snapshot, so run it with no long transaction open.
CREATE INDEX CONCURRENTLY IF NOT EXISTS supply_chain_impact_finding_supports_advisory_scope_gen_idx
    ON supply_chain_impact_finding_supports (advisory_id, scope_id, generation_id)
    WHERE advisory_id <> '';

-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- 538_supply_chain_impact_supports_covering_winner_v2_idx.sql (#12366):
-- the covering winner index for the KEV-first TOP-1-per-key probe. It is
-- migration 366's index with known_exploited DESC inserted into the ranking
-- key order (priority_score DESC, known_exploited DESC,
-- has_payload_finding_id DESC, fact_id ASC), so the probe stays an Index
-- Only Scan with no Sort node for the winner step under the new total
-- order. known_exploited must stay a key column: an INCLUDE column cannot
-- serve ordering, and it is not duplicated in INCLUDE. The identifier
-- prefix and INCLUDE list are migration 366's, unchanged. Migration 539
-- drops the v1 index, so the pair is a net-zero replacement; migration
-- 366 itself stays byte-immutable.
--
-- CONCURRENTLY, so the build does not block impact writers. Single statement: a
-- concurrent build cannot run inside a transaction block. A failed build leaves an
-- INVALID index; the schema apply path drops it by name before re-running this
-- file (concurrentIndexNamesForInvalidCleanup).
CREATE INDEX CONCURRENTLY IF NOT EXISTS supply_chain_impact_finding_supports_covering_winner_v2_idx
    ON supply_chain_impact_finding_supports (
        (package_id),
        (repository_id),
        (subject_digest),
        (COALESCE(NULLIF(cve_id, ''), NULLIF(advisory_id, ''), '')),
        (advisory_id),
        canonical_key,
        priority_score DESC,
        known_exploited DESC,
        has_payload_finding_id DESC,
        fact_id ASC
    )
    INCLUDE (scope_id, generation_id, key_presence, cve_id);

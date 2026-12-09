-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12419: sparse partial expression index on fact_records for
-- reducer_cloud_resource_identity rows with management_origin in
-- ('applied', 'declared'), keyed by (management_origin, normalized
-- raw_identity with Azure /subscriptions/... paths case-folded via lower()).
-- Restricting the partial predicate to managed origins eliminates 90-99%
-- 'observed' row bloat while serving management_origin=applied|declared
-- candidate lookups without scanning fact_records.
--
-- This file must remain one concurrent statement: PostgreSQL rejects CREATE
-- INDEX CONCURRENTLY in a transaction block, and the migration coordinator
-- executes sole concurrent-index definitions in autocommit mode.
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_cloud_resource_identity_origin_raw_idx
    ON fact_records ((payload->>'management_origin'), (
        CASE
            WHEN lower(NULLIF(btrim(payload->>'raw_identity'), '')) LIKE '/subscriptions/%'
            THEN lower(NULLIF(btrim(payload->>'raw_identity'), ''))
            ELSE NULLIF(btrim(payload->>'raw_identity'), '')
        END
    ))
    WHERE fact_kind = 'reducer_cloud_resource_identity'
      AND is_tombstone = FALSE
      AND payload->>'management_origin' IN ('applied', 'declared');

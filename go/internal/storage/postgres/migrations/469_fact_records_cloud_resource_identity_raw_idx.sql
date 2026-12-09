-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12419: partial expression index on fact_records normalized raw_identity
-- (case-folding Azure /subscriptions/... paths via lower()) for
-- reducer_cloud_resource_identity enrichment and observed-origin probes,
-- bridging payloadcore.CloudResourceUID owner rows to cloudinventory identity
-- facts without scanning fact_records.
--
-- This file must remain one concurrent statement: PostgreSQL rejects CREATE
-- INDEX CONCURRENTLY in a transaction block, and the migration coordinator
-- executes sole concurrent-index definitions in autocommit mode.
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_cloud_resource_identity_raw_idx
    ON fact_records ((
        CASE
            WHEN lower(NULLIF(btrim(payload->>'raw_identity'), '')) LIKE '/subscriptions/%'
            THEN lower(NULLIF(btrim(payload->>'raw_identity'), ''))
            ELSE NULLIF(btrim(payload->>'raw_identity'), '')
        END
    ))
    WHERE fact_kind = 'reducer_cloud_resource_identity'
      AND is_tombstone = FALSE
      AND btrim(COALESCE(payload->>'raw_identity', '')) <> '';

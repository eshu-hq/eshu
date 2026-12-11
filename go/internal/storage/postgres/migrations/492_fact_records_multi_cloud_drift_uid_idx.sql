-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12489: partial expression index for the cloud resource list enrichment
-- drift_multi_facts probe, which fetches one page's multi-cloud runtime drift
-- findings by payload->>'cloud_resource_uid'. Without it the probe drove from
-- every active scope through fact_records_scope_generation_idx and filtered
-- every multi-cloud drift finding in the corpus on each page request. The
-- partial predicate matches the probe's fact_kind and tombstone filters, so
-- only live multi-cloud drift findings pay the write cost.
--
-- This file must remain one concurrent statement: PostgreSQL rejects CREATE
-- INDEX CONCURRENTLY in a transaction block, and the migration coordinator
-- executes sole concurrent-index definitions in autocommit mode.
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_multi_cloud_drift_uid_idx
    ON fact_records ((payload->>'cloud_resource_uid'))
    WHERE fact_kind = 'reducer_multi_cloud_runtime_drift_finding'
      AND is_tombstone = FALSE;

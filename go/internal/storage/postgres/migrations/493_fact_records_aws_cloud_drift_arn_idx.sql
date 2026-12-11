-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12489: partial expression index for the cloud resource list enrichment
-- drift_aws_facts probe, which fetches one page's AWS runtime drift findings
-- by payload->>'arn'. The only other index scoped to this fact kind is
-- fact_records_aws_cloud_runtime_drift_fencing_token_idx (090), which cannot
-- serve an ARN lookup, so the probe drove from every active scope and
-- filtered every AWS drift finding on each page request. The partial
-- predicate matches the probe's fact_kind and tombstone filters.
--
-- This file must remain one concurrent statement: PostgreSQL rejects CREATE
-- INDEX CONCURRENTLY in a transaction block, and the migration coordinator
-- executes sole concurrent-index definitions in autocommit mode.
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_aws_cloud_drift_arn_idx
    ON fact_records ((payload->>'arn'))
    WHERE fact_kind = 'reducer_aws_cloud_runtime_drift_finding'
      AND is_tombstone = FALSE;

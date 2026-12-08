-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12310: the supply-chain-impact and sbom-attestation cross-scope SSM host
-- stages read through ListSSMHostFactEnvelopes, which narrows every pass to
-- the EC2 instance IDs the pass's own SBOM evidence names
-- (payload->>'instance_id' = ANY($1)). Without a dedicated access path that
-- predicate examines every active-generation aws_ssm_host_application and
-- aws_ssm_host_platform row -- one row per application per instance per
-- generation, so the examined set grows with fleet size times installed
-- applications -- before the instance filter applies.
--
-- This partial expression index serves exactly that read: a leading JSONB
-- expression column for the caller-supplied instance IDs, scoped to exactly
-- the two SSM host kinds this reader consumes, with the tombstone check
-- folded into the predicate so a retracted host's stale instance claim stays
-- out of the index entirely. The query's WHERE clause already repeats the
-- partial predicate verbatim (kind IN-list, is_tombstone = FALSE), so the
-- planner can match the index without a query change.
--
-- Lock profile: builds concurrently in autocommit mode under SHARE UPDATE
-- EXCLUSIVE on fact_records (allows concurrent SELECT/INSERT/UPDATE/DELETE;
-- blocks only concurrent DDL/VACUUM/ANALYZE) as the sole statement in this
-- migration file.
--
-- Dropping this index (DROP INDEX CONCURRENTLY) preserves exactness and
-- reverts the per-pass host read to the pre-index row scan.
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_ssm_host_instance_idx
    ON fact_records ((payload->>'instance_id'), fact_kind)
    WHERE fact_kind IN ('aws_ssm_host_application', 'aws_ssm_host_platform')
      AND is_tombstone = FALSE;

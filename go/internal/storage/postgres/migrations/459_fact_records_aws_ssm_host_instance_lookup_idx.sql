-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12310: partial btree backing active-generation SSM host application and
-- platform instance lookups (ssmhost.BuildActiveHostFactsSQL:
-- `fact.fact_kind = ANY($1) AND fact.payload->>'instance_id' = ANY($2)`),
-- ordered by fact_id ASC for keyset cursor pagination. Single statement:
-- CONCURRENTLY cannot run inside a transaction block.
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_aws_ssm_host_instance_lookup_idx
    ON fact_records (
        fact_kind,
        (payload->>'instance_id'),
        scope_id,
        generation_id,
        fact_id ASC
    )
    WHERE fact_kind IN ('aws_ssm_host_application', 'aws_ssm_host_platform')
      AND is_tombstone = FALSE;

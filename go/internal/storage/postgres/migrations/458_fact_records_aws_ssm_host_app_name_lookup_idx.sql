-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12310: partial btree (text_pattern_ops) backing active-generation SSM host
-- application lookups (ssmhost.BuildActiveApplicationFactsSQL): supports both
-- case-insensitive exact match (`LOWER(COALESCE(fact.payload->>'name', '')) = ANY(...)`)
-- and escaped LIKE prefix matching (`LIKE prefix.pattern ESCAPE '\'`), ordered by
-- fact_id ASC for keyset cursor pagination. Single statement: CONCURRENTLY cannot
-- run inside a transaction block.
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_aws_ssm_host_app_name_lookup_idx
    ON fact_records (
        (LOWER(COALESCE(payload->>'name', ''))) text_pattern_ops,
        scope_id,
        generation_id,
        fact_id ASC
    )
    WHERE fact_kind = 'aws_ssm_host_application'
      AND is_tombstone = FALSE;

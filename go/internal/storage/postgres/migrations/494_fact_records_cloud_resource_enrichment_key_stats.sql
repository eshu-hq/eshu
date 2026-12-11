-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12489: whole-table extended statistics for the two cloud resource list
-- enrichment lookup expressions whose only indexes are partial: the AWS drift
-- ARN (payload->>'arn', migration 493's key) and the normalized identity raw
-- identity (migration 469's key). The planner does not use a partial index's
-- expression statistics (the #6946 finding recorded in migration 119), so
-- each per-key lookup got the default 0.5% selectivity: on a 60k-resource
-- corpus one ARN estimated 150 rows and one raw identity 295, both actually
-- 1. The page plan still used the right indexes, but its inflated cost
-- (~182k) crossed jit_above_cost and PostgreSQL spent ~80 ms on JIT
-- compilation for a query that executes in ~6 ms.
--
-- Extended statistics on the same expressions cover the whole table and are
-- used for these equality estimates. The raw-identity expression is
-- byte-identical to migrations.CloudResourceIdentityRawIdentitySQL("").
-- ANALYZE populates the objects immediately so the first page read after
-- bootstrap plans correctly; autovacuum keeps them current afterwards.
-- IF NOT EXISTS for rerun safety.
CREATE STATISTICS IF NOT EXISTS fact_records_cloud_resource_arn_stats
    ON ((payload->>'arn'))
    FROM fact_records;
CREATE STATISTICS IF NOT EXISTS fact_records_cloud_resource_identity_raw_stats
    ON ((CASE WHEN lower(NULLIF(btrim(payload->>'raw_identity'), '')) LIKE '/subscriptions/%' THEN lower(NULLIF(btrim(payload->>'raw_identity'), '')) ELSE NULLIF(btrim(payload->>'raw_identity'), '') END))
    FROM fact_records;
ANALYZE fact_records;

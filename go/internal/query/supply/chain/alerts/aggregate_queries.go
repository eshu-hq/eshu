// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package alerts

// SQL for the reducer-owned security-alert reconciliation aggregate read model.
// Each query materializes the partial-index fact_records scan in
// candidate_facts before joining ingestion_scopes and scope_generations so
// Postgres drives from the security-alert partial indexes instead of looping
// active scopes. It then keeps the latest comparison row per provider/alert/
// repository/package/advisory key, applies the requested repository scope ($1)
// and the scoped-token grant set ($8), and only then ranks, filters ($6/$7),
// groups, and pages so aggregate totals and inventory buckets never include
// reconciliation rows outside a scoped caller's granted repositories.
//
// All SQL text below is unexported; aggregates_test.go pins the exact text
// and grant-predicate ordering in-package
// (TestSecurityAlertReconciliationAggregateQueriesUseCurrentProviderAlertRows,
// TestSecurityAlertReconciliationAggregateSourceFreshnessUsesCurrentFactAlias).

const aggregateRankingCTE = `
WITH candidate_facts AS MATERIALIZED (
  SELECT
      fact.fact_id,
      fact.scope_id,
      fact.generation_id,
      fact.observed_at,
      fact.ingested_at,
      fact.payload
  FROM fact_records AS fact
  WHERE fact.fact_kind = 'reducer_security_alert_reconciliation'
    AND fact.is_tombstone = FALSE
    AND fact.domain_family = 'reducer_derived'
    AND (
      COALESCE(cardinality($1::text[]), 0) = 0
      OR fact.payload->>'repository_id' = ANY($1::text[])
      OR fact.payload->>'provider_repository_id' = ANY($1::text[])
      OR fact.payload->>'scope_id' = ANY($1::text[])
    )
    AND ($2 = '' OR fact.payload->>'provider' = $2)
    AND ($3 = '' OR fact.payload->>'package_id' = $3)
    AND ($4 = '' OR fact.payload->'cve_ids' ? $4)
    AND ($5 = '' OR fact.payload->'ghsa_ids' ? $5)
    AND (
      COALESCE(cardinality($8::text[]), 0) = 0
      OR fact.payload->>'repository_id' = ANY($8::text[])
      OR fact.payload->>'provider_repository_id' = ANY($8::text[])
      OR fact.payload->>'scope_id' = ANY($8::text[])` + shardGrantMatch8 + `
    )
),
security_alert_current AS (
  SELECT
      fact.payload,
      ROW_NUMBER() OVER (
        PARTITION BY
          COALESCE(NULLIF(fact.payload->>'provider', ''), 'unknown'),
          COALESCE(NULLIF(fact.payload->>'provider_alert_id', ''), NULLIF(fact.payload->>'provider_alert_number', ''), 'unknown'),
          COALESCE(NULLIF(fact.payload->>'provider_repository_id', ''), NULLIF(fact.payload->>'scope_id', ''), NULLIF(fact.payload->>'repository_id', ''), 'unknown'),
          COALESCE(NULLIF(fact.payload->>'package_id', ''), 'unknown'),
          COALESCE(NULLIF(fact.payload->'cve_ids', 'null'::jsonb), '[]'::jsonb),
          COALESCE(NULLIF(fact.payload->'ghsa_ids', 'null'::jsonb), '[]'::jsonb)
        ORDER BY
          fact.observed_at DESC,
          fact.ingested_at DESC,
          CASE fact.payload->>'reconciliation_status'
            WHEN 'stale' THEN 50
            WHEN 'matched' THEN 40
            WHEN 'unmatched' THEN 30
            WHEN 'fixed' THEN 20
            WHEN 'dismissed' THEN 20
            WHEN 'provider_only' THEN 0
            ELSE 10
          END DESC,
          fact.fact_id DESC
      ) AS security_alert_current_rank
  FROM candidate_facts AS fact
  JOIN ingestion_scopes AS scope
    ON scope.scope_id = fact.scope_id
   AND scope.active_generation_id = fact.generation_id
  JOIN scope_generations AS generation
    ON generation.scope_id = fact.scope_id
   AND generation.generation_id = fact.generation_id
  WHERE generation.status = 'active'
)
`

// sourceFreshnessGroupExpr is the group-by expression for the
// by-source-freshness aggregate bucket.
const sourceFreshnessGroupExpr = `
COALESCE(
  NULLIF(current_fact.payload->>'source_freshness', ''),
  CASE
    WHEN current_fact.payload->>'collection_coverage_state' = 'incomplete' THEN 'partial'
    ELSE 'active'
  END
)
`

// aggregateRollupQuery computes the count handler's total and four grouped
// bucket rollups (reconciliation_status, provider, provider_state, and
// source_freshness) in a single pass via GROUP BY GROUPING SETS (#12415).
const aggregateRollupQuery = aggregateRankingCTE + `,
filtered_current AS (
  SELECT
      COALESCE(NULLIF(current_fact.payload->>'reconciliation_status', ''), 'unknown') AS reconciliation_status,
      COALESCE(NULLIF(current_fact.payload->>'provider', ''), 'unknown') AS provider,
      COALESCE(NULLIF(current_fact.payload->>'provider_state', ''), 'unknown') AS provider_state,
      ` + sourceFreshnessGroupExpr + ` AS source_freshness
  FROM security_alert_current AS current_fact
  WHERE current_fact.security_alert_current_rank = 1
    AND ($6 = '' OR current_fact.payload->>'provider_state' = $6)
    AND ($7 = '' OR current_fact.payload->>'reconciliation_status' = $7)
)
SELECT
    GROUPING(reconciliation_status) AS grouping_reconciliation_status,
    GROUPING(provider) AS grouping_provider,
    GROUPING(provider_state) AS grouping_provider_state,
    GROUPING(source_freshness) AS grouping_source_freshness,
    reconciliation_status,
    provider,
    provider_state,
    source_freshness,
    COUNT(*) AS bucket_count
FROM filtered_current
GROUP BY GROUPING SETS (
    (),
    (reconciliation_status),
    (provider),
    (provider_state),
    (source_freshness)
);
`

// AggregateRollupSQL is the single-pass GROUPING SETS statement executed by
// CountSecurityAlertReconciliations. Exported as a constant so live PostgreSQL
// EXPLAIN proofs measure the exact shipped statement text.
const AggregateRollupSQL = aggregateRollupQuery

// inventoryQueryTemplate is the paginated grouped-bucket inventory query
// template; %s is substituted with a group-by expression from
// inventoryGroupExpression.
const inventoryQueryTemplate = aggregateRankingCTE + `
SELECT %s AS bucket, COUNT(*) AS bucket_count
FROM security_alert_current AS current_fact
WHERE current_fact.security_alert_current_rank = 1
  AND ($6 = '' OR current_fact.payload->>'provider_state' = $6)
  AND ($7 = '' OR current_fact.payload->>'reconciliation_status' = $7)
GROUP BY bucket
ORDER BY bucket_count DESC, bucket
LIMIT $9 OFFSET $10;
`

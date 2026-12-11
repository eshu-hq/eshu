# Cloud resource list enrichment migrations (#12489)

These migrations serve the Postgres enrichment stage of
`GET /api/v0/cloud/resources` (`buildCloudResourceEnrichmentFactsQuery` in
`go/internal/query/resource_enrichment_sql.go`). The query drives each
keyed CTE from the page's distinct keys with a `CROSS JOIN LATERAL ... OFFSET 0`
lookup, so each key costs one equality probe on `fact_records` instead of a scan
of every fact of that kind in the active generations.

## Migration 492: multi-cloud drift uid index

`492_fact_records_multi_cloud_drift_uid_idx.sql` concurrently adds the partial
B-tree `fact_records_multi_cloud_drift_uid_idx` on
`(payload->>'cloud_resource_uid')` where
`fact_kind = 'reducer_multi_cloud_runtime_drift_finding'` and
`is_tombstone = FALSE`. It serves the `drift_multi_facts` lookup, which had no
index on its key before.

## Migration 493: AWS drift ARN index

`493_fact_records_aws_cloud_drift_arn_idx.sql` concurrently adds the partial
B-tree `fact_records_aws_cloud_drift_arn_idx` on `(payload->>'arn')` where
`fact_kind = 'reducer_aws_cloud_runtime_drift_finding'` and
`is_tombstone = FALSE`. It serves the `drift_aws_facts` lookup.

Each concurrent index is the only statement in its file, as the migration
runner requires for `CREATE INDEX CONCURRENTLY`.

## Migration 494: key expression statistics

`494_fact_records_cloud_resource_enrichment_key_stats.sql` creates whole-table
expression statistics on `(payload->>'arn')` and on the normalized
`raw_identity` expression (`CloudResourceIdentityRawIdentitySQL`), then runs
`ANALYZE fact_records`. PostgreSQL does not use expression statistics gathered
for a partial index, so without these the planner assumed a default selectivity
for the per-key lookups. That pushed the estimated plan cost above
`jit_above_cost`, and JIT compilation took about 88 ms of a 94 ms execution on a
60,000-resource corpus. With the statistics the plan cost is about 20,600 and
JIT does not start. Migration `119` (#6946) set the precedent for this pattern.

`CREATE STATISTICS` takes a `SHARE UPDATE EXCLUSIVE` lock on `fact_records`
(checked with `pg_locks` on PostgreSQL 18), which does not block reads or
writes. The `ANALYZE` samples the table and does not rewrite it.

## Measured effect

Local PostgreSQL 18, 60,000 owner rows, 370,000 facts, median of five
runs (`TestCloudResourceStageProfileLive` in `go/internal/query`):

| Variant | Enrichment before | Enrichment after |
|---|---|---|
| unfiltered | 235 ms | 12.3 ms |
| provider=aws | 166 ms | 6.7 ms |
| provider=aws, type | 174 ms | 5.9 ms |
| scoped, provider=aws, type | 155 ms | 11.0 ms |

Root buffers in the enrichment plan fell from 238,063 to about 3,000.

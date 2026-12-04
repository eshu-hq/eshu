# iamcantargets

Postgres implementation of `iamcan.CrossScopeTargetLoader` for the IAM
CAN_PERFORM projection (#6785, #12027).

## Why it exists

AWS collector activations may split services across distinct scopes of the same
account — legacy per-service scopes (`aws:<account>:<region>:<service>`),
service-sliced activation scopes (`aws:<account>:<region>:<slice>`), or
3-part single-activation regional scopes (`aws:<account>:<region>`). When an IAM
permission targets a resource owned by a sibling scope in the same account, this
store resolves the exact target ARNs without assuming the 4th segment equals a
single AWS service kind.

## How it reads

1. `candidateScopesQuery` samples every candidate scope in one round trip. A
   candidate matches the account, has either 3-part `aws:<account>:<region>` or
   4-part `aws:<account>:<region>:<slice>` syntax, matches a requested region
   (or any region when a regionless S3 bucket ARN is requested), and is not the
   permission's own scope. Per scope it returns the active generation, whether
   that generation is `active`, whether `aws_resource_materialization` published
   `canonical_nodes_committed` on `cloud_resource_uid` for it, and whether any
   generation is still `pending`.
2. `batchedTargetFactsQuery` reads only the requested exact `aws_resource` ARNs
   across all active candidate `(scope_id, active_generation_id)` pairs in one
   batched round trip, pinned to the generations the readiness sample saw.
   Sampling before loading prevents a generation that activates mid-call from
   being judged against another generation's committed flag.

The handler, not this store, decides resolved, not-ready, or unresolved.

## Cost

Measured before landing on PostgreSQL 18.7 (`postgres:18-alpine`, full
440-migration Eshu schema, `SET plan_cache_mode = force_generic_plan`,
`VACUUM ANALYZE`) with 25 100 seeded scopes (50 accounts x 17 regions x 6
scopes [1 3-part + 5 4-part slices], plus 20 000 git; +2 bootstrap sentinels),
75 300 seeded generations (+2 bootstrap), and 40 800 `aws_resource` facts:

- `candidateScopesQuery` (regional, 5 matched scopes): **0.801 ms** (vs `origin/main` legacy 4-part join 1.631 ms matching 4/5)
- `batchedTargetFactsQuery` (regional, 5 scopes, 3 ARNs, 1 round trip): **0.054 ms** (vs 5 per-scope `ListFactsByKindAndPayloadValue` calls summing 0.057 ms across 5 round trips)
- Net regional total (2 DB round trips): **0.855 ms** (vs `origin/main` 1.688 ms across 6 round trips)
- `candidateScopesQuery` (account-wide S3, 101 matched scopes): **1.176 ms** (vs `origin/main` legacy `:s3`-only join 1.495 ms matching 17/101)
- `batchedTargetFactsQuery` (account-wide S3, 101 scopes, 17 ARNs, 1 round trip): **0.462 ms** (vs 101 per-scope `ListFactsByKindAndPayloadValue` calls summing 1.114 ms across 101 round trips)
- Net account-wide S3 total (2 DB round trips): **1.638 ms** (vs `origin/main` 2.609 ms across 102 round trips)

`candidateScopesQuery` narrows `ingestion_scopes` via `ingestion_scopes_source_idx`
(Bitmap Index Scan on `source_system = 'aws'`) and byte-wise `starts_with`
account-prefix filtering inside `account_scopes AS MATERIALIZED`, then validates
exact 3-part/4-part `split_part` shapes with zero regex and zero
collation-dependent range inequalities. Per-candidate probes use
`scope_generations_scope_generation_idx` (Index Scan),
`graph_projection_phase_state_pkey` (Index Only Scan, `Heap Fetches: 0`), and
`scope_generations_scope_idx` (Index Only Scan, `Heap Fetches: 0`).
`batchedTargetFactsQuery` uses a Nested Loop of
`fact_records_scope_generation_keyset_idx` index scans.

## Telemetry

The store registers no metric. The CAN_PERFORM handler reports every lookup outcome through `eshu_dp_iam_can_perform_cross_scope_targets_total{outcome}` and every defer through `eshu_dp_reducer_readiness_waits_total{domain,outcome}`. A store error fails the intent as an ordinary error, visible through `eshu_dp_reducer_executions_total`, never as a readiness miss.

## Related

- `go/internal/reducer/iamcan` (the consumer)
- #6785, #12027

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
440-migration Eshu schema, `SET plan_cache_mode = force_generic_plan`) with
25 100 seeded scopes (50 accounts x 17 regions x 6 scopes [1 3-part + 5 4-part
slices], plus 20 000 git; +2 bootstrap sentinels), 75 300 seeded generations
(+2 bootstrap), and 40 800 `aws_resource` facts:

- `candidateScopesQuery` (regional, 5 matched scopes): **7.433 ms** (vs `origin/main` legacy 4-part join 2.933 ms matching 4/5)
- `candidateScopesQuery` (account-wide S3, 101 matched scopes): **8.656 ms** (vs `origin/main` legacy `:s3`-only join 2.643 ms matching 17/101)
- `batchedTargetFactsQuery` (regional, 5 scopes, 3 ARNs, 1 round trip): **0.092 ms** (vs 5 per-scope `ListFactsByKindAndPayloadValue` calls summing 0.119 ms server time across 5 round trips)
- `batchedTargetFactsQuery` (account-wide S3, 101 scopes, 17 ARNs, 1 round trip): **0.766 ms** (vs 101 per-scope `ListFactsByKindAndPayloadValue` calls summing 2.414 ms server time across 101 round trips)

The `ingestion_scopes` filter scans `ingestion_scopes` (default collation cannot
serve a `LIKE` prefix); per-candidate probes use
`scope_generations_scope_generation_idx` (Index Scan),
`graph_projection_phase_state_pkey` (Index Only Scan), and
`scope_generations_scope_idx` (Index Only Scan). `batchedTargetFactsQuery` uses
a Nested Loop of `fact_records_scope_generation_keyset_idx` index scans.

## Telemetry

The store registers no metric. The CAN_PERFORM handler reports every lookup outcome through `eshu_dp_iam_can_perform_cross_scope_targets_total{outcome}` and every defer through `eshu_dp_reducer_readiness_waits_total{domain,outcome}`. A store error fails the intent as an ordinary error, visible through `eshu_dp_reducer_executions_total`, never as a readiness miss.

## Related

- `go/internal/reducer/iamcan` (the consumer)
- #6785, #12027

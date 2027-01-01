# internal/storage/postgres/kubernetes

Postgres write store for the live Kubernetes object read model
(`kubernetes_live_objects_current`, migration
`466_kubernetes_live_objects_current.sql`). The
`kubernetes_namespace_materialization` reducer domain writes it; the
fleet object search, summary, and topology surfaces read it.

It also holds `CrossScopeStore`, the read-only cross-scope lookup the
`kubernetes_topology_materialization` bridges use.

## Exported Surface

- `Store` / `NewStore` — transaction-required writer.
  `ReplaceClusterGeneration` applies one cluster scope generation atomically.
  `ReplaceClusterOwnership` applies one generation's
  reducer-derived ownership rows into
  `kubernetes_live_object_ownership_current` (migration 558) and propagates
  `owning_repo_id` into `kubernetes_live_objects_current`: it takes
  the ownership cluster advisory lock, checks superseded generations, batch-upserts
  on `(cluster_id, object_id)` and retracts stale rows (complete writes delete
  scope/cluster rows outside the desired set; non-complete writes delete only
  observed objects outside it), then takes the live-objects cluster advisory
  lock (acyclic with `ReplaceClusterGeneration`, which acquires only the
  live-objects lock) to batch-update changed `owning_repo_id` values and clear
  retracted owners. `ReplaceClusterGeneration` left-joins
  `kubernetes_live_object_ownership_current` and preserves non-empty
  `owning_repo_id` on conflict so object refreshes never erase reducer-derived
  ownership.
- `OwnershipRow`, `OwnershipGenerationWrite`, `OwnershipWriteResult` —
  typed ownership write model; `OwnershipSourceBindsLiveWorkload`,
  `OwnershipSourceGitOpsDeploysFrom`, and `OwnershipSourceDeploysFrom` name
  the graph evidence each row was derived from.
- `Object`, `Deletion`, `GenerationWrite`, `WriteResult` — typed write model
  and per-write outcome counts.
- `PruneStatusApplied`, `PruneStatusPartialApplied`, `PruneStatusNotComplete`,
  `PruneStatusNoWatermark`, `PruneStatusNotActive`, `PruneStatusSuperseded` —
  values of `WriteResult.PruneStatus`.
- `PruneFenceSourceWrite`, `PruneFenceSourceCommitFence`,
  `PruneFenceSourceWatermarkOnly` — values of `WriteResult.PruneFenceSource`,
  the origin of an applied prune's fencing bound.
- `ErrTransactionRequired` — the database cannot open a transaction.
- `CrossScopeStore` / `NewCrossScopeStore` — read-only lookups over other
  scopes' active generations: `LookupAWSResources` (aws_resource facts by
  target key through the `eshu_aws_resource_target_keys_v1` GIN expression
  index, filtered by resource type), `LookupAWSResourcesByARN` (active
  `aws_resource` facts by exact ARN across any resource type through the same
  `eshu_aws_resource_target_keys_v1` GIN index), `LookupAWSLoadBalancers` (ELBv2 and
  classic ELB facts whose correlation anchor equals a hostname once both
  sides are folded by `NormalizeLoadBalancerHost`; the ELB scanners keep the
  AWS DNSName's case and the GIN index is case-sensitive, so this read walks
  active scopes' `aws_resource` rows through `fact_records_scope_generation_idx`,
  with the Go fold as the final check), `LookupDNSRecords`
  (`dns_records_current` by normalized name or alias target, A/AAAA/CNAME),
  and `LookupGitOpsApplications` / `LookupGitOpsApplicationsByDestinationServers`
  (active `kubernetes_live.gitops_application` facts by application name or by
  normalized external `destination_server` URL carrying an explicit destination
  cluster identity across active `kubernetes_runtime` scope generations via the
  leaf index `fact_records_kubernetes_runti_scope_id_generation_id_fact_k_idx`
  (`scope_id, generation_id, fact_kind, observed_at DESC`); the unforced
  populated-fixture plan is pinned by
  `TestLookupGitOpsApplicationsLivePopulatedUnforcedPlan`).
- `DNSRecordCandidate` — one DNS record row; `NormalizeHostname` matches
  `clouddns.NormalizeDNSName`; `NormalizeLoadBalancerHost` is
  `NormalizeHostname` without the `dualstack.` prefix, and the load balancer
  SQL folds anchors the same way (live parity check).

## Write Order

`ReplaceClusterGeneration` runs one transaction:

1. `pg_advisory_xact_lock` keyed on `cluster_id`. The primary key is
   `(cluster_id, object_id)`, so two scopes that observe one cluster share
   the lock. One lock per transaction gives no lock-order cycle.
2. Read `ingestion_scopes.active_generation_id`. If another generation is
   active, the write is stale: it changes nothing and reports `Superseded`.
3. Batched `UNNEST` upsert (500 rows per statement), deduplicated and sorted
   by `object_id`. `ON CONFLICT ... WHERE` applies generation-aware fencing: within one generation the higher `fencing_token` wins, then `observed_at`; across generations the later `observed_at` wins, then `fencing_token`, then `generation_id` (bytewise).
   An identical replay (equal fence within one generation) still converges.
4. Tombstone deletes under the same fencing rule, applied for partial and
   complete generations.
5. When `Complete` is true, delete this scope's rows for the cluster that the
   generation did not observe (`PruneStatusApplied`). When `Complete` is false
   and `PruneKinds` is non-empty, restrict that same delete to the named kinds
   (`pruneAbsentObjectsByKindsSQL` with `kind = ANY($7::text[])` when fenced,
   or `pruneAbsentObjectsByKindsByWatermarkSQL` with `kind = ANY($5::text[])`
   when watermark-only; `PruneStatusPartialApplied`), leaving rows of all
   other kinds untouched. In both cases a row is pruned only when the prune
   fence (`GenerationID`, token, watermark) strictly outranks it under the same
   generation-aware ordering upserts use.
   A zero watermark falls back to `scope_generations.observed_at`; without
   that row the prune is skipped (`no_watermark`). The token is
   `GenerationWrite.FencingToken` when `HasFencingToken` is set or the token
   is positive (`write`); a positive token is never discarded.
   An empty generation has no facts to carry one, so the store reads
   `MAX(fencing_token)` from `generation_commit_fences` (`commit_fence`);
   with no fence row it prunes by `observed_at < $watermark` alone
   (`watermark_only`), and only when step 2 read this generation as the
   scope's active generation; otherwise the prune is skipped (`not_active`).

## Invariants

- A partial generation with empty `PruneKinds` (decided fail-closed by the
  caller) never prunes; a partial generation with non-empty `PruneKinds` never
  deletes rows whose `kind` is outside `PruneKinds`.
- A stale retry never regresses a newer row, and an identical replay
  converges to the same rows.
- A late retry of an older complete generation cannot delete rows that a
  newer generation wrote: the superseded check skips it, and the fencing
  order bounds the prune when no active generation is recorded.
- A newer generation on its first lease (token 1) replaces and prunes rows
  an older generation wrote after a lease reclaim (token > 1), because
  across generations `observed_at` outranks the token; a late retry of the
  older generation never regresses or prunes the newer generation's rows.
- Driver errors are wrapped with the failing step (`%w`), so retry
  classification still sees the cause.
- `scope_id` references `ingestion_scopes ON DELETE CASCADE`, so scope
  retirement removes the rows at phase 3.
- No column holds Secret or ConfigMap data values or object annotations.
  `metadata_summary` carries an explicit per-kind allowlist built by the
  reducer.

## Verification

```bash
GOTOOLCHAIN=go1.26.12 go -C go test -race -count=1 ./internal/storage/postgres/kubernetes
```

Live PostgreSQL proofs (scheduled group `kubernetes_objects`):

```bash
ESHU_KUBERNETES_LIVE_OBJECTS_STORE_PROOF_DSN='postgres://...' \
ESHU_KUBERNETES_LIVE_OBJECTS_STORE_PROOF_DISPOSABLE=1 \
  go -C go test -race -count=1 -run Live ./internal/storage/postgres/kubernetes
```

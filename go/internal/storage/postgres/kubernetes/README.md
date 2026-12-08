# internal/storage/postgres/kubernetes

Postgres write store for the live Kubernetes object read model
(`kubernetes_live_objects_current`, migration
`466_kubernetes_live_objects_current.sql`). The
`kubernetes_namespace_materialization` reducer domain writes it; the #12232
fleet object search, summary, and topology surfaces read it.

## Exported Surface

- `Store` / `NewStore` — transaction-required writer.
  `ReplaceClusterGeneration` applies one cluster scope generation atomically.
- `Object`, `Deletion`, `GenerationWrite`, `WriteResult` — typed write model
  and per-write outcome counts.
- `PruneStatusApplied`, `PruneStatusNotComplete`, `PruneStatusNoWatermark`,
  `PruneStatusSuperseded` — values of `WriteResult.PruneStatus`.
- `ErrTransactionRequired` — the database cannot open a transaction.

## Write Order

`ReplaceClusterGeneration` runs one transaction:

1. `pg_advisory_xact_lock` keyed on `cluster_id`. The primary key is
   `(cluster_id, object_id)`, so two scopes that observe one cluster share
   the lock. One lock per transaction gives no lock-order cycle.
2. Read `ingestion_scopes.active_generation_id`. If another generation is
   active, the write is stale: it changes nothing and reports `Superseded`.
3. Batched `UNNEST` upsert (500 rows per statement), deduplicated and sorted
   by `object_id`. `ON CONFLICT ... WHERE` keeps a stored row unless the new
   row has a higher `fencing_token`, or the same token and an `observed_at`
   no older than the stored one.
4. Tombstone deletes under the same fencing rule, applied for partial and
   complete generations.
5. Only when `Complete` is true: delete this scope's rows for the cluster
   that the generation did not observe, bounded by `fencing_token <=` the
   generation token and `observed_at <` the prune watermark. A zero watermark
   falls back to `scope_generations.observed_at`; without that row the prune
   is skipped (`no_watermark`).

## Invariants

- A partial generation (forbidden or partial-list warning, or any quarantined
  fact, decided by the caller) never prunes.
- A stale retry never regresses a newer row, and an identical replay
  converges to the same rows.
- A late retry of an older complete generation cannot delete rows that a
  newer generation wrote: the superseded check skips it, and the watermark
  bounds the prune when no active generation is recorded.
- `scope_id` references `ingestion_scopes ON DELETE CASCADE`, so scope
  retirement removes the rows at phase 3.
- No column holds Secret or ConfigMap data values or object annotations.
  `metadata_summary` carries an explicit per-kind allowlist built by the
  reducer.

## Verification

```bash
GOTOOLCHAIN=go1.26.11 go -C go test -race -count=1 ./internal/storage/postgres/kubernetes
```

Live PostgreSQL proofs (scheduled group `kubernetes_objects`):

```bash
ESHU_KUBERNETES_LIVE_OBJECTS_STORE_PROOF_DSN='postgres://...' \
ESHU_KUBERNETES_LIVE_OBJECTS_STORE_PROOF_DISPOSABLE=1 \
  go -C go test -race -count=1 -run Live ./internal/storage/postgres/kubernetes
```

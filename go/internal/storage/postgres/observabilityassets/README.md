# Observability assets Postgres store

## Purpose

Persists current-state observability asset rows into
`observability_assets_current` (migration `474_observability_pagerduty_read_models.sql`)
for fleet search across dashboards, folders, datasources, alert/recording rules,
contact points, active alerts, scrape targets, log streams, traced services, and
service-graph edges.

## Ownership boundary

Owns transactional SQL persistence, deduplication, deterministic batch ordering,
generation-aware fencing, tombstones, and complete-generation pruning for
`observability_assets_current`. Decoding `observability.*` fact payloads and
building allowlisted rows belong to `internal/reducer/obscoverage/assets`.

## Exported surface

- `Store`, `NewStore` — transactional store over `db.ExecQueryer`
- `Store.ReplaceScopeGeneration` — single-transaction batched upsert, tombstone
  delete, and complete-generation stale-row prune
- `Store.ProbeScope`, `ScopeProbe` — bounded `EXISTS` probe on the `scope_id`
  index prefix plus the scope's active generation; backs the reducer
  zero-refresh gate
- `Asset`, `Deletion`, `GenerationWrite`, `WriteResult` — write/result contracts
- `ErrTransactionRequired` — sentinel returned when the DB handle cannot open a
  transaction
- `PruneStatus*`, `PruneFenceSource*` — closed outcome/fence labels

See `doc.go` for the full contract.

## Dependencies

Depends on `internal/storage/postgres/array` and `internal/storage/postgres/db`.
Must not import reducer, projector, or query packages.

## Telemetry

Emits no metrics directly; callers (`internal/reducer/obscoverage/assets`)
record `eshu_dp_observability_assets_rows_total{outcome}` and completion logs
from `WriteResult`.

## Gotchas / invariants

- Uses `pg_advisory_xact_lock(hashtextextended('observability_assets_current|' || $1, 0))`
  (never `md5()`) so concurrent writers for one scope serialize without deadlock.
- Upserts, tombstones, and prunes enforce generation-aware fencing: within one generation the higher `fencing_token` wins, then `observed_at`; across generations the later `observed_at` wins, then `fencing_token`, then `generation_id` (bytewise),
  so stale retries never regress newer state and a newer generation on
  its first lease outranks an older generation that retried.
- Only complete generations prune absent rows; partial generations stay additive.
- `scope_id` references `ingestion_scopes(scope_id) ON DELETE CASCADE`
  (retirement census phase 3).

- `ProbeScope` is the zero-refresh probe: one statement returning
  `EXISTS (SELECT 1 FROM observability_assets_current WHERE scope_id = $1)`
  and the scope's `ingestion_scopes.active_generation_id` (primary-key
  lookup). `Superseded` is set when a different generation is active, the
  same rule `ReplaceScopeGeneration` applies, so the reducer refuses a stale
  zero-refresh intent before it touches the graph. It reads outside a transaction and takes no lock; the reducer calls it
  while it holds the scope's reducer conflict lease, the only writer of this
  table. Live `EXPLAIN (ANALYZE, BUFFERS)` over 200 scopes shows an Index Only
  Scan on a `scope_id`-leading index (2-3 shared buffers). The `ingestion_scopes` arm is a
  primary-key equality lookup; on the 201-row plan fixture the planner may
  choose a Seq Scan over that few-page table, so the plan test logs that node
  rather than asserting it. A scope that owns
  most of the table may plan an early-exit sequential scan for `EXISTS`;
  that cost is bounded by the table size.
- Empty generations prune. A complete, non-first generation of an
  eligible collector (`git`, `grafana`, `prometheus_mimir`, `tempo`, `loki`)
  with zero `observability.*` facts enqueues a zero-refresh intent. When this
  table holds rows for the scope, the reducer writes an empty complete
  generation and `execPrune` removes them under the commit fence, or by
  watermark when no fence exists. Rows stay in three cases: the generation
  carries only `observability.source_instance` (the ruling), the
  generation is a delta, or the ingestion successor guard refused a fully
  empty snapshot that had no trusted-deletion attestation.

## Related docs

- [Postgres migrations](../migrations/README.md)
- [Observability asset projector](../../../reducer/observability/coverage/assets/README.md)

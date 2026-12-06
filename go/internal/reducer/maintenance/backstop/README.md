# Sharded Relationship Maintenance Backstop

## Purpose

Runs the stateless, lease-sharded drift backstop that complements Option 2A
event-driven incremental relationship fan-in (#11942 Stage 2B):

- Catches missed relationship-partition phases (`missing_phase`), deferred reopen
  debt (`reopen_owed`), stale non-ArgoCD catalog memos (`memo_stale`), and
  unindexed or locally stale ArgoCD-bearing partitions (`argocd_stale`,
  comparing `PhaseCommittedAt` against that partition's own `scope_generations`
  and `argocd_manifest_scope_index` freshness timestamps rather than a
  corpus-wide watermark).
- Independently re-checks cross-scope correlation domains per shard window using
  changed-evidence gating and freshness bounds so missed producer activations or
  retractions converge without running corpus-wide ingester drain sweeps.

## Ownership boundary

Owns shard lease coordination, in-memory keyset cursor progression, and pure
drift classification. Does not own SQL queries, transaction lock ordering, or
backfill/targeted fan-in execution (`storage/postgres` and `backfill/targeted`).

## Exported surface

- `Runner`, `Config` — bounded sharded runner and configuration defaults (`ShardCount=16`, `WindowLimit=64`, `PollInterval=1m`, `Workers=2`, `LeaseTTL=2m`)
- `Store`, `LeaseStore` — storage and lease coordination ports
- `Partition`, `DriftCandidate`, `CorpusState`, `WindowSnapshot`, `RepairResult` — typed domain shapes
- `DetectPartitionDrift`, `LeaseDomain`, `ErrLeaseLost` — deterministic drift classifier, `"relationship_maintenance_backstop"` lease domain, and lease-loss sentinel error

See `doc.go` for package invariants and guarantees.

## Dependencies

- `internal/telemetry` — backstop drift, shard duration, and incremental trigger metrics
- `go.opentelemetry.io/otel/trace` — optional shard/sweep spans

## Telemetry

- `eshu_dp_relationship_incremental_trigger_duration_seconds{trigger_kind="backstop", outcome="success|skipped|error"}`
- `eshu_dp_relationship_backstop_drift_total{reason="missing_phase|reopen_owed|memo_stale|argocd_stale|correlation_changed"}`
- `eshu_dp_relationship_backstop_shard_duration_seconds{outcome="success|contended|lease_lost|error"}`

## Gotchas / invariants

- Never hold a partition lease across `PollInterval` sleep or idle state: claim
  before loading the shard window, cancel the shard work context immediately if
  heartbeat renewal errors or returns `false` (logging `WARN`
  `relationship_backstop.lease_lost`, recording `outcome="lease_lost"`, and
  returning `ErrLeaseLost`), and release via `context.WithoutCancel` in `defer`
  after joining the heartbeat goroutine.
- Keep `LeaseDomain` registered in `internal/reducer/retirement/plan.go`.
- Never invoke targeted backfill when zero relationship drift conditions hold
  for the shard window.
- Advance a shard's in-memory `scope_id` cursor only when its tick succeeds,
  wrapping to `""` when fewer than `WindowLimit` rows are returned.

## Related docs

- `go/internal/storage/postgres/backfill/targeted/README.md`
- `docs/internal/observability/telemetry-coverage-reducer-domains.md`

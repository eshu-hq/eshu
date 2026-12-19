# Collector Evidence Summary Maintainer

## Purpose

Keeps the collector-readiness evidence summary read model reconciled with
the current active fact set via a lease-guarded periodic reconcile (#3466):
an incremental dirty-scope refresh every cadence and the atomic full resweep
on cold startup (when no full watermark exists yet) and every 30 minutes as the
backstop (#12925). Moved here from the
flat `maintenance` package under #7648.

## Ownership boundary

Owns the reconcile loop, full-vs-incremental mode selection, the
single-owner lease discipline with its renewal heartbeat, and the
freshness-guard skip. Does not own the summary table or its resweep SQL
(`storage/postgres`), the collector promotion verdict that reads the
summary, or the `Service` side-runner startup loop in the reducer root.

## Exported surface

- `Maintainer` — the periodic reconcile loop
- `Rebuilder` — full-reconcile port
  (`RebuildAllCollectorEvidence`)
- `ChangedRefresher` — incremental-reconcile port
  (`RefreshChangedCollectorEvidence`)
- `FullFreshnessLookup` — last full resweep watermark, which schedules the
  full backstop
- `LeaseManager` — single-owner lease seam
- `FreshnessLookup` — last-materialized watermark guard
- `MaintenanceGate` — optional shared maintenance admission gate
  (`maintgate.Gate`); nil means ungated (#12922)
- `LoopCollectorEvidenceSummary` — the maintenance-gate loop label
- `Domain` — the lease partition name

See `doc.go` for the full contract.

## Dependencies

Standard library only (`context`, `fmt`, `log/slog`, `time`).

Never `internal/reducer`.

## Telemetry

None of its own metrics or spans; it inherits the caller's span. When a
`Gate` is wired, the shared maintgate counts pauses for this loop on
`eshu_dp_reducer_maintenance_gate_pauses_total{loop="collector_evidence_summary",reason}`;
a paused cycle is a clean skip (no lease claim, no error log, no failure
backoff). Each
committed reconcile logs `collector evidence summary resweep committed` with
`mode` (`full` or `incremental`) and `duration_ms` (Info for full, Debug for
incremental, which also carries `since`), and a failure logs at Error. Lease
renewal trouble logs at Warn with `lease_owner`, `lease_ttl_ms`,
`renewal_deadline`, and `error`: a failed renewal that will be retried, a
lease held by another owner (the reconcile is cancelled), and renewals that
failed past their deadline (the reconcile is cancelled). Reconcile duration
by mode is the operator's signal for reconcile cost against live fact
volume.

## Gotchas / invariants

- The maintainer MUST always release its claimed lease (the `defer` in
  `RunOnce`), even on a rebuild error, so a crashed instance never
  blocks takeover beyond the lease TTL. Lease claims and releases each run
  on a context that survives shutdown cancellation, bounded at 10s, so a
  stalled database can delay shutdown by up to 20s (10s claim + 10s
  release; #12560). `ReleasePartitionLease` begins its transaction on the
  release context, so its `COMMIT` is bounded too. Every claim error is
  followed by an owner-scoped release, because a claim can commit before it
  errors; the release WARN carries `release_trigger` (`claim_error` with
  `claim_error`, or `cycle_exit`).
- The full resweep cannot miss a change class; the incremental refresh can
  (a fact written with no work-item or generation timestamp movement, a
  generation payload change such as `stream_dropped`, or a writer
  transaction that commits more than the 2m lookback after it stamped
  `updated_at`). The 30m full backstop bounds that lag. Incremental runs only
  when a refresher, both watermark lookups, a `materialized_at` watermark,
  and a full watermark younger than `FullResweepInterval` all exist;
  otherwise the cycle is a full resweep.
- The heartbeat renews every `LeaseTTL/3`. Never release the lease on a
  renewal error: that hands it to another replica mid-statement. Stop the
  heartbeat and wait for it to exit before the release.
- The default 60s cadence and the 30m full backstop are far smaller than the
  24h collector promotion stale verdict, so the materialization lag can never
  flip it.
- The maintenance gate is acquired before the partition lease and released
  when the cycle ends (never deferred across ticks in `Run`), so a paused
  pass never claims the lease and never looks like lease contention.

## Related docs

- the collector readiness evidence summary design
- `docs/internal/observability/telemetry-coverage.md`

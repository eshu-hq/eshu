# reducer/advisory/rollup

Reducer side runner (`Maintainer`) that maintains the precomputed
`advisory_catalog_rollup` read model (#11492).

## Ownership

- Acquires the cluster-wide `IntentStore` single-owner partition lease
  (`Domain = "advisory_catalog_rollup"`, partition 0 of 1) with a per-process
  `hostname:pid` `LeaseOwner`, releasing the lease via `defer` at the end of
  every claimed tick. Lease claims and releases each run on a context that
  survives shutdown cancellation, bounded at 10s, so a stalled database can
  delay shutdown by up to 20s (10s claim + 10s release; #12560); renewals
  keep their shorter per-call bound (min(TTL, 5s)), no renewal starts once
  the heartbeat is told to stop, and the heartbeat stops before the
  release. A renewal error that lands after stop is logged once at INFO
  (`dropped late partition lease renewal error after heartbeat stop`,
  #12606) and otherwise dropped, because no
  error class proves the lease was lost and the release follows; a refusal
  is always reported, even after stop, with the lost-lease WARN.
  `ReleasePartitionLease` begins its transaction on the release context,
  so its `COMMIT` is bounded too. Every claim error is followed by
  an owner-scoped release, because a claim can commit before it errors; the
  release WARN carries `release_trigger` (`claim_error` with `claim_error`,
  or `cycle_exit`).
- Runs initial backfill and periodic 6-hour full-resweep backstops via
  `pgrollup.Store.RunFullSweep`, and drains `advisory_catalog_dirty_scopes`
  incrementally via `pgrollup.Store.DrainDirtyScopes`. Incremental capture
  assumes per-generation immutability for vulnerability-intelligence producers
  (zero trigger on `fact_records`); any same-generation in-place payload
  overwrite without a generation rotation is bounded by the 6-hour full
  resweep.
- Controlled by `ESHU_ADVISORY_CATALOG_ROLLUP_MAINTAINER_ENABLED` (default
  `true`).
- Logs transient errors and retries with bounded exponential backoff; never
  returns loop errors to `reducer.Service.Run`.

## Telemetry

Emits span `reducer.advisory_catalog_rollup` (`phase=backfill|dirty_drain|full_sweep`)
and metrics:

- `eshu_dp_advisory_catalog_rollup_runs_total{phase,outcome}`
- `eshu_dp_advisory_catalog_rollup_duration_seconds{phase}`
- `eshu_dp_advisory_catalog_rollup_keys_recomputed_total{phase}`
- `eshu_dp_advisory_catalog_rollup_dirty_rows_drained_total`
- `eshu_dp_advisory_catalog_rollup_dirty_queue_depth`
- `eshu_dp_advisory_catalog_rollup_backfill_complete`

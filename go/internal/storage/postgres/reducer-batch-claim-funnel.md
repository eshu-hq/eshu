# Reducer batch-claim funnel telemetry (#10565 box 6, #12919)

This companion note keeps the package README focused while preserving the
funnel design, evidence, and operator contract for the batch-claim admission
telemetry future claim changes must respect.

The service layer (`runBatchConcurrent` in `go/internal/reducer/service_batch.go`)
records the admitted batch size (`eshu_dp_reducer_batch_claim_size`) once per
`ClaimBatch` with `queue="reducer"`, including the early-return conflict
path. The storage claim records no size histogram: production wires the same
`*Instruments` into both layers (`go/cmd/reducer/main_helpers.go` and
`go/cmd/reducer/main.go`), so a second recording in the storage claim would
double-count every production claim — `TestClaimBatchDoesNotRecordBatchClaimSize`
pins the storage silence and `TestServiceBatchClaimRecordsSingleBatchClaimSize`
pins the single service emission.

## Asynchronous periodic sampling

`ClaimBatch` never runs the funnel census query
synchronously — even when `ESHU_REDUCER_BATCH_CLAIM_FUNNEL_ENABLED=true` — so
`QueueClaimDuration` never includes funnel query latency and the hot claim path
executes only `claimReducerWorkBatchQuery`.

When `ESHU_REDUCER_BATCH_CLAIM_FUNNEL_ENABLED=true` (default `false`),
`cmd/reducer` registers one additional periodic `snapshot.Source`
(`gauge="reducer_batch_claim_funnel"`) on the existing Postgres gauge
`snapshot.Refresher` (`ESHU_POSTGRES_GAUGE_REFRESH_INTERVAL`, default `5m`;
`ESHU_POSTGRES_GAUGE_REFRESH_TIMEOUT`, default `30s`). Each background tick
calls `ReducerQueue.SampleClaimBatchFunnel(ctx)`, which executes the read-only
counts query (`reducerClaimBatchFunnelQuery`,
`reducer_queue_batch_claim_funnel.go`) using the lane's domain filter, lease
owner, clock, and lease duration, and records:

- `eshu_dp_reducer_batch_claim_candidates` (histogram, `batch-claim-funnel-count` buckets)
- `eshu_dp_reducer_batch_claim_representatives` (histogram, `batch-claim-funnel-count` buckets)
- `eshu_dp_reducer_batch_claim_drops_total` (counter, closed `reason`:
  emitted `not_ready`, `not_representative`, `live_lease_fence`; retained
  in the closed set but not emitted: `projector_drain`, `semantic_cap`)

Within a single read-only query snapshot, the counts reconcile exactly:
`candidates == representatives + sum(stage_drops)`. The `over_limit` and
`lock_lost` constants remain in the closed telemetry vocabulary for
compatibility, and are not emitted once sampled asynchronously out-of-band
without a batch limit or admitted count. Refresh health, latency, and staleness
report on `eshu_dp_gauge_snapshot_refreshes_total`,
`eshu_dp_gauge_snapshot_refresh_duration_seconds`, and
`eshu_dp_gauge_snapshot_age_seconds` under `gauge="reducer_batch_claim_funnel"`.

## Shared candidate chain and read-only contract

The counts derive from the same Go sources as the shipped claim: the funnel
composes `reducerClaimReadinessCTEs()`, `reducerClaimActiveReducerWorkCTE()`,
`reducerClaimStaleGateCTEs()`, and `reducerClaimBatchCandidateChainCTEs()`
verbatim, so a future gate edit lands in both or the substring guards fail.
`TestClaimBatchFunnelQueryIsReadOnly`
pins the no-mutation contract (no `UPDATE`, `DELETE`, `INSERT`, or row locks).
The live-lease fence derives in Go as `max(pre_fence - representatives, 0)`
because the candidate CTE's only additional filter is the live-lease fence. The
shared chain keeps the claim's `$1..$4` numbering, so the funnel's final SELECT
carries a tautological `$3`/`$4` WHERE clause: Postgres rejects parameters
whose type it cannot infer (42P18) and an unreferenced placeholder has no type.

## Invariant coverage

- `TestClaimBatchNeverRunsFunnelQuery` proves `ClaimBatch` executes exactly 1
  query (`claimReducerWorkBatchQuery`) and 0 funnel queries even when
  `FunnelTelemetryEnabled=true` and all funnel instruments are wired.
- `TestSampleClaimBatchFunnelRecordsStageTelemetry`,
  `TestSampleClaimBatchFunnelOmitsZeroDropsAndHandlesNilInstruments`, and
  `TestSampleClaimBatchFunnelErrorPaths` pin single-statement reconciliation,
  three-reason emission, zero-drop omission, nil-instrument safety, and error
  wrapping hermetically.
- `TestClaimBatchFunnelQueryReusesShippedChain` and
  `TestClaimBatchFunnelQueryIsReadOnly` keep the single-source and no-mutation
  invariants intact.
- `TestClaimBatchFunnelReconcilesLive` proves exact single-statement
  reconciliation on live PostgreSQL 18 against the seeded gate-precompute
  fixture (`candidates=22`, `representatives=20`, `not_ready=1`,
  `not_representative=1`, `live_lease_fence=0`; `20 + 2 == 22`), confirms
  `ClaimBatch` still admits all 20 representatives without emitting funnel
  telemetry, and proves live-lease fencing (`candidates=2`,
  `representatives=0`, `not_ready=1`, `live_lease_fence=1`) after claim.
- `go/cmd/reducer/batch_claim_funnel_config_test.go` proves the `snapshot.Refresher`
  registers `reducer_batch_claim_funnel` if and only if
  `ESHU_REDUCER_BATCH_CLAIM_FUNNEL_ENABLED=true` and runs
  `SampleClaimBatchFunnel` asynchronously.

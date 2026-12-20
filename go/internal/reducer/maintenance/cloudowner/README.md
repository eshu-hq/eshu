# Cloud Owner Origin Backfill Runner

## Purpose

Runs the #12444 origin-inputs materializer (and its wired #12976
allowlisted-attributes backfill companion) on the reducer maintenance lane so
`count_cloud_resources` and origin-filtered list reads can leave the legacy
fact-backed origin path once `cloud_resource_origin_inputs:v1` is recorded.

## Ownership boundary

Owns only the runner lifetime (start, clean stop on context cancel). Does
not own the origin-inputs SQL, keyset paging, or marker (the storage
`CloudResourceOriginMaterializer`), the row-builder stamps
(`reducer/payloadcore.StampOwnerLiveness`), or the `Service` side-runner
startup loop in the reducer root.

## Exported surface

- `OriginBackfillRunner` — runs the origin-inputs materializer until the
  context ends; the first successful pass records the marker and later
  marker-present passes repeat repair (re-run active pass and prune inactive
  generations) on the implementation's interval. Returns nil on context
  cancel.
- `OriginBackfiller` — storage port (`MaterializeCloudResourceOrigins`); the
  implementation retries failed attempts itself with a doubling backoff.

See `doc.go` for the full contract.

## Dependencies

- `internal/clock` — injectable clock for duration logging
- `internal/telemetry` — log phase attribute

Never `internal/reducer`.

## Telemetry

- Logs: runner start/finish (`cloud_resource_origin.materialize.runner`);
  attempt failures, completion, and post-marker repair are logged by the
  storage materializer (`cloud_resource_origin.materialize.failed`,
  `cloud_resource_origin.materialize`,
  `cloud_resource_origin.materialize.post_marker_repair`). No metric; this
  runner has no counter pattern.

## Gotchas / invariants

- The marker is written only after a full pass; a crash mid-pass leaves no
  marker and the next run resumes idempotently.
- Origin reflects inputs as of the last completed pass; see the storage
  package for the repair-window freshness bound.

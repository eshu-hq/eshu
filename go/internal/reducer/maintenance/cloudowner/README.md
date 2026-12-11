# Cloud Owner Stamp And Origin Backfill Runners

## Purpose

Records the #12438 stamp backfill marker so `count_cloud_resources` can
leave the legacy owner-to-`fact_records` join: existing
`graph_node_owner.winning_row` documents gain the winning fact's
`scope_id`, `generation_id`, `source_is_tombstone`, and
`source_payload_appsync_key` stamps from a fact primary-key join, then the
marker gates the stamped summary query in the query package.

## Ownership boundary

Owns only the runner lifetime (start, clean stop on context cancel). Does
not own the stamp SQL, the keyset paging, or the marker (the storage
`CloudResourceStampBackfiller`), the row-builder stamps
(`reducer/payloadcore.StampOwnerLiveness`), or the `Service` side-runner
startup loop in the reducer root.

## Exported surface

- `StampBackfillRunner` — runs the backfill until the context ends; the
  first successful pass records the marker and later marker-present passes
  repeat on the repair interval, stamping post-marker unstamped rows.
  Returns nil on context cancel.
- `StampBackfiller` — storage port (`BackfillCloudResourceStamps`); the
  implementation retries failed attempts itself with a doubling backoff
- `OriginBackfillRunner` / `OriginBackfiller` — the #12444 companion:
  runs the origin-inputs materializer until the context ends, records its
  marker on the first successful pass, then repeats repair passes
  (re-run active pass and prune inactive generations) on its interval.
  Origin reflects inputs as of the last completed pass; see the storage
  package for the repair-window freshness bound. Logs
  `cloud_resource_origin.materialize.runner` at start.

See `doc.go` for the full contract.

## Dependencies

- `internal/telemetry` — log phase attribute

Never `internal/reducer`.

## Telemetry

- Logs: runner start/finish (`cloud_resource_owner.stamp_backfill.runner`);
  attempt failures, completion, and post-marker repair with `rows_stamped`
  are logged by the storage backfiller
  (`cloud_resource_owner.stamp_backfill.failed`,
  `cloud_resource_owner.stamp_backfill`,
  `cloud_resource_owner.stamp_backfill.post_marker_repair`). No metric; this
  runner has no counter pattern.

## Gotchas / invariants

- The marker is written only after a full keyset pass; a crash mid-pass
  leaves no marker and the next run resumes idempotently.
- Rows whose winning fact is gone stay unstamped and uncounted, matching
  the legacy fact join.

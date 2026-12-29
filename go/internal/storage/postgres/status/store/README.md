# storage/postgres/status/store

Package `store` is the operator status read surface of the Postgres
storage layer: `StatusStore`, `LiveActivityStore`, and
`StatusSummaryReader`, plus every statement they issue. The parent
`postgres` package keeps compatibility aliases for existing callers
(`aliases_status_store.go`) and binds the leaf's exported SQL fragments
for its live proofs (`aliases_status_store_test.go`).

## Ownership boundary

This package owns the status snapshot composition in `store.go`,
`read_telemetry.go`, and `queries.go`; the active-work summary
statement and its section decoder in `active_work_summary.go` and the
blockage fragment in `blockage.go`; the AWS scan status, collector
evidence, collector generation dead-letter, producer activity,
registry, selection-count, and stuck-partial sections in their
same-named files; the workflow coordinator snapshot and its
backpressure, source-pacing, and terminal-failure sections in
`workflow_status.go`, `workflow_backpressure_status.go`,
`source_backpressure_reader.go`, `source_pacing_status.go`, and
`workflow_terminal_failure_status.go`; the live-activity page in
`operations.go`; the generation lifecycle drilldown in
`generation_lifecycle.go` and `generation_lifecycle_sql.go`; and the
changed-since deltas (repository and service scope, link-ledger read
included) in the `changed_since*.go` and `service_changed_since*.go`
files. It is a leaf package with no upward or parent-package imports,
proven by `layering_port_test.go`.

## Read contract

- Every reader is read-only and bounded: aggregate sections scan
  indexed work, scope, and generation tables, the lifecycle drilldown
  pages one ordered slice before joining its rollups, and the
  live-activity read is capped by `LiveActivityMaxLimit`.
- Status readers include pending shared-projection intents and
  lease-only active shared-projection lanes in domain backlog
  aggregates, because those rows gate whether reducer-owned graph
  edges are ready for query truth.
- Reducer rows on inactive generations are excluded from live
  readiness through the shared active fact-work-item filter in
  `internal/pgshared`, while durable audit rows stay countable.
- Changed-since resolution failures are explicit, never confident
  emptiness: unknown scopes, unresolved since references, missing
  active generations, and non-comparable delta baselines each return
  their own verdict instead of a zero delta.
- The stored-summary reader serves a stored row only when every
  fence passes; any miss falls back to the live statement, so the
  wire contract never depends on the summary writer being on.
- SQL fragments shared with the root package (the active
  fact-work-item CTE family, the active collector scopes CTE, the
  retention hash) live in `internal/pgshared`; fragments only the
  root live tests still compose are exported from this package and
  bound in `aliases_status_store_test.go`, never copied.

## Telemetry

`StatusStore` records `eshu_dp_status_snapshot_read_duration_seconds`
per labeled read when built with `NewInstrumentedStatusStore` (or with
`Instruments` set), plus the active-work summary mode span attributes.
`LiveActivityStore` records its read outcome the same way. Recording
is nil-safe: an uninstrumented store issues identical statements.

## Split-DB coordinator status

When `ESHU_WORKFLOW_CLAIM_PLANE_URL` is configured (wired automatically by
`NewInstrumentedStatusStore` / `NewInstrumentedStatusStoreFromEnv` or attached
via `StatusStore.WithClaimPlaneClient` / `ReadCoordinatorSummaryEntriesWithClient`),
workflow-owned coordinator sections come from eshu-workflow's
`CoordinatorStatusSnapshot` and only core-owned rows (generation dead letters,
terminal-failure acknowledgements, source pacing, registry warning counts) are
read from Postgres. The stored `coordinator_snapshot` encoding is unchanged so
`CoordinatorSummarySourceSHA256` does not move; leaving the client nil keeps
the single-DB core read verbatim.


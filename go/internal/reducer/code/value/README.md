# internal/reducer/code/value

## Purpose

Solves the cross-repo value-flow fixpoint that produces the
`reducer/code-interproc-fixpoint` `TAINT_FLOWS_TO` evidence source: a
distinct, generation-independent evidence stream kept separate from the
direct `code_interproc_evidence` rows `taint` materializes per
generation.

`FixpointEvidenceLoader` composes durable function summaries, param
sources, the `FunctionID`->graph-uid map, and graph-backed cloud sink
targets into an `interproc.Program`, solves it (optionally through a durable
component store so a restart or second replica reuses unchanged weak
components), and resolves finding endpoints through the graph-uid map.
`FixpointEvidenceProjector` then retracts and rewrites the full
fixpoint-owned evidence source, using a separate uid namespace
(`taint.ExtractInterprocFixpointEvidenceRows`) so a fixpoint-solved
edge can never collide with a direct-fact edge in the graph writer's
`MERGE`.

## Ownership boundary

**Owns:** the value-flow fixpoint solver and its snapshot/durable-restart
path (`FixpointCache`, `SolveSnapshotIncrementalDurable`),
Program assembly from active CALLS/summaries/sources
(`BuildProgram`, `ProgramAssemblyRunner`), the
evidence-loading/projection pair (`FixpointEvidenceLoader`/
`FixpointEvidenceProjector`), and the graph-backed cloud sink target
loader (`GraphCloudSinkTargetLoader`).

**Does not own:** the generation-scoped stale-evidence sweep in the child
package `cleanup/` (`code/value/cleanup/runner.go`). It only reaches
`taint`'s writer/ledger surface and does not import this package.

**Owns but does not use:** `BackfillStateMarker` (`backfill_state_marker.go`),
moved here from the reducer root. Its only caller is the root's
`projected_source_edge_backfill` family, which names `value.BackfillStateMarker`
directly (value-flow lane retired the `compat_projection.go` stanza).
Also does not own `InterprocEvidenceHandler` or the
direct (non-fixpoint) `code_interproc_evidence`/`code_taint_evidence`
handlers, ports, or ledgers — those are `taint`.

## Exported surface

| symbol | what it is |
|---|---|
| `FixpointEvidenceLoader` / `FixpointEvidenceProjector` | compose durable summaries/sources/graph-ids/cloud-sinks into a solved Program, then retract+rewrite the fixpoint evidence source |
| `FixpointProjectionResult` | the projector's outcome (finding/graph-row/unresolved-endpoint counts); `code/function/summary`'s `MaterializationHandler` names it through its own `ValueFlowFixpointProjector` interface |
| `FunctionSummarySnapshotLoader` / `FunctionSourceSnapshotLoader` / `FunctionGraphIDSnapshotLoader` / `FunctionCloudSinkTargetLoader` | the loader's four input ports |
| `FixpointCache` / `NewFixpointCache` / `FixpointCacheStats` | the in-process weak-component cache and its stats |
| `FixpointComponentStore` | the durable component-cache store port (Postgres-backed in production) |
| `SolveProgramIncremental` / `SolveProgramIncrementalDurable` / `SolveSnapshotIncrementalDurable` | the three solve entry points (in-memory only, in-memory+durable store, and durable-snapshot-partitioned) |
| `BuildProgram` / `ProgramInput` / `CallEdge` / `ProgramAssemblyStats` | pure Program assembly from active CALLS + persisted summaries |
| `ProgramInputLoader` / `ProgramAssemblyRunner` / `ProgramAssemblyRunnerConfig` / `ProgramAssemblyResult` | a bounded batch-loader runner over `BuildProgram`, not yet wired into `cmd/reducer`'s production path |
| `GraphCloudSinkTargetLoader` / `CloudSinkWorkloadRowsCypher` / `CloudSinkTargetsByPairCypher` / `CloudSinkTarget` | the graph-backed cloud sink target loader and its two pinned statements: raw (function, action, workload) rows, a Go-side single-workload check, then an `UNWIND $pairs` single-hop chain to the reachable cloud resources that also returns each function's current workloads, so a pair whose `RUNS_IN` changed between the two reads is dropped. The backend-conformance corpus asserts on both statements by equality. The loader logs `value-flow cloud sink targets loaded` with the multi-workload, unresolved and revalidation pair drop counts |
| `GraphQueryRunner` | locally-declared port (see Dependencies) |

The reducer root wires `FixpointEvidenceProjector` (through the root spelling
`ValueFlowFixpointEvidenceProjector`) in `cmd/reducer/value_flow_wiring.go`
(`newValueFlowFixpointProjector`), and `code/function/summary`'s
`MaterializationHandler` (`code/function/summary/handler.go`) calls it
through that package's own `ValueFlowFixpointProjector` interface after
summaries, sources, and graph ids are durably persisted, so graph projection
cannot race ahead of that write. `internal/storage/postgres/code/valueflow/program_loader.go`
and `internal/storage/postgres/code/valueflow/interproc_evidence_loader.go` construct the concrete durable
loaders/component store this package's types compose.

## Dependencies

`github.com/eshu-hq/eshu-sdk/parsercontract/analysis/interproc` (`Program`/`Result`/`Source`/`Sink`/`Port`, the
fixpoint solver itself), `github.com/eshu-hq/eshu-sdk/parsercontract/analysis/summary` (`FunctionID`/`Effects`),
`github.com/eshu-hq/eshu-sdk/parsercontract/analysis/valueflow` (`BuildProgram`, used by the durable-snapshot
solve path — note this is a *different* package also named `valueflow`;
Go's own-package name is never an identifier inside itself, so importing it
here is unambiguous), `internal/correlation/exposure` (`SinkSpec`/`MatchSink` for cloud
sink target matching), `internal/cpubudget`, `internal/reducer/code/taint`
(the direct evidence writer/ledger/uid-namespace surface the projector
writes through), and `internal/reducer/facts/payload` (`AnyToString`). No
dependency on the reducer root, and none of the root's other family
subpackages.

One root-owned interface this package's cloud sink loader needs
(`GraphQueryRunner`, the graph read port) is **locally redeclared** in
`graph_ports.go` rather than imported: it is shared by several other
families still in the reducer root, so it is not this package's to own, and
importing the root to reach it would violate the "a family never imports the
reducer root" rule. Go interfaces are satisfied structurally, so the same
concrete implementation `cmd/reducer` wires into root's other families also
satisfies this local declaration with no logic duplicated — see
`code/taint/graph_ports.go` for the identical precedent.

## Telemetry

No dedicated metric instrument. `FixpointEvidenceLoader.LoadCodeInterprocEvidence`
emits one structured log, `"value-flow fixpoint evidence loaded"`, with
`scope_id`, `generation_id`, `summary_count`, `source_count`,
`cloud_sink_count`, `finding_count`, `overflow_count`,
`fixpoint_component_count`, `fixpoint_assembled_components`,
`fixpoint_recomputed_components`, `fixpoint_reused_components`,
`fixpoint_durable_reused_components`, and `unresolved_endpoint_count`.
`ProgramAssemblyRunner.ProcessOnce` emits `"value-flow program
assembly completed"` with `input_count`, `summary_count`,
`call_edge_count`, `program_edge_count`, `source_count`, `sink_count`,
`skipped_missing_identity`, `skipped_missing_summary`,
`skipped_unconfirmed_call_flow`, and `duration_seconds`. Both are logged
only when a `Logger` is wired and (for the assembly runner) only when at
least one input was processed. The projector's graph write/retract calls go
through `taint`'s writer (`internal/storage/cypher.CodeInterprocEvidenceWriter`,
wired by `cmd/reducer`'s `canonical_graph_writers.go`), which dispatches
through the shared `InstrumentedExecutor` every canonical/reducer-owned
Neo4j writer uses (`observed_service_wiring.go`). That records
`eshu_dp_neo4j_query_duration_seconds` (histogram, `operation=write` for
`Execute` or `write_group` for `ExecuteGroup`), `eshu_dp_neo4j_batch_size`
and `eshu_dp_neo4j_batches_executed_total` per UNWIND batch, and a
`neo4j.execute`/`neo4j.execute_group` span — not
`eshu_dp_postgres_query_duration_seconds`, which is a Postgres-only
histogram (`internal/telemetry/instruments.go:3930-3937`) unrelated to
graph writes. Verified against `go/internal/telemetry/instruments.go` (no
`value_flow`/`fixpoint`/`cloud_sink`-named instrument exists there).

## Gotchas / invariants

- **`GraphQueryRunner` is intentionally re-declared here, not imported.**
  Do not "fix" this by importing the reducer root — see Dependencies above.
- **The fixpoint uid namespace must stay separate from the direct
  `code_interproc_evidence` namespace.** `FixpointEvidenceProjector`
  calls `taint.ExtractInterprocFixpointEvidenceRows`, not
  `ExtractInterprocEvidenceRows`; unifying them would let a
  fixpoint-solved edge collide with (and silently overwrite) a direct-fact
  edge in the graph writer's `MERGE`.
- **The projector retracts the whole fixpoint evidence source, not a scoped
  slice.** The solve reads global durable summary/source state, so
  `ProjectValueFlowFixpointEvidence` retracts by evidence source (or, when a
  `Ledger` is wired, by the ledger's enumerated source uids) rather than a
  triggering scope's last-stamped rows — see the doc comment on
  `ProjectValueFlowFixpointEvidence`. This method name keeps its
  `ValueFlow` infix on purpose: `code/function/summary`'s
  `ValueFlowFixpointProjector` interface requires it verbatim, so renaming it
  here would break that structural-typing contract.
- **The ledger record must happen before the graph write**, when a `Ledger`
  is wired, mirroring `taint`'s own invariant.
- **`ProgramAssemblyRunner` is not production-wired.** It exists as
  a bounded batch-loader driver over `BuildProgram` but nothing in
  `cmd/reducer` constructs one yet; do not assume it runs in production
  without checking the wiring first.
- **`LoadValueFlowFixpointComponents`/`StoreValueFlowFixpointComponents`
  (on `FixpointComponentStore`) also keep their `ValueFlow` infix on
  purpose**, matching `valueflow.ValueFlowFixpointComponentStore`'s
  method names in `go/internal/storage/postgres/code/valueflow` (an
  external, structurally-satisfying implementer this package does not
  own).

## Related docs

- `go/internal/reducer/README.md` — the root package and its subpackage inventory
- `go/internal/reducer/code/taint/README.md` — the direct (non-fixpoint) sibling this package writes through
- `docs/internal/observability/telemetry-coverage.md` — the coverage rows for `code_interproc_evidence`

**Package-clause rename addendum (same):** the package clause
changed from `valueflow` to `value`, and every exported `ValueFlow*`
identifier dropped that prefix (for example `ValueFlowFixpointCache` ->
`FixpointCache`, `BuildValueFlowProgram` -> `BuildProgram`), except the two
noted under Gotchas above that keep it to satisfy an external structural
contract (`code/function/summary`'s `ValueFlowFixpointProjector` interface
and `valueflow.ValueFlowFixpointComponentStore`'s method names in
`go/internal/storage/postgres/code/valueflow`). The reducer
root keeps every one of the prior `ValueFlow*` spellings through the
value-flow stanza of `compat_projection.go`, so no root caller needed a
source change; the two direct importers (`code/function/summary` and
`compat_projection.go` itself) were updated to the new names and dropped
their now-needless `valueflow` import alias. Wire strings, domains, entity
keys, evidence sources, and telemetry names are unchanged. Measured from
`go/`, with `GOROOT` unset: `go build ./...`, `go vet ./internal/reducer/...
./cmd/reducer/... ./internal/storage/...`, and `go test ./internal/reducer/...
./cmd/reducer/... ./internal/storage/cypher/... ./internal/replay/...
-count=1` all exited 0 on this branch. `git diff --check` exited 0.

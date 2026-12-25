# Go reachability derived-target planner adapter

## Purpose

`reachability` registers `scope.CollectorScannerWorker` with
`derivedplanner.Registry` and wires core's retained pure Go reachability
planner (`internal/coordinator/reachability`) to core PostgreSQL repository
reads (`internal/storage/postgres/gomodules`) and the `workflow.v1` claim
plane.

## Ownership boundary

This package owns:

- Filtering `scanner_worker` collector instances down to Go reachability
  component activations (`component_id == "eshu.scanner.go-reachability"`)
  with `derive_from_go_modules.enabled == true`, skipping static and other
  scanner component instances cleanly.
- Validating host scope metadata (`host.source_system == "scanner_worker"`,
  `host.scope.kind == "scanner_worker"`) and `derive_from_go_modules.scan_interval`
  alignment with the planner reconcile cadence.
- Computing the staggered per-instance rotation bucket and plan key
  (`go-modules-<mode>-<windowStartUTC>`) and reading one bounded rotation page
  (`PageSize == 256`) from `GoModuleRepositoryReader` with a blank `RunID` so
  core Postgres never queries `workflow_runs` (`eshu-workflow` ADR-0001).
- Planning runs and work items through `internal/coordinator/reachability.Plan`
  and emitting operator telemetry (derived-scope counts, skip counts, and the
  `go_rotation_exceeds_half_retention_cutoff` warning).

It does not own pure target derivation (`internal/coordinator/reachability`),
SQL queries (`internal/storage/postgres/gomodules`), workflow claim/lease
tables (`eshu-workflow`), or commit-skew stale-evidence fencing (owned by the
core ingest/projection lifecycle in `cmd/ingester` and `cmd/projector`).

## Exported surface

- `GoModuleRepositoryReader`: narrow core Postgres reader port satisfied by
  `gomodules.Store`.
- `Planner`: implements `derivedplanner.FamilyPlanner` for
  `scope.CollectorScannerWorker`.

## Dependencies

- `internal/collector/scannercomponent` for canonical Go reachability IDs,
  constants, and repository page types.
- `internal/coordinator/component/activation` for component activation config
  decoding.
- `internal/coordinator/reachability` for `DerivationFromConfig`, `Plan`,
  `RequestTriggerKind`, and closed skip reasons.
- `internal/coordinator/schedule` for phase offsets, plan keys, rotation
  buckets, and rotation-freshness checks.
- `internal/derivedplanner` for `FamilyPlanner`, `PlanInput`, `PlannedRun`,
  and `AdmissionOutcome`.
- `internal/scope`, `internal/telemetry`, and `internal/workflow`.

## Telemetry

- Increments `eshu_dp_workflow_coordinator_activation_derived_scopes_planned_total`
  with `collector_kind="scanner_worker"`, `collector_instance_id`, and
  `ecosystem="go"` (never a repository ID or URL).
- Emits one structured INFO log per planned page with candidate counts,
  `evidence_only_repositories`, slot metadata, planned/enqueued counts, and
  closed `skipped_<reason>` counts (never repository IDs or URLs).
- Emits one structured ERROR log on mislabeled host metadata
  (`reason="host_scope_kind_or_source_system_mismatch"`).
- Emits one structured WARN log when the rotation period exceeds half
  `GenerationRetentionSoftCutoff`
  (`reason="go_rotation_exceeds_half_retention_cutoff"`).

## Gotchas / invariants

- **Zero `workflow_runs` queries (ADR-0001)**: `Planner.Plan` always passes
  `RunID: ""` in `GoModuleRepositoryFilter`. Replay-safe open-run
  deduplication happens strictly through `derivedplanner.Service` and
  `workflow.v1` `OpenRunIndex` without short-circuiting a matching own `RunID`.
- **No interference with static or sibling scanner instances**: non-activation
  `scanner_worker` configs, activations for other component IDs, and
  activations with `derive_from_go_modules.enabled == false` all return
  `nil, nil`.
- **Stale-evidence fencing moved to core lifecycle**: commit-skew retraction
  runs in `ProjectorQueue.Ack` and the projector/ingester catch-up sweep
  (`gomodules.StaleEvidenceLifecycleFencer`), never in this planner loop.
  Because core lifecycle fencers compute the `2 * slotCount * scan_interval`
  skew bound using `reachability.DefaultScanInterval` (`24h`), this planner
  fails closed on any activation configuring a different `scan_interval`
  unless `ExpectedFenceScanInterval` matches.
- **Admission-gated telemetry**: derived-scope metrics and page INFO logs emit
  only when `InsertedWorkItems > 0` (and at most once per `(instanceID, planKey)`
  for empty pages), so 30 s reconcile ticks do not multiply metrics or logs.

## Related docs

- `go/internal/derivedplanner/README.md`
- `go/internal/coordinator/reachability/README.md`
- `go/internal/storage/postgres/gomodules/README.md`
- `go/cmd/derived-planner/README.md`

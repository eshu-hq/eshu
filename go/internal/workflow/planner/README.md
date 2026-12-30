# Derived-target workflow planner

## Purpose

`derivedplanner` runs core's derived-target planning loop over the versioned
`workflow.v1` claim plane (`eshu-workflow`). Collector families whose targets
depend on core PostgreSQL state register a `FamilyPlanner` in `Registry`; the
engine lists durable collector instances, loads bounded non-terminal runs for
open-run deduplication, invokes each registered family in isolation, admits
surviving runs and work items through `ClaimPlane`, and runs family
post-admission commit callbacks only after admission succeeds.

## Ownership boundary

This package owns the generic tick loop (`Service`), the `ClaimPlane` protocol
seam, bounded `OpenRunIndex` loading and scope-set extraction, the
`FamilyPlanner` registry (`Registry`), and engine-level OTel/Prometheus
telemetry (`Metrics`).

It does not own any collector-family planning logic or core PostgreSQL tables
(each family adapter lives in its own subpackage, including
`derivedplanner/vulnerability`, `derivedplanner/reachability`,
`derivedplanner/securityalert`, `derivedplanner/packageregistry`,
`derivedplanner/tfstate`, `derivedplanner/componentextension`, and
`derivedplanner/scannerimage`), and it never reads or writes `workflow_runs`,
`workflow_work_items`, or `workflow_claims` tables directly (`eshu-workflow`
ADR-0001).

## Exported surface

- `ClaimPlane`: minimal `workflow.v1` client contract satisfied by
  `*claimplane.ClaimPlaneClient` (`ListCollectorInstances`, `ListRuns`,
  `CreateRun`, `EnqueueWorkItemsAdmission`).
- `OpenRunIndex`: bounded snapshot of non-terminal runs and their covered
  scopes across `collection_pending`, `collection_active`,
  `collection_complete`, and `reducer_converging`.
- `FamilyPlanner`, `CompositeFamilyPlanner`, `NewCompositeFamilyPlanner`,
  `TickReconciler`, `Registry`, `PlanInput` (including `AllInstances` for
  cross-instance authority derivation), `PlannedRun`, `AdmissionOutcome`,
  `ScopeAdmissionOutcome`: extension points for collector families to plug into
  the core planner loop with exact per-scope admission outcomes and tick-level
  maintenance even when all instances are disabled.
- `Config`, `Service`, `Metrics`: tick-loop configuration, runner, and
  OTel/Prometheus instruments.

## Dependencies

- `internal/scope` for `scope.CollectorKind`.
- `internal/workflow` for `CollectorInstance`, `Run`, `RunStatus`, `WorkItem`.
- `internal/workflow/claimplane` for `RunPage` and `*claimplane.ClaimPlaneClient`.
- `internal/telemetry` for shared tracer and attribute helpers.

## Telemetry

- Span `derived_planner.tick` per reconcile pass (counts and error status only;
  never scope IDs).
- `eshu_dp_derived_planner_ticks_total{outcome}`
- `eshu_dp_derived_planner_tick_duration_seconds{outcome}`
- `eshu_dp_derived_planner_family_runs_total{collector_kind,outcome}`
- `eshu_dp_derived_planner_work_items_admitted_total{collector_kind}`

## Gotchas / invariants

- **Fail closed on claim-plane uncertainty**: if `ListCollectorInstances` or
  `ListRuns` fails, or if `ListRuns` exceeds `MaxOpenRunPages` (page size
  default `1000`, server max), `ReconcileOnce` returns an error before any
  family plans or commits state.
- **Replay-safe open-run guard with narrowed scope sets**: never short-circuit
  admission when a non-terminal run matches `plan.Run.RunID` (always replay
  idempotent `CreateRun` + `EnqueueWorkItemsAdmission` so partial failures
  recover); only drop scopes covered by a *different* non-terminal run. When
  one or more items are dropped, `plan.Run.RequestedScopeSet` is narrowed to
  the surviving scopes before `CreateRun` (failing closed if a non-empty scope
  set cannot be safely filtered). `OpenRunIndex` parses both `eshu-workflow`
  array scope-sets (`["scope"]`, `RequestedCollector = instanceID`) and core
  object scope-sets.
- **Per-scope admission evidence & crash recovery**: scopes listed in
  `PlannedRun.CommitTrackedScopes` are enqueued individually so each receives
  an exact `ScopeAdmissionOutcome` (`inserted`, `already_present` on an
  already-open own `RunID`, or `conflict_dropped` on a fresh-run conflict),
  while remaining bulk items stay batched. `AdmissionOutcome.ScopeCommitted`
  allows idempotent post-admission commits to recover after a crash between
  `EnqueueWorkItems` and `OnAdmitted` (including bootstrap instances) without
  ever committing scopes dropped by another open run or rival conflict.
- **No pre-admission state advance**: `PlannedRun.OnAdmitted` runs strictly
  after `CreateRun` and `EnqueueWorkItemsAdmission` succeed. Transport errors
  never advance cursors, watermarks, slot progress, or baseline plan rows.
- **Isolated family failures**: registered families run in sorted collector
  kind order; errors from one family are joined and returned at the end of the
  tick without blocking healthy sibling families.
- **No shared workflow tables**: never introduce direct SQL reads or writes
  against `workflow_*` tables here.

## Related docs

- `go/internal/workflow/planner/vulnerability/README.md`
- `go/internal/workflow/planner/reachability/README.md`
- `go/internal/workflow/planner/scannerimage/README.md`
- `go/cmd/derived-planner/README.md`
- `go/internal/workflow/README.md`

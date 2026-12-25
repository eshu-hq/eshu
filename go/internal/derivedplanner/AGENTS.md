# Derived-target planner contributor rules

Scope: `go/internal/derivedplanner/`. Root `AGENTS.md` rules apply first.

## Invariants

- Preserve `eshu-workflow` ADR-0001 ("Protocol, not shared tables"): all
  instance, run, and work-item operations go through `ClaimPlane`
  (`workflow.v1`), never through direct Postgres queries on `workflow_runs`,
  `workflow_work_items`, or `workflow_claims`.
- Keep this package family-agnostic. Family-specific planning, storage ports,
  and post-admission commits belong in dedicated subpackages registered via
  `Registry` (`scope.CollectorKind`).
- Never advance family state (`OnAdmitted`) before `CreateRun` and
  `EnqueueWorkItemsAdmission` succeed.
- Keep `OpenRunIndex` pagination bounded (`MaxOpenRunPages`, default page size
  `1000`) and fail closed when the cap is exceeded or pagination makes no
  progress (repeated cursor). Never short-circuit replay on matching own
  `RunID`; only drop scopes covered by a different non-terminal run, parsing
  both `eshu-workflow` array scope-sets and core object scope-sets.
- Never put scope IDs, CVE IDs, or instance configurations into metric labels
  or span attributes.

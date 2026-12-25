# Component extension activation planner adapter

## Purpose

`componentextension` implements `derivedplanner.ComponentActivationPlanner`,
wiring core's retained `internal/coordinator/planner/component/extension`
planner across all collector kinds over `workflow.v1` with zero `workflow_*`
SQL reads (`eshu-workflow` ADR-0001).

## Ownership boundary

This package owns:

- Detecting generic component-extension activation instances across any
  `scope.CollectorKind` (`terraform_state`, `loki`, `tempo`, `pagerduty`,
  `scorecard`, `vulnerability_intelligence`, etc.) via
  `internal/coordinator/component/activation.ParseConfig`.
- Skipping derived-only activations (`eshu.scanner.go-reachability`, whose
  derived scopes are owned exclusively by `derivedplanner/reachability`).
- Planning activation-scoped runs and work items via
  `internal/coordinator/planner/component/extension.WorkPlanner`.

It does not own derived scopes for `vulnerability_intelligence`
(`derivedplanner/vulnerability`) or Go reachability
(`derivedplanner/reachability`), static `"targets"` planning (`eshu-workflow`
`TargetPlanner`), or claim/lease/reap loops.

## Exported surface

- `Planner`: implements `derivedplanner.ComponentActivationPlanner`.

## Gotchas / invariants

- **Zero double-planning with `eshu-workflow` `TargetPlanner`**: component
  activations declare no top-level `"targets"` array, so `TargetPlanner`
  emits zero items for them.
- **Zero double-planning with vulnerability/reachability derived planners**:
  for `vulnerability_intelligence` activations, this adapter emits only the
  host scope (excluded by `derivedplanner/vulnerability`); for Go reachability
  activations (`eshu.scanner.go-reachability`), this adapter returns `nil, nil`.
- **Fail-closed on malformed activations**: a configuration carrying
  activation markers that fails `activation.ParseConfig` returns a wrapped
  error rather than silently skipping.

## Related docs

- `go/internal/derivedplanner/README.md`
- `go/internal/coordinator/planner/component/extension/README.md`
- `go/cmd/derived-planner/README.md`

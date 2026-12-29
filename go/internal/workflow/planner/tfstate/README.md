# Terraform state derived-target planner adapter

## Purpose

`tfstate` registers `scope.CollectorTerraformState` with
`derivedplanner.Registry` to resolve Terraform state candidates from core
PostgreSQL Git backend facts and seeds, enforce Git-generation readiness
waits, and submit candidate-scoped runs over `workflow.v1` with zero
`workflow_*` SQL reads (`eshu-workflow` ADR-0001).

## Ownership boundary

This package owns:

- Validating `terraform_state` collector discovery configurations and skipping
  component-extension activations (owned by `componentextension`) as well as
  pure static `"targets"` configs (owned by `eshu-workflow` `TargetPlanner`).
- Running `internal/tfstate.DiscoveryResolver` with core `GitReadinessChecker`
  and `BackendFactReader` (reading only core Postgres tables).
- Emitting deterministic candidate-scoped runs (`RequestedScopeSet` carrying
  `candidates[]`) and work items over `workflow.v1`.

It does not own Terraform backend fact extraction (`internal/tfstate`),
SQL queries (`internal/storage/postgres/tfstate`), component activations
(`derivedplanner/componentextension`), or claim/lease/reap loops.

## Exported surface

- `Planner`: implements `derivedplanner.FamilyPlanner` for
  `scope.CollectorTerraformState`.

## Gotchas / invariants

- **Component activations skipped**: `tier2-tfstate` and other
  `terraform_state` component activations return `nil, nil` here so
  `componentextension` owns them with zero overlap.
- **Fail-closed readiness & discovery**: missing `GitReadiness`/`BackendFacts`
  or resolver errors return wrapped errors rather than silently admitting
  unready repositories.
- **Zero `workflow_*` SQL**: `DiscoveryResolver` reads only core Postgres
  Git generation and backend fact tables.

## Related docs

- `go/internal/workflow/planner/README.md`
- `go/internal/tfstate/README.md`
- `go/cmd/derived-planner/README.md`

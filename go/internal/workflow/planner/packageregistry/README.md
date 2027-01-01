# Package registry derived-target planner adapter

## Purpose

`packageregistry` registers `scope.CollectorPackageRegistry` with
`derivedplanner.Registry` to plan owned-package derived targets from core
PostgreSQL fact projections over `workflow.v1`, without touching any
`workflow_*` tables (`eshu-workflow` ADR-0001).

## Ownership boundary

This package owns:

- Decoding and validating `derive_from_owned_packages` configuration from
  `package_registry` collector instances.
- Reading one bounded owned-package hash slot from `OwnedPackageTargetReader`
  (with Gradle->Maven alias expansion) for instances where
  `derive_from_owned_packages.enabled == true`.
- Emitting ONLY derived owned-package targets under a `:derived:` run ID,
  excluding any scope already declared in the instance's static `"targets"`
  list so `eshu-workflow` `TargetPlanner` owns static targets with zero
  double-planning.

It does not own static `"targets"` planning (`eshu-workflow` `TargetPlanner`),
SQL queries (`internal/storage/postgres`), or claim/lease/reap loops.

## Exported surface

- `OwnedPackageTargetReader`: narrow core Postgres reader port satisfied by
  `ownedpackage.Store`.
- `DerivationConfiguration`: decoded `derive_from_owned_packages` settings.
- `Planner`: implements `derivedplanner.FamilyPlanner` for
  `scope.CollectorPackageRegistry`.

## Gotchas / invariants

- **Zero overlap with static `TargetPlanner`**: static-only instances
  (`derive_from_owned_packages.enabled == false`) return `nil, nil` without
  reading PostgreSQL; hybrid instances skip any derived scope already listed
  in `"targets"`.
- **Component activations skipped**: instances carrying component-activation
  configuration return `nil, nil` so `componentextension` owns them cleanly.
- **Zero `workflow_*` SQL**: reads only core owned-package fact projections.

## Related docs

- `go/internal/workflow/planner/README.md`
- `go/cmd/derived-planner/README.md`

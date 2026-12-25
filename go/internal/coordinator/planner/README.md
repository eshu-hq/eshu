# Coordinator Planners

## Purpose

`internal/coordinator/planner` groups the coordinator planner packages
that remain in tree after the workflow-coordinator service moved to
the eshu-workflow satellite (#8875): `contract` (the shared scheduler
plan-key grammar) and `component/extension` (component-extension
source-evidence planning).

## Ownership boundary

This directory is a namespace, not a runtime layer. Leaf packages turn
bounded requests into deterministic workflow rows. No in-tree service
schedules them; scheduling, admission, retries, and telemetry live in
the satellite.

## Exported surface

None. Import the leaf package that owns the required planner or
`planner/contract` for shared plan-key validation.

See `doc.go` for the package contract.

## Dependencies

None. The namespace package contains documentation only.

## Telemetry

None. Leaf planners emit no telemetry.

## Gotchas / invariants

- Do not put orchestration or shared mutable state in this namespace package.
- A leaf must not import the parent coordinator package.

## Related docs

- `go/internal/coordinator/README.md`

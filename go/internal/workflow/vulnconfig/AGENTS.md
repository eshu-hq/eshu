# AGENTS.md — vulnconfig

## Scope

Files in this directory only. For planning and scheduling, see the
workflow planner packages that consume these configs.

## Instructions

- Keep this package config-only: value contracts plus `Validate` methods.
  No planning, scheduling, persistence, or network calls.
- New derivation sections need explicit sources and bounded targets that
  fail closed on unknown ecosystems. An allowlist that silently passes
  unknown input is a defect.
- Shared normalization stays behind `NormalizeJSONDocument` and
  `ValidateDerivedTargetPlanningMode`; do not fork per-section copies.
- GHSA parity rows must keep agreeing with the planner's vectors. When
  either side changes, update both in the same change.

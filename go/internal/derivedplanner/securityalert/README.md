# Security alert derived-target planner adapter

## Purpose

`securityalert` implements `derivedplanner.FamilyPlanner` for
`scope.CollectorSecurityAlert`, wiring core's retained
`internal/coordinator/security/alert.WorkPlanner` and core-only
`internal/storage/postgres/security/alerts/retirement.Reader` over
`workflow.v1` with zero `workflow_*` SQL reads (`eshu-workflow` ADR-0001).

## Ownership boundary

This package owns:

- Instance-level ownership gating: only `security_alert` instances declaring
  at least one target with `"scope": "org"` are planned here. When an instance
  has any org target, this planner owns the entire instance (org-shard
  expansion, any sibling repository targets in that same instance, and shard
  retirements).
- Cross-instance planned-scope union (`AllPlannedScopeIDs`) across all
  enabled sibling `security_alert` instances (`#9071`), setting
  `SkipRetirements: true` if any sibling configuration fails to parse so a
  broken sibling never causes false retirements.
- Core-only retirement candidate lookup via `alert.ShardScopeReader`
  (`internal/storage/postgres/security/alerts/retirement.Reader`, reading
  `ingestion_scopes`, `scope_generations`, and
  `security_alert_target_read_states` only).

It does not own repository-only `security_alert` instances (`eshu-workflow`
`TargetPlanner`), component activations (`derivedplanner/componentextension`),
or claim/lease/reap loops.

## Exported surface

- `Planner`: implements `derivedplanner.FamilyPlanner` for
  `scope.CollectorSecurityAlert`.
- `HasOrgTarget`: pure configuration predicate reporting whether a
  `security_alert` instance declares at least one `"scope": "org"` target.

## Gotchas / invariants

- **Default-off in `cmd/derived-planner` (`--enable-security-alert-org`)**:
  registration in `eshu-derived-planner` defaults to off because
  `securityAlertCollector.enabled` defaults to `false` in `eshu-deploy` and
  operators must run an `eshu-workflow` release carrying the paired org-scope
  skip guard (`eshu-workflow#64`) before enabling it.
- **Self-hosted posture**: "hosted provider" in `alert.PlanRequest` refers to
  hosted SCM providers (GitHub/GitLab). Multi-tenant Eshu hosted deployments
  remain blocked fail-closed by `cmd/derived-planner`'s startup env guard.
- **Zero `workflow_*` SQL**: `retirement.Reader` queries only core tables
  (`ingestion_scopes`, `scope_generations`, `security_alert_target_read_states`).

## Related docs

- `go/internal/derivedplanner/README.md`
- `go/internal/coordinator/security/alert/README.md`
- `go/internal/storage/postgres/security/alerts/retirement/README.md`
- `go/cmd/derived-planner/README.md`

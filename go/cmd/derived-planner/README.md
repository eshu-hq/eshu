# Derived-target workflow planner binary (`eshu-derived-planner`)

## Purpose

`eshu-derived-planner` is core's thin long-running derived-target planner
process. It reads core PostgreSQL state for collector families whose targets
are derived from facts, cursors, checkpoints, and controls, and submits runs
and work items exclusively to the `eshu-workflow` satellite over the versioned
`workflow.v1` HTTP protocol (`ESHU_WORKFLOW_CLAIM_PLANE_URL`).

## Ownership boundary

This command owns process startup, environment configuration, core PostgreSQL
adapter wiring, claim-plane HTTP client wiring, `derivedplanner.Registry`
registration (Vulnerability Intelligence in Phase 1 and Go Reachability
`scanner_worker` activations in Phase 2), health/readiness/metrics HTTP
serving via `internal/app` and `internal/runtime`, and graceful shutdown on
`SIGINT`/`SIGTERM`.

It does not run workflow claim tables, leases, heartbeats, fencing, or reaping
(`eshu-workflow` ADR-0001), and it does not re-plan static targets owned by
`eshu-workflow` `TargetPlanner`.

## Exported surface

Executable entrypoint (`package main`) supporting `--version` (`eshu-derived-planner`).

## Configuration (canonical environment variables)

- `ESHU_WORKFLOW_CLAIM_PLANE_URL` (required): base `http` or `https` URL of
  the `eshu-workflow` `workflow.v1` claim plane (no path, query, fragment, or
  embedded credentials).
- `ESHU_WORKFLOW_COORDINATOR_RECONCILE_INTERVAL` (optional, default `30s`):
  positive Go duration controlling the derived-target planning tick cadence.
- `ESHU_GENERATION_RETENTION_MAX_SUPERSEDED_AGE` (optional, default `168h`):
  superseded-generation retention soft cutoff used only to warn when a Go
  reachability rotation exceeds half the retention cutoff.
- `ESHU_POSTGRES_DSN` (or role-contract PostgreSQL environment variables read
  by `internal/runtime.OpenPostgresForWorkload`).
- `ESHU_LISTEN_ADDR` / `ESHU_METRICS_ADDR` (via `internal/runtime.LoadConfig`).

## Dependencies

- `internal/derivedplanner`, `internal/derivedplanner/vulnerability`, and
  `internal/derivedplanner/reachability`.
- `internal/storage/postgres`, `internal/storage/postgres/vulnerability`, and
  `internal/storage/postgres/gomodules`.
- `internal/workflow` (`ClaimPlaneClient`).
- `internal/app`, `internal/runtime`, `internal/telemetry`, `internal/invariant`.

## Telemetry

- Exposes `/healthz`, `/readyz`, `/metrics`, and `/status` via
  `internal/app.NewHostedWithStatusServer`.
- Binds `ClaimPlaneClient.Observe` to `eshu_dp_workflow_claim_plane_requests_total`
  and `eshu_dp_workflow_claim_plane_request_duration_seconds`.
- Emits derived-planner engine metrics (`internal/derivedplanner`),
  vulnerability adapter metrics (`internal/derivedplanner/vulnerability`),
  and canonical NVD baseline instruments (`internal/telemetry`).
- Wires `invariant.SetViolationReporter(telemetry.InvariantReporter(instruments))`.

## Gotchas / invariants

- **Self-hosted Phase 1 boundary**: Phase 1 `eshu-derived-planner` targets
  self-hosted deployments only (no hosted tenant-grant stamping yet). Startup
  fails closed if `ESHU_WORKFLOW_COORDINATOR_TENANT_BOUNDARY_JSON`,
  `ESHU_HOSTED_COLLECTOR_EGRESS_POLICY_JSON`, or
  `ESHU_HOSTED_EXTENSION_EGRESS_POLICY_JSON` is set.
- Startup fails closed if `ESHU_WORKFLOW_CLAIM_PLANE_URL` is blank, malformed,
  carries credentials/path/query/fragment, or if
  `ESHU_WORKFLOW_COORDINATOR_RECONCILE_INTERVAL` is non-positive or unparsable.
- Never echo raw `ESHU_WORKFLOW_CLAIM_PLANE_URL` or hosted policy JSON values
  in startup errors.
- NVD baseline plan-row reads use `ReadNVDBaselinePlanRows` (reading only
  `vulnerability_nvd_baseline_plans`), drain probes use `ProbeCoreOnly`
  (reading only `scope_generations` and `fact_work_items`), and Go module
  repository reads clear `RunID` at the adapter boundary
  (`coreOnlyGoModuleRepositoryReader`); none ever queries `workflow_runs` or
  `workflow_work_items`. In-flight and `claim_open` status come strictly from
  `workflow.v1` `ListRuns` (`OpenRunIndex`).

## Related docs

- `go/internal/derivedplanner/README.md`
- `go/internal/derivedplanner/vulnerability/README.md`
- `go/internal/derivedplanner/reachability/README.md`
- `go/cmd/README.md`

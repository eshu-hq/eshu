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
registration (Vulnerability Intelligence in Phase 1, Go Reachability
`scanner_worker` activations in Phase 2, and `package_registry`,
`terraform_state`, generic `component_extension` activations, opt-in
`security_alert` org-scoped planning via `--enable-security-alert-org`, plus
opt-in `scanner_image` running-image discovery via
`--scanner-image-discovery-mode=local|hosted` in Phase 3),
health/readiness/metrics HTTP serving via `internal/app` and
`internal/runtime`, and graceful shutdown on `SIGINT`/`SIGTERM`.

`scanner_image` running-image discovery defaults to `disabled` and is opted in
explicitly via `--scanner-image-discovery-mode=local|hosted`. When enabled
(`local` or `hosted`), it uses the ADR-0001 split claim-plane core store
(`storage/postgres/scannerimage` + migrations
`554a_scanner_attempt_run_id.sql`, `554b_scanner_workflow_v1_authority.sql`,
`555a_scanner_attempt_scan_generation_id.sql`, and
`555b_scanner_worker_producer_v2.sql`): pending
`scanner_image_target_attempts` reconcile via `scanner_image_scan_results` and
`workflow.v1` `GetRunStatus`, collector-instance `scanner_authority_epochs`
sync monotonically from `workflow.v1` `ListCollectorInstances`, open-run
suppression comes from `workflow.v1` `ListRuns`, cursor CAS advances strictly
after `workflow.v1` admission confirms every surviving scope, and
`collector-component-extension` resolves targets via
`authorize_scanner_attempt_v2` and records scan receipts via
`record_scanner_scan_result_v1` (zero `collector_instances` or `workflow_*`
SQL).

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

- `internal/workflow/planner`, `internal/workflow/planner/vulnerability`,
  `internal/workflow/planner/reachability`,
  `internal/workflow/planner/scannerimage`,
  `internal/workflow/planner/packageregistry`,
  `internal/workflow/planner/tfstate`,
  `internal/workflow/planner/componentextension`, and
  `internal/workflow/planner/securityalert`.
- `internal/storage/postgres`, `internal/storage/postgres/vulnerability`,
  `internal/storage/postgres/gomodules`,
  `internal/storage/postgres/scannerimage`, and
  `internal/storage/postgres/security/alerts/retirement`.
- `internal/workflow` (`ClaimPlaneClient`).
- `internal/app`, `internal/runtime`, `internal/telemetry`, `internal/contract/invariant`.

## Telemetry

- Exposes `/healthz`, `/readyz`, `/metrics`, and `/status` via
  `internal/app.NewHostedWithStatusServer`.
- Binds `ClaimPlaneClient.Observe` to `eshu_dp_workflow_claim_plane_requests_total`
  and `eshu_dp_workflow_claim_plane_request_duration_seconds`.
- Emits derived-planner engine metrics (`internal/workflow/planner`),
  vulnerability adapter metrics (`internal/workflow/planner/vulnerability`),
  and canonical NVD baseline instruments (`internal/telemetry`).
- Wires `invariant.SetViolationReporter(telemetry.InvariantReporter(instruments))`.

## Gotchas / invariants

- **Hosted boundary fail-closed guard**: `ESHU_WORKFLOW_COORDINATOR_TENANT_BOUNDARY_JSON`
  is accepted only when `--scanner-image-discovery-mode=hosted` is explicitly
  enabled (and fails closed if blank or malformed without echoing its value).
  `ESHU_HOSTED_COLLECTOR_EGRESS_POLICY_JSON` and
  `ESHU_HOSTED_EXTENSION_EGRESS_POLICY_JSON` always fail closed at startup.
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

- `go/internal/workflow/planner/README.md`
- `go/internal/workflow/planner/vulnerability/README.md`
- `go/internal/workflow/planner/reachability/README.md`
- `go/cmd/README.md`

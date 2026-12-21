# Coordinator

## Purpose

`internal/coordinator` owns collector reconcile, the collector egress gate,
workflow-run reconciliation, AWS and incident freshness handoff, and
expired-claim reap loops. `Service.Run` ticks through collector-instance and
scheduled-work planning reconciliation, active-mode workflow-run progress, AWS
and incident freshness handoff, and expired-claim reaping against a narrow
`Store` backed by Postgres. The package also owns
`ESHU_WORKFLOW_COORDINATOR_*` env parsing and coordinator OTEL instruments.
The dependency-neutral `planner/contract` child owns the shared scheduler
plan-key grammar; it does not own scheduler requests or runtime behavior.
The `cicd/run` child owns the CI/CD run planning request and planner
implementation; root retains its interface, scheduling position, and durable
admission path.
The `alert` child owns the provider security-alert planning request and
planner implementation under the same boundary.
The `sbom/attestation` child owns the hosted SBOM-attestation planning request
and planner while root retains scheduling and durable admission.
The `tempo` child owns the Tempo trace-signal planning request and pure
planner; root retains scheduling order, tenant and egress filtering, the
plan-key clock, durable admission, retries, and telemetry.
The `loki`, `metrics`, `oci/registry`, and `tfstate`
children own planning for Loki, Prometheus/Mimir, OCI registry, and
Terraform-state targets; root retains scheduling order, tenant and egress
filtering, the plan-key clock, durable admission, retries, and telemetry.

## Where this fits in the pipeline

```mermaid
flowchart LR
  CFG["ESHU_COLLECTOR_INSTANCES_JSON\n(DesiredCollectorInstances)"] --> SVC["Service.Run"]
  SVC --> STR["Store\n(WorkflowControlStore / Postgres)"]
  STR --> COL["collector_instances rows"]
  STR --> CLM["workflow_claims rows\n(active: reap expired)"]
  STR --> RUN["workflow_runs rows\n(active: recompute status)"]
```

## Internal flow

```mermaid
flowchart TB
  A["Service.Run\nvalidate + apply defaults"] --> B["runReconcile\n(initial pass)"]
  A --> C{"DeploymentMode == active?"}
  C -- yes --> D["runReapExpiredClaims\n(initial pass)"]
  C -- yes --> E["runWorkflowReconciliation\n(initial pass)"]
  C -- no / dark --> F["log: running in dark mode"]
  A --> G["reconcileTicker\n(ReconcileInterval, default 30s)"]
  G --> B
  A --> H["runReconcileTicker\n(RunReconcileInterval, default 30s)\nnil in dark mode"]
  H --> E
  A --> I["reapTicker\n(ReapInterval, default 20s)\nnil in dark mode"]
  I --> P["runActiveMaintenance"]
  P --> D
  P --> Q["runAWSFreshnessHandoff"]
  P --> R["runIncidentFreshnessHandoff"]
  P --> E
  B --> J["Store.ReconcileCollectorInstances\nthen Store.ListCollectorInstances"]
  J --> K["Metrics.RecordReconcile\nlog drift if any"]
  D --> L["Store.ReapExpiredClaims"]
  L --> M["Metrics.RecordReap"]
  Q --> S["Store.ListCollectorInstances\nthen scheduleAWSFreshnessWork"]
  R --> T["Store.ListCollectorInstances\nthen scheduleIncidentFreshnessWork"]
  E --> N["Store.ReconcileWorkflowRuns"]
  N --> O["Metrics.RecordRunReconciliation"]
```

## Lifecycle

`Service.Run` performs an initial synchronous pass before entering steady
state: it reconciles durable collector instances (`reconcileCollectorInstances`),
runs active-mode startup maintenance (`runReapExpiredClaims`,
`runRetireUnclaimedNonClaimingWorkItems`, `runWorkflowReconciliation`) before
any derived-scope planning so slow planners cannot delay control-plane startup
recovery (#12902), and then runs the initial schedule pass
(`scheduleReconciledCollectors`). In active mode, steady state runs on two
goroutines so a slow derived-scope plan can never starve maintenance (#13137):
the planning loop fires `runReconcile` on every `reconcileTicker` tick, and the
maintenance loop fires `runActiveMaintenance` on every `reapTicker` tick plus
`runWorkflowReconciliation` on every `runReconcileTicker` tick. Each loop runs
at most one pass at a time and ticks arriving during a pass coalesce instead
of piling up, mirroring the work-item retention loop. The first loop error
cancels the sibling loop immediately and, after both loops exit, is the error
`Run` returns. `runActiveMaintenance` runs expired-claim reaping, AWS and
incident freshness handoff from durable collector instances, and
workflow-run reconciliation, which keeps webhook-driven AWS, PagerDuty, and
Jira freshness plus terminal run status moving even when scheduled scan
planning uses a long reconcile interval. In dark mode, `Run` skips
`runActiveSteadyState` and runs `runPlanningLoop` inline without creating
maintenance tickers (`tickerChan(nil)` stays only as a nil-safe guard inside
`runMaintenanceLoop`). Context cancellation (`ctx.Done`) exits every loop cleanly.

`Config.Validate` runs at `LoadConfig` time and again at `Service.Run` entry.
Defaults are applied by `withDefaults` before validation, so missing env vars
fall back to defaults rather than failing; malformed values fail fast.
Claim-enabled GCP instances require `live_collection_enabled=true` and at least
one enabled bounded scope; invalid configurations fail validation.

After `ReconcileCollectorInstances` succeeds, `runReconcile` runs one
`RepairCollectorInstanceProjections` pass when the store implements the
optional `CollectorInstanceProjectionRepairer` (#11715). It re-projects
`collector_instances` rows another writer left without a current
`extension_hosted` and scan interval projection. A repair error, or enabled
live rows still not current after the pass, logs a WARN and never fails the
tick; a pass the coordinator's shutdown interrupts logs at INFO. The pass runs
inside one `collector_instance_projection.repair` span, and the store counts it
on `eshu_dp_collector_instance_projection_*`. Public-advisory-owned rows are
projected by the protected reconcile instead (migration 368).

`Service.Clock` is a testable time source. Production wiring leaves it nil;
`now()` falls back to `time.Now()`.

## Exported surface

- `Store` — the narrow durable interface `Service` depends on:
  `ReconcileCollectorInstances`, `ListCollectorInstances`, `CreateRun`,
  `CreateRunWithWorkItemsIfNoOpenTargets`, `EnqueueWorkItems`,
  `ReapExpiredClaims`, `ExpireStaleOpenRuns`,
  `RetireUnclaimedNonClaimingWorkItems`, and `ReconcileWorkflowRuns`
  (implemented by `storage/postgres.WorkflowControlStore`).
- `Service` — the long-running loop; wire `Config`, `Store`, `Metrics`, and
  `Logger` then call `Service.Run`.
- `Config` — runtime settings: `DeploymentMode`, `ClaimsEnabled`,
  `ReconcileInterval`, `RunReconcileInterval`, `ReapInterval`,
  `ClaimLeaseTTL`, `HeartbeatInterval`, `ExpiredClaimLimit`,
  `ExpiredClaimRequeueDelay`, `MaxOpenRunAge`, `CollectorEgressPolicy`, `CollectorInstances`, `QuotaLookup`.
- `LoadConfig(getenv)` — parses all `ESHU_WORKFLOW_COORDINATOR_*` and
  `ESHU_COLLECTOR_INSTANCES_JSON` env vars into a validated `Config`. Desired collector configurations are canonicalized to their jsonb-stored form before validation (#11722), with one warning per instance that repeated object keys. `LoadConfigObserved(getenv, observer)` also reports component grant decisions (#7153; see `doc.go`).
- `MetricPrefix` — the OTEL instrument namespace
  (`eshu_dp_workflow_coordinator_`) every coordinator metric shares. It is
  exported so subpackages can register instruments in the same namespace
  without importing this package: `cmd/workflow-coordinator` passes it to
  `semantic.NewProviderWorkerMetrics`.
- `Metrics` — recording interface: `RecordReconcile`, `RecordReap`,
  `RecordRunReconciliation`, `RecordStaleRunExpiry`.
- `NewMetrics(meter)` — registers OTEL counters, histograms, and observable
  gauges against the `eshu_dp_workflow_coordinator_` prefix.
- `ReconcileObservation`, `ReapObservation`, `RunReconciliationObservation`, `StaleRunExpiryObservation` —
  value types passed to `Metrics` recording methods.
- `TerraformStatePlanner` — the root interface implemented by
  `tfstate.WorkPlanner`. Its `BackendFacts` port returns Terraform
  backend block and Terragrunt remote_state candidates already resolved into
  their underlying backend kind, so the planner stays on one scheduler shape.
- `OCIRegistryPlanner` — the root interface implemented by the `oci/registry`
  leaf's `WorkPlanner` (imported as `ociregistry`), which plans runs from
  configured repository targets without opening registry connections. Each
  target becomes one claimable work item keyed by the normalized registry
  repository scope.
- `packages.WorkPlanner` (in `registry/package`, Go package name `packages`)
  — plans package-registry collection runs from
  configured package/feed targets and optional active owned package evidence
  without opening registry connections. Each configured or derived target
  becomes one claimable work item keyed by its normalized `scope_id`. Derived
  package identities cover npm, PyPI, Go modules, Maven, NuGet, Composer,
  RubyGems, and Cargo while preserving per-instance target limits.
- `vulnerability.IntelligenceWorkPlanner` — plans vulnerability-intelligence
  collection runs from configured source targets and optional active owned
  package evidence. Derived OSV targets are limited to exact owned dependency
  versions for npm, PyPI, Go modules, Maven, NuGet, Composer, RubyGems, Cargo,
  Pub, Hex, and Swift. Manifest ranges, aliases, workspace references,
  VCS/path/local references, branch pins, malformed versions, and Swift rows
  without a usable source URL remain partial evidence and are skipped with
  reason-coded aggregate counts by ecosystem. Exact package-version queries are
  batched across packages within one ecosystem while keeping scope IDs below
  indexed workflow tuple limits.
- `SBOMAttestationPlanner` — the root interface implemented by
  `attestation.WorkPlanner`, which plans hosted SBOM and attestation collection
  runs from configured document or OCI-referrer targets. Each target becomes one
  claimable work item keyed by `scope_id`.
- `CICDRunPlanner` — the root structural interface implemented by
  `run.WorkPlanner` (imported as `cicdrun`). The child plans CI/CD run
  collection from configured GitHub Actions repository targets; root keeps the
  service call and durable admission.
- `SecurityAlertPlanner` — the root structural interface implemented by
  `alert.WorkPlanner`. The child plans provider security-alert
  collection from configured targets; root keeps the service call and durable
  admission.
- `ScannerWorkerPlanner` — the root interface implemented by
  `worker.WorkPlanner` (imported as `scannerworker`); it plans configured targets
  without exposing runtime-local roots. Root keeps clocks, scheduling,
  admission, retries, and telemetry; collector enums remain extraction debt (scanner-image paging: [derived-scanner-image-planning.md](derived-scanner-image-planning.md)).
- `PagerDutyPlanner` — implemented by `pagerduty.WorkPlanner`; child owns
  validated target membership and private planning. Root retains authorization,
  scheduling, admission, trigger transitions, retries, and telemetry.
- `JiraPlanner` — implemented by `jira.WorkPlanner`; child owns planning and membership; root schedules and admits.
- `PrometheusMimirPlanner` — the root interface implemented by
  `prometheus.WorkPlanner`. The child plans Prometheus/Grafana Mimir
  metric-metadata work from `configuration.targets[]`; each enabled target is
  one claimable item, while disabled or empty target sets plan no work. Root
  retains scheduling and admission. Per-scope fairness keys stay unchanged,
  and requested-scope metadata omits URLs and credential environment names.
- `TempoPlanner` — the root structural interface implemented by
  `tempo.WorkPlanner`. The child plans Grafana Tempo trace-signal
  collection from `configuration.targets[]`; root keeps scheduling order, the
  plan-key clock, tenant and egress filtering, and durable admission.
- `GrafanaPlanner` — the root interface implemented by
  `grafana.WorkPlanner`. The child plans Grafana observability metadata
  from `configuration.targets[]`; each enabled target becomes one claimable
  item, while root retains scheduling, collector-egress filtering, tenant-grant
  authorization, and admission. Fairness keys use target instance IDs with
  scope-ID fallback, and requested-scope metadata omits URLs, credential
  environment names, resource limits, and staleness settings.
- `LokiPlanner` — the root structural interface implemented by
  `loki.WorkPlanner`. The child plans Grafana Loki observability
  collection from `configuration.targets[]`; root keeps scheduling order, the
  plan-key clock, tenant and egress filtering, and durable admission. Each
  enabled target remains one claimable work item with the per-target fairness
  key `loki:<instance_id>:<scope_id>`.
- `GCPPlanner` — implemented by `gcp.WorkPlanner`, which also exposes
  `EnabledScopes`/`ValidateClaimSchedulerConfiguration` for root reuse.
- `ComponentExtensionPlanner` — `extension.WorkPlanner`, from `activation.Config`; it alone plans an
  instance whose configuration is an `eshu.component.instance.v1` document, and every in-tree selector calls `inTreeSchedulable` to skip it (#8919). After the egress decision, the kind-scoped hook in `component_extension_service.go` (`scheduleActivationDerivedScopes`) also plans derived scopes from `activation.Config.ComponentConfig`: `vulnerability_intelligence` OSV/NVD scopes (`activation_derived_scopes.go`, #9311), `scanner_worker` Go-reachability repository scopes (`activation_go_modules.go`), and `terraform_state` per-state `state_snapshot:<backend>:<ScopeLocatorHash>` scopes via `TerraformStatePlanner` (`planner/tfstate`, #12217). When `terraform_state` discovery is configured (`discovery`, `target_scopes`, or `aws`), `activationPlansOnlyDerivedScopes` omits the host-scope item so only candidate state scopes are enqueued while `checkTerraformStateActivationConfig` enforces the shared config validation rules at startup and reconcile. `activation_derived_scopes.go`'s vulnerability hook also mints standing static targets (#9880) — every configured target except the host scope, an NVD window anchor, and a `ghsa` target — and runs for a derive-disabled activation when `ActivationHasStandingStaticTargets` finds one, still reading no evidence. The hook maps live NVD baseline state through the shared parent-service loader and mints at most `max_in_flight_years` baseline chunks beside the derived scopes (#10746). `checkActivationDerivation` holds the derive-list and host scope-kind rules; startup applies them so a bad block fails `LoadConfig`, through `componentActivationRuntimeConfig` for a registry activation and through `Config.Validate` (`checkActivationDocumentDerivation`) for every desired instance, including a static `ESHU_COLLECTOR_INSTANCES_JSON` activation document; the hook applies them again as a backstop. The measured cost and signals of the derived run are in (#9311).
- `OwnedPackageTargetReader` — optional active-mode dependency target reader used by `Service` when package-registry or vulnerability-intelligence
  instances (in-tree or activation) enable `derive_from_owned_packages`. One read returns one hash slot (`RotationBucket` mod P) and its window stats,
  which feed the budget-exhausted rule and one `workflow coordinator read owned package target window` log line per read (#9422). For an OSV derivation `reportOwnedTargetFreshness` adds `rotation_period_seconds` and `max_staleness_seconds` to that line, publishes the three `eshu_dp_owned_target_*` gauges, and warns with reason `owned_target_rotation_exceeds_max_staleness` (#9775). With `derive_from_owned_packages.slot_progress` (in-tree OSV only) the filter carries an `OwnedTargetSlotSelector`; the read returns the V/P least recently planned virtual slots and `Service` advances them through the optional `SlotProgressStore` (`*postgres.WorkflowControlStore`) inside the admission transaction, or in an advance-only transaction when the pick holds no work. `reportOwnedTargetSlots` (`owned_target_slot_progress.go`) publishes `eshu_dp_owned_target_oldest_slot_age_seconds` and `eshu_dp_owned_target_slot_selection_total` and warns `owned_target_progress_clock_fallback` or `owned_target_slot_age_exceeds_max_staleness` (#9776). Every in-tree pass with the owned derivation enabled also records `eshu_dp_workflow_coordinator_owned_derived_selected_total` (per ecosystem) and `eshu_dp_workflow_coordinator_owned_derived_skipped_total` (per ecosystem and closed skip reason) via `recordOwnedDerivedPage` (`derived_metrics.go`, `service_observations.go`) (#9287).
- `OSPackageAdvisoryTargetReader` and `SBOMComponentAdvisoryTargetReader` —
  optional active-mode installed-evidence readers used by
  vulnerability-intelligence instances that enable
  `derive_from_installed_evidence`. OS package reads come from active
  `vulnerability.os_package` facts; SBOM component reads come from active
  attached `sbom.component` facts whose attachment evidence is active for the
  same scope.
- `AWSScheduledPlanner` — root interface implemented by `scheduled.WorkPlanner`; plans scheduled AWS collection runs from the
  configured target scopes without requiring a separate provider webhook when
  the AWS collector configuration sets `scheduled_scan_enabled=true`. Each
  valid `(account_id, region, service_kind)` tuple becomes one claimable work
  item. Regional service families run only in real AWS regions. Global-only
  service families (`cloudfront`, `iam`, `route53`) run only in `aws-global`.
  Invalid configured pairings are recorded in the workflow run
  `requested_scope_set.skipped_targets` payload with a stable reason.
- `AWSFreshnessPlanner` — the root interface implemented by
  `freshness.WorkPlanner`; each unique `(account_id, region,
  service_kind)` target from claimed freshness triggers becomes one AWS claim.
- `AWSFreshnessTriggerStore` — claim, handed-off, failed, and deferred-state
  operations for the coalesced `aws_freshness_triggers` handoff queue.
  `MarkTriggersDeferred` (#12470) returns a fenced claim to `queued` with a
  `not_before` time.
- `IncidentFreshnessTriggerStore` — claim, handed-off, and failed-state
  operations for PagerDuty and Jira webhook wake-ups in
  `incident_freshness_triggers`. When no in-tree instance authorizes a
  trigger, the handoff routes it to the satellite activation whose host claim
  scope id equals the trigger scope and plans a webhook run through
  `ComponentExtensionPlanner` (#12977), keeping the in-tree route first and
  unchanged.

## Dependencies

- `internal/coordinator/planner/contract` — dependency-neutral shared plan-key validation used directly by scheduler planners and extension egress parsing.
- `internal/coordinator/cicd/run` — CI/CD run plan request and deterministic
  planner implementation.
- `internal/coordinator/security/alert` — provider security-alert plan request
  and deterministic planner implementation.
- `internal/coordinator/sbom/attestation` — hosted SBOM-attestation plan request
  and deterministic planner implementation.
- `internal/coordinator/scanner/worker` — scanner-worker request validation,
  requested-scope privacy, and deterministic planning.
- `internal/coordinator/planner/{pagerduty,jira,tempo,loki,metrics,grafana,gcp,tfstate}`
  — provider-specific deterministic planners.
- `internal/coordinator/planner/aws/{freshness,scheduled}` — AWS planner leaves.
- `internal/coordinator/planner/component/extension` — component work planner.
- `internal/coordinator/component/activation` — shared activation configuration.
- `internal/workflow` — `DesiredCollectorInstance`, `CollectorInstance`,
  `Claim`, and default accessors; used throughout `Store` and `Config`.
- `internal/scope` — `CollectorKind` used by `Config` and
  `DesiredCollectorInstance`.
- `internal/telemetry` — `MetricDimensionOutcome` attribute key used in
  `otelMetrics`.
- `internal/coordinator/aws/freshness` — host-owned AWS freshness trigger,
  target identity, and schedulable service-kind vocabulary.
- `internal/webhook` — normalized PagerDuty and Jira incident freshness
  triggers used by the coordinator handoff.
- `internal/governanceaudit` — validation-safe event envelope for denied or
  unavailable hosted collector and extension egress decisions that create no
  workflow row.

## Telemetry

OTEL instruments registered under `eshu_dp_workflow_coordinator_`:

| Instrument | Kind | Description |
|---|---|---|
| `reconcile_total` | counter | reconcile-loop executions labeled by `outcome` |
| `reconcile_duration_seconds` | histogram | reconcile-loop wall time |
| `reap_total` | counter | expired-claim reap passes labeled by `outcome` |
| `reap_duration_seconds` | histogram | reap-pass wall time |
| `run_reconcile_total` | counter | workflow-run reconciliation passes labeled by `outcome` |
| `run_reconcile_duration_seconds` | histogram | run-reconciliation wall time |
| `stale_activation_skips_total` | counter | startup activations skipped for absent config files (#9634), labeled by `outcome` (`success` = no stale reference remains: dropped, already gone, or file reappeared) |
| `desired_collector_instances` | gauge | count from `Config.CollectorInstances` |
| `durable_collector_instances` | gauge | count returned by `Store.ListCollectorInstances` |
| `collector_instance_drift` | gauge | absolute difference between desired and durable |
| `last_reaped_claims` | gauge | claims reaped in the most recent pass |
| `last_reconciled_runs` | gauge | runs recomputed in the most recent pass |

Outcome labels: `success`, `reconcile_error`, `state_read_error` for reconcile;
`success`/`error` elsewhere (retention adds `canceled`: `work-item-retention.md`).

Structured log events: startup mode message (info), collector instance drift
warning, collector scheduling skips by egress policy, component extension
scheduling skips by egress policy, and stale component activation skips at
startup (#9634). Drift fields are
`desired_collector_instances`, `durable_collector_instances`, and
`collector_instance_drift`; collector egress skips include `collector_kind` and
`reason`; extension egress skips include `collector_kind`, `component_id`,
`instance_id`, and `reason`; stale activation skips include `component_id`,
`instance_id`, and `reconciled`.

Denied or unavailable hosted collector and component-extension egress decisions
also append validation-safe governance audit events when a private audit sink is
wired. Events use `service_principal` actor class, hashed collector or
component scope, low-cardinality reason codes, and no provider URLs, source
IDs, account IDs, component paths, credentials, prompts, responses, or payloads.
Allowed collector and extension decisions do not append audit events because
the durable workflow rows, claim state, reconcile metrics, and status surfaces
already prove the allowed scheduling path.

## Operational notes

- `eshu_dp_workflow_coordinator_collector_instance_drift > 0` means the desired
  collector-instance set is not fully durable. Check Postgres connectivity and
  structured log warnings before concluding the config is wrong.
- `eshu_dp_workflow_coordinator_reconcile_total{outcome="reconcile_error"}` or
  `{outcome="state_read_error"}` rising means the Postgres store is unavailable
  or returning errors. Check `eshu_dp_postgres_query_duration_seconds`.
- `eshu_dp_workflow_coordinator_reap_total` and
  `eshu_dp_workflow_coordinator_run_reconcile_total` are zero in dark mode.
  Confirm `ESHU_WORKFLOW_COORDINATOR_DEPLOYMENT_MODE=active` before
  investigating metric absence.
- `eshu_dp_workflow_coordinator_stale_activation_skips_total` counting up
  means the values tree stopped rendering an activation file while the
  registry still references it. The startup warning names the instance; a
  nonzero count with `outcome="error"` means the registry drop failed (for
  example a read-only component home) and needs operator attention.
- Keep `ESHU_WORKFLOW_COORDINATOR_RECONCILE_INTERVAL` separate from
  `ESHU_WORKFLOW_COORDINATOR_RUN_RECONCILE_INTERVAL`: one controls desired
  state and scheduled-work planning, the other controls status freshness.
- CI/CD run collector instances schedule through active-mode reconciliation;
  provider calls, rate-limit handling, artifact reads, and fact emission stay in
  the CI/CD run collector runtime.
- Security-alert collector instances use the same active-mode scheduling path;
  provider calls and fact emission stay in the security-alert collector
  runtime.
- Hosted collector and extension egress policies filter work before claimable
  rows are planned. Missing or denied policy decisions create no claimable row;
  restricted mode requires allow rules, deny wins, and broad mode must be an
  explicit no-rule opt-in.
- If the private governance audit sink is unavailable during a denied or
  missing-policy decision, reconciliation returns an error after creating no
  claimable row. The next reconcile retries the same bucket.
- `last_reaped_claims` spiking above `ExpiredClaimLimit` is not possible; that
  limit caps each reap pass. Repeated spikes at the limit indicate collectors
  are not completing claims within the lease TTL.
- Scanner-worker runtime health is not enough to prove source evidence. An
  enabled `scanner_worker` collector instance needs an analyzer-specific target
  list so the coordinator can create claimable work; completed claims must emit
  source facts or warning facts before remote evidence marks the collector row
  `pass`.
- Disabled PagerDuty and Jira collector instances are accepted as registrations
  when their identity, kind, mode, and JSON shape are valid. Private target
  fields and the claim-capable flag may remain set while disabled; enabled
  instances are still fully target-validated before reconciliation and
  planning.
- GCP collector instances may enable claims only when their configuration sets
  `live_collection_enabled=true` and contains at least one enabled bounded
  scope. The planner creates workflow rows only; it does not resolve
  credentials, call Google Cloud APIs, or change Helm defaults.
- Derived package and vulnerability target planning is visible in
  `workflow_runs.requested_scope_set` using bounded `target_class`,
  `source_family`, and reason-code aggregates. `planning_mode=single_pass`
  pins representative proofs; the default rotating mode advances bounded owned
  targets by reconcile bucket.
- Incident freshness handoff authorizes each PagerDuty or Jira webhook trigger
  against durable collector instance configuration before creating work. A
  stale `scope_id`, disabled collector instance, or wrong provider kind is
  marked failed with `unauthorized_target`; the webhook payload is never used to
  create facts, root-cause claims, deployment links, or Jira/PagerDuty coupling.

## Semantic-provider execution worker

The worker moved to `semantic/` under #6781. Its runtime contract, the
default-OFF flags, the egress gate and its benchmark and regression evidence
are in [semantic/README.md](semantic/README.md).

## Extension points

- `Store` — substitute any implementation satisfying the four-method interface
  for testing or future backends.
- `Metrics` — `NewMetrics` is the OTEL implementation; a nil or recording stub
  works for isolated tests. `Service` guards all metric calls with nil checks.
- `Service.Clock` — inject a custom clock for deterministic time-based tests.

## Gotchas / invariants

- `Config.Validate` rejects active mode without `ClaimsEnabled=true` and at
  least one enabled claim-capable collector instance. The binary exits if this
  is violated.
- AWS freshness planning rejects targets that are not present in the collector
  instance `target_scopes`; provider events cannot widen configured AWS access.
- Scheduled workflow creation for Terraform-state, OCI registry,
  package-registry, hosted SBOM/attestation, AWS scheduled scans, and AWS freshness uses
  `(collector_kind, collector_instance_id, scope_id, acceptance_unit_id)` as the
  durable open-target key. If a non-terminal run already owns the same target,
  the coordinator skips duplicate work instead of creating another run.
- AWS scheduled planning filters invalid global-region pairings before work-item
  creation. This prevents guaranteed-bad claims such as
  `aws-global`/`lambda` and regional `iam` while preserving valid global
  families in `aws-global`. Inspect
  `workflow_runs.requested_scope_set.skipped_targets` for skipped tuples and
  reason values (`regional_service_aws_global`,
  `global_service_regional_region`). When every configured tuple is invalid,
  the coordinator records a completed audit-only run with those skipped targets
  and no work items.
- AWS freshness handoff claims at most 100 coalesced triggers per reconcile
  tick and uses the existing workflow work-item queue; it does not bypass
  collector claim fairness or create graph writes directly.
- AWS activation slice check (#12543). `Config.Validate` fails startup with a
  `*freshness.ServiceSliceError` when an enabled, claim-enabled `aws`
  activation's `aws:<account>:<region>:<slice>` host scope names a dedicated
  service (`secfinding.DedicatedServiceSlice`) and its `target_scopes` allow
  another one. The finding reducer reads such a shard as that one service.
  A dedicated slice whose `target_scopes` is missing or unreadable also fails,
  with an error wrapping `freshness.ErrInvalidComponentTargetScopes`.
- AWS freshness component routing (#12470,
  `service_aws_freshness_component.go`). The in-tree route stays first and
  unchanged. Only when no in-tree instance authorizes a trigger does the
  coordinator look at `collector-aws-cloud` activations: enabled,
  claim-enabled `aws` activations whose `host.sourceSystem` is `aws`, whose
  host scope id is `aws:<account>:<region>[:<slice>]` with the trigger's
  account, and whose `component_config.target_scopes` has an entry with that
  account, the trigger's service in `allowed_services`, and the trigger's region
  in `allowed_regions` (or the trigger region is `aws-global`).
  `freshness.ParseComponentTargetScopes` and `freshness.MatchComponentTarget`
  own the parse and match. Unknown service names never match but are allowed. A
  `target_scopes` block outside the strict shape makes that activation
  unroutable (counter action `route_unroutable_activation`, WARN log). With
  more than one candidate, the narrowest matching entry (fewest
  `allowed_services`) wins, then the smallest instance id (action
  `route_ambiguous`, WARN log). No candidate keeps failure class
  `unauthorized_target`.
- A component-routed trigger runs the whole activation: one webhook run per
  activation per handoff batch, planned by the extension planner with
  `TriggerKind` webhook (scope id and acceptance unit are the host scope id).
  The plan key is `freshness-` plus the bucket of
  `ESHU_WORKFLOW_COORDINATOR_AWS_FRESHNESS_MIN_INTERVAL` (default 1h, 1m to
  24h, invalid fails startup) with the instance phase offset, so an activation
  gets at most one triggered run per bucket. Admission goes through
  `createWorkflowWork` (advisory lock and open-target guard) after the hosted
  extension egress decision; a deny fails the triggers with class
  `egress_denied` and writes the governance audit event, and a tenant-grant
  denial fails them with `tenant_grant_denied`.
- A component-routed trigger is marked handed off only when its admission
  inserted the work item. Otherwise it is deferred (`MarkTriggersDeferred`,
  action `handoff_deferred`, INFO log with `reason`): if the bucket's run row
  exists (`bucket_run_exists`) it waits for the next bucket start; if not, the
  activation is open in another run (`target_open`) and it waits 60s. A store
  without the run lookup, or a failed lookup, takes the 60s wait. A failed
  admission write (`createWorkflowWork` error) also defers for 60s with reason
  `handoff_error` (WARN log, action `handoff_error_deferred`, a separate
  action so dashboards can tell a failing write from a normal deferral) and
  returns the error; the trigger is not failed. The error leaves `Run` through
  `runActiveMaintenance`, so the coordinator process exits and restarts, and
  the deferred trigger is claimed again after its `not_before` time. The in-tree route still
  marks a skipped admission handed off (`handoff_skipped`) and fails its
  triggers on an admission error (`workflow_handoff_failed`).
- `HeartbeatInterval` must be strictly less than `ClaimLeaseTTL` or
  `Validate` returns an error.
- In dark mode, `Run` skips `runActiveSteadyState` and runs `runPlanningLoop`
  inline without creating maintenance tickers; `tickerChan(nil)` remains only
  as a nil-safe guard inside `runMaintenanceLoop`.
- `Metrics.RecordReap` and `Metrics.RecordRunReconciliation` are accessed via
  interface type assertions in `recordReap` and `recordRunReconciliation`
  because `Metrics` only declares `RecordReconcile`. If the wired `Metrics`
  does not implement the broader interface the recording calls are silently
  skipped. `otelMetrics` (returned by `NewMetrics`) implements all three.
- This package only schedules families with explicit planners. Terraform-state,
  OCI registry, package registry, and AWS scheduled scans have planners today;
  other collector families remain instance-reconciled only until they define a
  bounded work unit.
- GCP freshness handoff fans out across every configured scope matching
  `(parent_scope_kind, parent_scope_id, asset_type_family, location_bucket)` and
  groups claimed triggers per resolved collector instance before planning so
  multiple triggers for one instance do not race on the same `PlanKey`/`RunID`.
- AWS and GCP freshness trigger claims stamp a `claim_expires_at` lease and a
  monotonic `claim_fencing_token`. `ReapExpiredTriggerClaims` reclaims expired
  `claimed` rows back to `queued` with `FOR UPDATE SKIP LOCKED`, and completion
  updates require matching `claim_fencing_token` so a stale coordinator cannot
  complete a reclaimed trigger.

## Related docs

- `docs/public/deployment/service-runtimes.md`
- `docs/public/reference/telemetry/index.md`
- `go/internal/workflow/README.md`
- `go/cmd/workflow-coordinator/README.md`

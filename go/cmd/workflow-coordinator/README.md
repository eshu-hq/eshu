# workflow-coordinator

## Purpose

`eshu-workflow-coordinator` reconciles the declarative set of collector
instances against the durable store and, in active mode, reaps expired
work-item claims, hands off authorized freshness triggers, plans supported
collector work, and recomputes workflow-run state. It exposes the shared
admin/status contract during its dark rollout so
operators can validate the control plane before active mode is enabled.
Trigger normalization is not part of this binary; provider-trigger truth is
still owned by source-specific components.

## Where this fits in the pipeline

```mermaid
flowchart LR
  CFG["ESHU_COLLECTOR_INSTANCES_JSON\n(declarative config)"] --> SVC["coordinator.Service"]
  SVC --> WCS["WorkflowControlStore\n(Postgres)"]
  SVC --> AUD["GovernanceAuditStore\n(Postgres)"]
  WCS --> ADM["/healthz /readyz\n/metrics /admin/status"]
```

The binary does not touch the canonical graph backend and does not call the
reducer or projector queues directly. Its only durable surface is Postgres via
`NewWorkflowControlStore`.

## Internal flow

```mermaid
flowchart TB
  A["run(ctx)\nboot OTEL + Postgres"] --> B["LoadConfig\nparse ESHU_WORKFLOW_COORDINATOR_* vars"]
  B --> C["NewMetrics\nregister OTEL instruments"]
  C --> D["NewWorkflowControlStore\nwrap Postgres connection"]
  D --> E["coordinator.Service{Config, Store, GovernanceAudit, Metrics, Logger}"]
  E --> F["NewHostedWithStatusServer\nmount /healthz /readyz /metrics /admin/status"]
  F --> G["service.Run(ctx)"]
  G --> H["startup: reconcileCollectorInstances\nthen active reap/retire/run-reconcile\nthen scheduleReconciledCollectors\n(periodic tick runs combined runReconcile)"]
  G --> I{"DeploymentMode == active?"}
  I -- yes --> J["runReapExpiredClaims\n(every ReapInterval)"]
  I -- yes --> K["runWorkflowReconciliation\n(on reconcile tick)"]
  I -- yes --> M["freshness handoff\nAWS, PagerDuty, and Jira"]
  I -- no / dark --> L["reapTicker is nil\nno reap or run-reconcile loops"]
```

## Lifecycle

1. `run` calls `NewBootstrap("workflow-coordinator")` and `NewProviders` to
   bring up OTEL tracing, metrics, and the Prometheus handler.
2. `OpenPostgresForWorkload(parent, os.Getenv, PostgresWorkloadCoordinator)`
   opens the control connection. When a role contract is configured, every
   physical connection is checked against the protected database contract
   before use.
3. `LoadConfigObserved(os.Getenv, observer)` (`LoadConfig` plus the
   producer-grant observer built from the process instruments) parses all ESHU_WORKFLOW_COORDINATOR_* and
   ESHU_COLLECTOR_INSTANCES_JSON env vars and validates the resulting `Config`.
4. `NewMetrics` registers OTEL instruments against the
   `eshu_dp_workflow_coordinator_` prefix.
5. `NewWorkflowControlStore` wraps the connection as the `Store`
   implementation. `NewGovernanceAuditStore` wraps the same Postgres
   connection through an instrumented `governance_audit` store and ensures the
   private audit sink schema exists.
6. `coordinator.Service` is wired with all dependencies, including
   Terraform-state, OCI registry (`oci/registry`), package registry,
   vulnerability installed
   advisory target readers, the `cicd/run` planner (aliased as `cicdrun`),
   `security/alert`, `sbom/attestation`, `scanner/worker` (aliased as
   `scannerworker`), `gcp`, `grafana`,
   `loki`, `jira`, `pagerduty`, `metrics`,
   `tempo`, and `extension`
   planners (Vault planning moved to `eshu-hq/eshu-collector-vault-live`),
   scheduled AWS and AWS freshness planners, plus freshness trigger stores,
   and handed to
   `NewHostedWithStatusServer`, which mounts the admin surface.
   The Go reachability reader and evidence fencer (`gomodules.Store`) report under
   the store label `go_module_repositories`. `generationRetentionSoftCutoff` reads
   `ESHU_GENERATION_RETENTION_MAX_SUPERSEDED_AGE`, the value the reducer prunes by, only
   to warn when a Go reachability rotation outgrows it (#10089).
7. `NotifyContext` installs SIGINT/SIGTERM shutdown; `Service.Run` blocks
   until the context is cancelled.

## Configuration

All variables are parsed by `LoadConfig`. See `internal/coordinator/config.go`
for the full list. Key env vars:

- ESHU_WORKFLOW_COORDINATOR_DEPLOYMENT_MODE — `dark` (default) or `active`
- ESHU_WORKFLOW_COORDINATOR_CLAIMS_ENABLED — must be `true` for active mode;
  default `false`; also accepted as ESHU_WORKFLOW_COORDINATOR_ENABLE_CLAIMS
- ESHU_WORKFLOW_COORDINATOR_RECONCILE_INTERVAL — collector-instance reconcile
  and scheduled-work planning cadence; default `30s`. One collector instance
  can widen its own scheduled-scan bucket with `scan_interval` (below); the
  global value stays the floor.
- ESHU_WORKFLOW_COORDINATOR_RUN_RECONCILE_INTERVAL — workflow-run status and
  completeness reconcile cadence; default `30s`
- ESHU_WORKFLOW_COORDINATOR_REAP_INTERVAL — expired-claim reap cadence
  (active mode only); default `20s`
- ESHU_WORKFLOW_COORDINATOR_CLAIM_LEASE_TTL — claim lease TTL; default `60s`
- ESHU_WORKFLOW_COORDINATOR_HEARTBEAT_INTERVAL — must be strictly less than
  the lease TTL; default `20s`
- ESHU_WORKFLOW_COORDINATOR_EXPIRED_CLAIM_LIMIT — max claims reaped per pass;
  default `100`
- ESHU_WORKFLOW_COORDINATOR_EXPIRED_CLAIM_REQUEUE_DELAY — visibility delay
  after reap; default `5s`
- ESHU_WORKFLOW_COORDINATOR_WORK_ITEM_RETENTION_AGE — in active mode, terminal
  `workflow_work_items` rows older than this are deleted; default `720h` (on),
  `0` turns retention off, otherwise at least `48h`
- ESHU_WORKFLOW_COORDINATOR_WORK_ITEM_RETENTION_BATCH_SIZE — rows per
  retention batch transaction; default `1000`, at most `10000`; see
  `docs/public/reference/telemetry/workflow-work-item-retention.md`
- ESHU_HOSTED_COLLECTOR_EGRESS_POLICY_JSON — optional hosted collector egress
  policy; restricted mode requires per-kind allow rules before planning
- ESHU_HOSTED_EXTENSION_EGRESS_POLICY_JSON — optional hosted extension egress
  policy; missing policy denies component-extension claim planning, restricted
  mode requires component allow rules, deny wins, and broad mode is explicit
- ESHU_WORKFLOW_COORDINATOR_TENANT_BOUNDARY_JSON — optional hosted tenant
  boundary with opaque `tenant_id`, `workspace_id`, `subject_class`, and
  `policy_revision_hash`; when set, planned work must intersect an active
  tenant scope grant before any claimable row is created
- ESHU_WORKFLOW_COORDINATOR_SCANNER_IMAGE_DISCOVERY_POLICY_JSON — revisioned
  JSON policy with explicit `disabled`, `local`, or `hosted` mode. Blank
  disables derived discovery. Local mode requires exact source scope IDs;
  hosted mode requires the tenant boundary above. A configured policy also
  requires ESHU_POSTGRES_ROLE_CONTRACT_JSON so the coordinator uses an
  attested control connection. An opted-in scanner instance must select the
  `image_unpacking` analyzer. Each pass reads at most 256 currently authorized
  canonical observations per instance; admission advances the durable cursor
  even when the page yields no new targets. The cursor partitions local and
  hosted boundaries and policy revision. Page logs report bounded counts, not
  registry or workload source names.
- ESHU_WORKFLOW_COORDINATOR_PUBLIC_ADVISORY_POLICY_JSON — explicit
  operator-managed registration policy with `expected_revision`, a higher
  `desired_revision`, and `instances`, the complete set of advisory-owned
  `vulnerability_intelligence` instance IDs. Every selected instance must
  declare `configuration.public_advisory_targets`, including an empty list
  when its public sources are removed. Each public target requires a `scope_id`
  and `max_age_seconds` from 1 through 2592000. Omitted previously owned
  instances are deactivated by the protected policy; unrelated instances keep
  their ordinary reconciliation path. The coordinator applies this policy
  before ordinary instance reconciliation and requires an attested Postgres
  control role contract. Blank disables this registration path; ordinary fact
  generations do not acquire public advisory authority.
- ESHU_COLLECTOR_INSTANCES_JSON — JSON array of collector instance objects
- ESHU_COMPONENT_QUOTA_MAX_GENERATIONS_PER_HOUR — optional uniform operator
  override for the per-component generations-per-hour claim quota (#8561);
  wins over every admitted-manifest declaration of a component planning at
  least one claims-enabled instance (#8582), blank keeps the manifests,
  and a set-but-invalid value fails startup
- ESHU_COMPONENT_QUOTA_MAX_FACTS_PER_GENERATION — optional uniform operator
  override for the per-component facts-per-generation quota (#8561); declared
  and validated today, not runtime-enforced, blank keeps the manifests
- ESHU_SEMANTIC_PROVIDER_WORKER_ENABLED — turns the egress-gated
  semantic-provider execution worker claim loop on; default `false` (no-op when
  unset)
- ESHU_SEMANTIC_PROVIDER_EXECUTION_ENABLED — explicit, default-OFF flag that
  permits real outbound provider traffic; only effective with a concrete enabled
  provider client (a future security-reviewed PR). The shipped build wires the
  no-network `semantic.DisabledProviderClient`, so egress-allowed claims still
  make no provider call and terminate as `provider_execution_not_enabled`
- ESHU_SEMANTIC_PROVIDER_WORKER_SCOPE_IDS_JSON — JSON array of queue scope ids to
  drain; required when the worker is enabled
- ESHU_SEMANTIC_PROVIDER_WORKER_LEASE_TTL — semantic claim lease TTL; default
  `1m`
- ESHU_SEMANTIC_PROVIDER_WORKER_MAX_CLAIMS_PER_PASS — max semantic jobs drained
  per scope per pass; default `32`
- ESHU_SEMANTIC_PROVIDER_WORKER_LEASE_OWNER — lease owner id for the semantic
  worker; default `svc:semantic-provider-worker`
- ESHU_SEMANTIC_EXTRACTION_POLICY_JSON — the existing semantic extraction policy
  contract; the worker re-checks egress against it at claim time and fails
  closed when it is missing

Compose exposes the optional metrics port `19469`. Helm keeps deployment mode
`dark` and claims disabled by default. The semantic-provider execution worker is
off by default and ships no live provider traffic.

### Per-instance scan interval

Every periodic scheduled planner (AWS, GCP, Terraform state, OCI registry,
package registry, vulnerability intelligence, SBOM attestation, security alert,
scanner worker, CI/CD run, Grafana, Loki, Prometheus/Mimir, Tempo, Jira,
PagerDuty, component extension) buckets its plan key by truncating the
wall clock to an interval. By default that interval is the global
`ESHU_WORKFLOW_COORDINATOR_RECONCILE_INTERVAL`. A collector instance may set
`scan_interval` inside its `configuration` object to use a wider bucket of its
own, so one heavy collector can re-plan its full scope every 12 hours while
the rest of the fleet keeps the 30-second default:

```json
[{
  "instance_id": "aws-demo-shop",
  "collector_kind": "aws",
  "mode": "continuous",
  "enabled": true,
  "claims_enabled": true,
  "configuration": {
    "scheduled_scan_enabled": true,
    "scan_interval": "12h",
    "target_scopes": [{"account_id": "123456789012", "allowed_regions": ["us-east-1"], "allowed_services": ["ec2"]}]
  }
}]
```

Rules, enforced by `Config.Validate` at startup and again at the reconcile
that reads the value:

- Unset or blank keeps today's behavior: the instance buckets on the global
  reconcile interval. A `configuration` that is valid JSON but not an object
  (for example `[]` on a generic collector) has no `scan_interval` and is
  treated as unset, not rejected.
- The value is a Go duration string (`30s`, `90m`, `12h`). Anything else
  fails startup, a number or an explicit `null` included; a key that is
  present must carry a string. A blank string is treated as unset.
- It must be at least `1s`, must not be shorter than the global reconcile
  interval, and must be an integer multiple of it (`12h` over the `30s`
  default is; `45s` is not). The reconcile ticker fires at the global rate, so
  a narrower bucket could not be visited as often as it promises, and a
  non-multiple bucket would put consecutive ticks in consecutive buckets every
  other cycle and plan scans at uneven spacing. With a multiple, each bucket
  holds exactly that many ticks and consecutive scans are planned one
  interval apart once the first partial bucket has passed.
- Buckets are phase-shifted multiples of the interval measured from Go's zero
  time, not from when the coordinator started: the coordinator derives a
  deterministic per-instance SHA-256 `phase_offset` quantized to an integer
  multiple of `reconcile_interval` in `[0, scan_interval)`, subtracts that
  phase before `time.Truncate(scan_interval)`, and adds it back. Every grid point
  the interval divides into a day shifts by the same `phase_offset` (for
  example, a `12h` instance turns over at `00:00+phase_offset` and
  `12:00+phase_offset`, a `6h` instance every 6 hours plus `phase_offset`, and
  a `30m` instance every 30 minutes plus `phase_offset`), with each bucket
  rolling over at `windowStart + scan_interval` rather than synchronizing every
  instance onto the same fixed UTC boundary (#12028). When `scan_interval <= reconcile_interval` or the instance ID is
  blank, `phase_offset` is `0`. The first bucket after a restart may be
  shorter than the configured interval. Derived-target rotation for
  package-registry, vulnerability-intelligence, and component-activation
  instances indexes the same phase-shifted bucket, so the page of targets and
  the plan key change together.
  With `derive_from_owned_packages.slot_progress` on an in-tree OSV instance the
  page follows persisted progress instead of the bucket (`owned_target_slot_progress`,
  #9776); `*postgres.WorkflowControlStore` is asserted to implement
  `coordinator.SlotProgressStore` at build time. A second assertion does the
  same for `coordinator.BaselinePlanStore`, the store method that writes the NVD
  baseline per-year plan row in the admission transaction (#10828).
  A third asserts `coordinator.CollectorInstanceProjectionRepairer`, the
  post-reconcile repair of the `collector_instances` projection (#11715).
- Freshness-triggered (webhook) planners never read this field, and
  bootstrap instances ignore it: their plan key is the fixed `bootstrap` and
  their derived-target rotation stays on the global reconcile interval. The
  value is still parsed and floor-checked at startup on a bootstrap instance,
  so a bad value fails fast, but it is not logged as an override. A
  package-registry or vulnerability-intelligence instance whose derivation
  uses `planning_mode: single_pass` is already pinned to one plan key, so
  `scan_interval` is accepted there but changes nothing.
- A wider bucket is also a wider retry window. The store skips a plan whose
  run is already `complete` or `failed`, so a scan that fails early in a `12h`
  bucket is not re-planned until the next bucket turns over, and a run that
  never reaches a terminal status (a stuck or dead-lettered work item) blocks
  the same targets in the next bucket too. Watch `workflow_runs.status` and
  `workflow_work_items.status` for that instance before assuming a quiet
  instance is healthy.

The coordinator still calls every scheduled planner on each global tick. A
widened instance produces the same plan key, and so the same run and work-item
identifiers, on every tick inside its bucket, and the store's open-target
guard admits that plan once. At startup the coordinator logs one
`workflow coordinator collector instance sets scan interval`
line per enabled, claim-enabled, non-bootstrap instance that sets the field,
with `scan_interval`, `reconcile_interval`, and `phase_offset`. The line says the value was
read and validated and is the bucket that instance's planner will use, if
its kind has one; it does not evaluate kind-specific gates (a kind with no
scheduled planner, an AWS instance with `scheduled_scan_enabled: false`, or a
`single_pass` derivation sets a bucket nothing consumes). The ground truth
for the cadence in effect is the plan-key
suffix of the run IDs the instance produces, for example
`aws:aws-demo-shop:schedule:continuous-20260520T120000Z`.

## Exported surface

This binary is a thin wiring layer. Its own identifiers are `main` and `run`
in `main.go`. All coordinator behavior lives in `internal/coordinator` and
`internal/workflow`.

The direct process contract includes `eshu-workflow-coordinator --version` and
`eshu-workflow-coordinator -v`. Both flags print the build-time version through
`buildinfo.PrintVersionFlag` before telemetry or Postgres setup begins.

## Out-of-rotation one-shot: plan-go-reachability-scope

`eshu-workflow-coordinator plan-go-reachability-scope` plans one Go repository
out of rotation (eshu-hq/eshu#10002). It wires the same config, control store,
repository reader, and fence as the reconciler, attempts exactly one plan, prints
the outcome as a JSON document on stdout, and exits. It never starts the
reconciler, the claim reaper, or any loop.

Required flags: `--instance-id`, `--repository-id` (the repository `source_key`,
for example `repository:r_efdfb126`), `--request-id` (the operator-chosen
idempotency token), `--requested-by`, `--reason`. `--dry-run` evaluates
eligibility and the fence decision and writes nothing.

Outcomes and exit codes: `planned`, `already_open`, and `dry_run` exit 0;
`not_eligible` exits 1; invocation or infrastructure failure exits 2. The same
closed outcome set is logged by `coordinator.Service.PlanGoReachabilityScopeNow`.
A re-fire under the same `--request-id` is an exact no-op reporting the existing
run. See [Go reachability operator plan](../../../docs/public/operate/go-reachability-operator-plan.md)
for the firing sequence, the slot-day table, and the do-not-fire-when-open rule.

## Dependencies

- `internal/coordinator` — `Service`, `LoadConfig`, `NewMetrics`, `Store`;
  the coordinator loop and config parsing
- `internal/coordinator/cicd/run` — concrete CI/CD run planner wiring
- `internal/coordinator/planner/component/extension` — concrete scheduler
  wiring for generic component-extension activation targets
- `internal/coordinator/planner/gcp` — concrete scheduler wiring for GCP Cloud
  Asset Inventory targets
- `internal/coordinator/planner/grafana` — concrete scheduler wiring for Grafana
  observability targets
- `internal/coordinator/planner/pagerduty` — concrete PagerDuty scheduled and
  webhook-freshness planner wiring
- `internal/coordinator/planner/jira` — concrete Jira scheduled and
  webhook-freshness planner wiring
- `internal/coordinator/security/alert` — concrete provider security-alert
  planner wiring
- `internal/coordinator/sbom/attestation` — concrete scheduler wiring for hosted
  SBOM and attestation targets
- `internal/coordinator/planner/loki` — concrete scheduler wiring for Grafana
  Loki observability targets
- `internal/coordinator/planner/prometheus` — concrete scheduler wiring for
  Prometheus and Grafana Mimir metric-metadata targets
- `internal/coordinator/planner/tempo` — concrete scheduler wiring for Grafana
  Tempo trace-signal targets
- `internal/coordinator/planner/tfstate` — concrete scheduler wiring for
  Terraform-state drift targets
- `internal/coordinator/oci/registry` — concrete scheduler wiring for OCI
  registry repository targets
- `internal/workflow` — type contracts consumed by `coordinator.Service`
- `internal/storage/postgres` — `NewWorkflowControlStore`, `NewStatusStore`;
  Postgres-backed store implementations
- `internal/storage/postgres/governance/audit` — `NewGovernanceAuditStore`
- `internal/app` — `NewHostedWithStatusServer`; hosts the service with the
  shared admin surface
- `internal/runtime` — `OpenPostgres`, `WithPrometheusHandler`; Postgres
  connection and Prometheus handler helpers
- `internal/telemetry` — `NewBootstrap`, `NewProviders`, `NewLogger`;
  OTEL bootstrap

## Telemetry

- OTEL setup: `NewBootstrap("workflow-coordinator")` + `NewProviders`
- Logger scope and component: `workflow-coordinator`
- Producer-grant decisions (#7153): `newGrantObserver` reuses the extension
  worker's `GrantTelemetry` adapter, so config loading records
  `eshu_dp_component_producer_grant_decisions_total` at the `readback` and
  `activation` stages; separate it from the worker by `service_name`
- Domain metrics from `NewMetrics` (see `internal/coordinator/README.md` for
  the full metric list)
- Admin surface: `/healthz`, `/readyz`, `/metrics`, `/admin/status` mounted by
  `NewHostedWithStatusServer`

## Operational notes

- Deployment mode `dark` is the default. The reconcile loop runs; the reap and
  run-reconciliation loops do not. Use the admin surface to confirm the binary
  is live and reconciling before enabling active mode.
- Version probes are pre-startup checks. Keep `buildinfo.PrintVersionFlag` at
  the top of `main` so deployment checks do not need database credentials.
- To enable active mode, set ESHU_WORKFLOW_COORDINATOR_DEPLOYMENT_MODE=active,
  ESHU_WORKFLOW_COORDINATOR_CLAIMS_ENABLED=true, and supply at least one
  enabled claim-capable collector instance in ESHU_COLLECTOR_INSTANCES_JSON.
  `Config.Validate` rejects active mode without these conditions.
- When `ESHU_HOSTED_COLLECTOR_EGRESS_POLICY_JSON` is set, the coordinator
  filters enabled claim-capable collector instances before scheduled or
  freshness work is planned. Denied collectors create no claimable rows and
  append validation-safe governance audit events when the private sink is
  available.
- Component-extension claim planning also requires
  `ESHU_HOSTED_EXTENSION_EGRESS_POLICY_JSON`. Missing policy or a restricted
  policy without a matching component allow rule creates no claimable rows;
  broad mode is the explicit operator opt-in. Missing or denied extension
  egress decisions append validation-safe governance audit events.
- Active mode plans Terraform-state, OCI registry, package registry,
  scanner-worker, vulnerability-intelligence installed advisory target work,
  CI/CD run target work, and opt-in scheduled AWS work today. AWS, PagerDuty,
  and Jira freshness webhooks create targeted collector work only after the
  configured `scope_id` is authorized against durable collector instances.
- The binary does not reconcile canonical graph truth. It is a control plane on
  top of `eshu-reducer` and `eshu-ingester`.
- Shutdown is signal-driven (SIGINT or SIGTERM). `NewHostedWithStatusServer`
  drains the hosted service cleanly before exit.
- `eshu_dp_workflow_coordinator_collector_instance_drift` rising in Prometheus
  or structured log warnings mean the desired and durable collector-instance
  sets disagree.

## Extension points

- `Store` — the binary wires `NewWorkflowControlStore`; any type implementing
  `coordinator.Store` can be substituted in tests or future backends.
- `Metrics` — `NewMetrics` is the production implementation; a recording stub
  works for unit testing.

## Gotchas / invariants

- Active mode without claims enabled and at least one enabled claim-capable
  collector instance fails `Config.Validate` at startup.
- Heartbeat interval must be strictly less than claim lease TTL; violated
  configurations exit with a validation error.
- The coordinator plans Terraform-state and OCI registry work in active mode,
  but it still does not permanently own claims. Claim ownership stays with the
  collectors that heartbeat and complete the claimed work items.

## Related docs

- [Service runtimes — Workflow Coordinator](../../../docs/public/deployment/service-runtimes.md#workflow-coordinator)
- [Helm deployment](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/index.md)
- [Docker Compose deployment](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md)
- `internal/coordinator/README.md`
- `internal/workflow/README.md`

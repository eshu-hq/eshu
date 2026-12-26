# Service Runtimes

Use this page when you need the deployment ownership map: which Eshu runtimes
exist, which service owns a problem, and which focused page has the detail.

For Kubernetes install steps, use
[Helm Quickstart](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/helm-quickstart.md). For local stack
choices, use [Docker Compose](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md).

## Runtime Map

| Runtime | Owns | Kubernetes shape | Detail |
| --- | --- | --- | --- |
| Schema Bootstrap | Postgres and graph schema DDL only. | `Job` | [Bootstrap runtimes](service-runtimes-bootstrap.md) |
| API | HTTP query/admin reads and the all-scopes vulnerability-suppression policy mutation. | `Deployment` | [Core runtimes](service-runtimes-core.md) |
| MCP Server | MCP HTTP/SSE or stdio transport over the query surface. | optional `Deployment` | [Core runtimes](service-runtimes-core.md) |
| Ingester | Repository sync, workspace PVC, parsing, fact emission. | `StatefulSet` | [Core runtimes](service-runtimes-core.md) |
| Webhook Listener | Verified Git and AWS freshness trigger intake. | optional `Deployment` | [Core runtimes](service-runtimes-core.md) |
| Webhook Intake Host | Authenticated satellite trigger admission and trigger-table schema ownership. | optional `Deployment` (ClusterIP only, no ingress) | [Core runtimes](service-runtimes-core.md) |
| Workflow Coordinator | Collector instance reconciliation, claim creation, expired-claim reaping. | optional `Deployment` | [Core runtimes](service-runtimes-core.md) |
| Resolution Engine | Durable queue drain, projection, retry, replay, recovery, bounded superseded-generation cleanup, package-consumption sidecar repair, hardcoded-secret side-table rebuild (#8833), and the infra read model backfill that records the marker on a fresh install, a wiped database, or a marker bump (#11196). Deployed in production as four stateless domain worker lanes plus one isolated maintenance lane. | `Deployment` (4+1 lanes) | [Resolution engine](../services/resolution-engine.md) |
| Hosted Collectors | Confluence, OCI registry, Terraform-state, AWS cloud, package-registry, SBOM, attestation, provider security-alert, PagerDuty incident-context, and Jira work-item fact intake. | optional `Deployment` | [Collector runtimes](service-runtimes-collectors.md) |
| Scanner Worker (satellite) | Claim-driven CPU-heavy and memory-heavy security analyzers that emit source facts only; execution runs from the digest-pinned scanner component images (sources removed from eshu in #9741; the images are built and attested by `eshu-hq/eshu-scanner-worker`) while the coordinator still plans `scanner_worker` claims. | optional `Deployment` | [Security Intelligence](../reference/security-intelligence.md#scanner-worker-boundary) |
| Bootstrap Index | One-shot initial indexing. | operator-run helper, not chart steady state | [Bootstrap runtimes](service-runtimes-bootstrap.md) |

The direct service binaries are the release artifacts and support `--version`
checks. Helm starts API and MCP through the `eshu` CLI wrapper; most other
workloads use direct `/usr/local/bin/eshu-*` binaries.

Before the schema Job runs, the release binary's embedded Postgres migration
inventory can be inspected with
`eshu-bootstrap-data-plane --postgres-migration-inventory`. This offline JSON
mode needs no database or graph connection and applies no DDL. It reports
`format_version: 1`, `default_variant: "full"`, and rows ordered by migration
path, with `full` before `deferred` for the same path. Each row has `path`,
`variant`, and `checksum_sha256`; deferred rows also have
`full_checksum_sha256`. Compare these with the target database's
`eshu_schema_migrations` receipts. The inventory is derived from embedded SQL
and reports checksums, not applied database state.

Deployment binaries and local Docker Compose stacks connect to Neo4j over Bolt.
Embedded NornicDB (`eshu graph start`) is not currently validated and is
deferred until an embedded graph backend is qualified.

## Health Versus Completeness

Long-running HTTP runtimes expose the shared admin surface:

- `/healthz` for process health
- `/readyz` for dependency readiness
- `/metrics` for Prometheus signals
- `/admin/status` for runtime backlog, generation, and failure state
- `/admin/replay`, `/admin/refinalize`, and
  `/admin/replay-collector-generations` only on runtimes configured with the
  recovery handler
- `/admin/retire-legacy-workloads` only on the resolution engine (reducer); see
  the [leftover retirement runbook](https://github.com/eshu-hq/eshu/blob/main/docs/internal/runbooks/legacy-workload-retirement-runbook.md)

Pod readiness gates on the migration ledger. Every Eshu runtime workload
with a `readinessProbe` probes `/readyz`, which includes the `status_schema` check
that the `eshu_schema_migrations` ledger matches the embedded migrations.
That covers the API and MCP Server Deployments as well as the writer
workloads: the ingester `StatefulSet` and the resolution-engine `Deployment`,
including every per-lane resolution-engine `Deployment` (#8242). A rollout
with a pending migration therefore holds both writers not-Ready until the
schema Job finishes, instead of running them against an older schema.

The `fact_records` 8-family LIST partition cutover (`524_fact_records_partition_cutover.sql`,
#11944 / #12927) fails closed across both bootstrap and `/readyz`: migration
`524` is never deferred and `/readyz` never falls back past it, because
post-cutover writers upsert with composite `ON CONFLICT (domain_family, fact_id)`
(`PRIMARY KEY (domain_family, fact_id)`), which raises `SQLSTATE 42P10` against
a pre-cutover heap. Populated upgrades required the online shadow backfill to
record `fact_records_partition_shadow_ready_v1` and drain
`fact_records_partition_delta` to zero rows before pausing writers and running
the atomic `524` bootstrap Job alongside post-524 service binaries; run
`ANALYZE fact_records` immediately after cutover commit so the 6 parent and 48
per-leaf extended statistics populate at once. That cutover has soaked:
migration `531` (#12920) drops the rollback heap (`eshu_partition_cutover_old`),
the staging schema (`eshu_partition_stage`), the delta and backfill side
tables, and the delta-capture function, and the shadow-backfill loop and its
`ESHU_FACT_RECORDS_PARTITION_SHADOW_BACKFILL_*` settings are deleted, so no
binary can stage a new shadow after `531`. Clusters still on a pre-`524`
unpartitioned heap must upgrade through a `524`-capable pre-`531` release
(which still includes the domain-family and shadow-backfill runners) before
upgrading to a post-`531` release. Likewise, the one-shot
`infra_resource_entities` backfill runner (`infra_resource_entities_v2`,
#12922) is retired; populated clusters upgrading from a pre-migration-`109`
release must pass through a release that runs the `infra_resource_entities_v2`
backfill (keeping `InfraInventoryReconcileRunner` and the
`infra_resource_entity_dirty_repos` fence active for rolling upgrades and
drift repair).

The one-shot `security_alert_reconciliation_keys_v1` (#12012) and
`relationship_reference_candidate_keys_v3` (#12019, #12533) sidecar backfill
runners and their `ESHU_SECURITY_ALERT_KEY_BACKFILL_*` and
`ESHU_RELATIONSHIP_REFERENCE_KEY_BACKFILL_*` settings are retired (#12922),
and readers now query both sidecars unconditionally without probing completion
markers. Clusters upgrading from a release that has not yet converged both
`security_alert_reconciliation_keys_v1` and
`relationship_reference_candidate_keys_v3` (zero `keys_version < 3` rows) must
upgrade through a pre-retirement release that still includes both runners and
wait for both markers to converge before deploying this release. At startup the
reducer runs a bounded convergence probe and logs
`event_name=retired_key_backfill.unconverged_upgrade_detected` if either sidecar
is unconverged. Operators can verify convergence before upgrading with:

```sql
-- Must return false (completed clusters short-circuit on the v1 marker row;
-- identifier-less facts derive zero key rows and never count):
SELECT CASE WHEN EXISTS (
    SELECT 1 FROM security_alert_reconciliation_key_backfill_markers
    WHERE marker_name = 'security_alert_reconciliation_keys_v1'
) THEN FALSE ELSE EXISTS (
    SELECT 1 FROM fact_records AS f
    WHERE f.fact_kind IN ('security_alert.repository_alert', 'reducer_package_consumption_correlation')
      AND f.is_tombstone = FALSE
      AND (
          (jsonb_typeof(f.payload->'repository_id') IN ('string', 'number', 'boolean') AND f.payload->>'repository_id' <> '')
          OR (jsonb_typeof(f.payload->'package_id') IN ('string', 'number', 'boolean') AND f.payload->>'package_id' <> '')
          OR (jsonb_typeof(f.payload->'cve_id') IN ('string', 'number', 'boolean') AND f.payload->>'cve_id' <> '')
          OR (jsonb_typeof(f.payload->'advisory_id') IN ('string', 'number', 'boolean') AND f.payload->>'advisory_id' <> '')
          OR (jsonb_typeof(f.payload->'cve_ids') = 'object' AND f.payload->'cve_ids' <> '{}'::jsonb)
          OR (jsonb_typeof(f.payload->'cve_ids') = 'array' AND EXISTS (
              SELECT 1 FROM jsonb_array_elements(f.payload->'cve_ids') AS elem
              WHERE jsonb_typeof(elem) = 'string' AND elem #>> '{}' <> ''))
          OR (jsonb_typeof(f.payload->'ghsa_ids') = 'object' AND f.payload->'ghsa_ids' <> '{}'::jsonb)
          OR (jsonb_typeof(f.payload->'ghsa_ids') = 'array' AND EXISTS (
              SELECT 1 FROM jsonb_array_elements(f.payload->'ghsa_ids') AS elem
              WHERE jsonb_typeof(elem) = 'string' AND elem #>> '{}' <> ''))
      )
      AND NOT EXISTS (SELECT 1 FROM security_alert_reconciliation_keys AS k WHERE k.fact_id = f.fact_id)
) END;

-- Must return false (O(1) probe on relationship_reference_candidate_keys_pre_v3_idx):
SELECT EXISTS (
    SELECT 1 FROM relationship_reference_candidate_keys WHERE keys_version < 3 LIMIT 1
);
```

Similarly, the one-shot `CloudResourceStampBackfillRunner` (`cloud_resource_owner_stamps:v1`,
#12438) has completed and is retired (#12922): cloud resource summary and
resource-type reads now prove owner-row liveness unconditionally from
`graph_node_owner.winning_row` stamps written at row-build time. Clusters
upgrading from a pre-#12438 release whose `graph_node_owner` rows still lack
liveness stamps must upgrade through a #12438-capable release (and let
`cloud_resource_owner_stamps:v1` complete) before upgrading to a release that
retires `CloudResourceStampBackfillRunner`; fresh databases and clusters
already stamped require no extra step. The `CloudResourceOriginBackfillRunner`
(`cloud_resource_origin_inputs:v1`, #12444) remains live and continues to gate
origin-inputs summary and list reads.

A green pod is not proof that indexing finished. Use the completeness routes
before treating a graph as current:

- `GET /api/v0/status/index`
- `GET /api/v0/index-status`
- `GET /api/v0/repositories/{repo_id}/coverage`

`bootstrap-index` is one-shot and does not mount the shared HTTP admin surface.

## MCP HTTP Transport Auth (Breaking Change)

Issue #5168 addressed a gap where `initialize`, `tools/list`, `ping`, and
`GET /sse` session establishment on the MCP HTTP transport were reachable
without going through any credential check — only `tools/call` was checked, and
only incidentally, through its internal re-dispatch. `GET /sse` and
`POST /mcp/message` (every JSON-RPC method) now pass through the same credential
middleware as `/api/v0/*`, backed by the same chain: `ESHU_API_KEY`, a scoped
token from `ESHU_SCOPED_TOKENS_FILE`, or an IdP-issued bearer token accepted by
`ESHU_AUTH_RESOURCE_URI`. An SSE session is also bound to the credential that
opened it — a different credential cannot post to that session's `sessionId`
(rejected with `403` before the body is decoded).

What #5168 gives you:

1. **Transport wrap.** The MCP transport routes run through the credential
   middleware instead of being mounted with none, so a presented credential is
   validated the same way the query API validates it, and SSE sessions are
   principal-bound.
2. **No-silent-open startup gate.** `ESHU_MCP_TRANSPORT=http` with no resolvable
   credential source refuses to start with an actionable error, unless
   `ESHU_MCP_ALLOW_UNAUTHENTICATED=true` is set.
3. **Fail-closed for shared-key deployments.** When `ESHU_API_KEY` is set, a
   headerless request is refused with a bare `401` that discloses no tool
   catalog or server identity.

**Headerless enforcement for scoped-token-only and OIDC-only deployments
(companion hardening #5394, shipped).** The per-request dev-mode-open branch is
now gated on the same wiring-time predicate as the startup gate — a configured
shared `ESHU_API_KEY`, `ESHU_SCOPED_TOKENS_FILE`, or `ESHU_AUTH_RESOURCE_URI` —
instead of the shared key alone. A scoped-token-only or OIDC-only deployment
therefore starts *and* denies a headerless request to a non-public route with
`401`, the same as a shared-key deployment. History: before the companion,
such a deployment started but still served headerless requests open, so the
interim guidance was to run it behind a network boundary or also set
`ESHU_API_KEY`. That workaround is no longer needed.

**Breaking change for operators running a keyless HTTP deployment.** Before
#5168, `ESHU_MCP_TRANSPORT=http` with no credential source served the MCP
transport openly (only the query API surface behind it was gated). Now, that
configuration refuses to start with an actionable error. Configure one of the
three credential sources above, or set
`ESHU_MCP_ALLOW_UNAUTHENTICATED=true` to keep the previous open behavior for
loopback/dev use only — never on a publicly reachable port. `stdio`
(`eshu mcp start`, `eshu local-host mcp-stdio`) is unaffected: it keeps its
process/filesystem trust boundary and is never gated by credential
configuration.

## Operational Defaults

- Keep the workspace PVC on the ingester only.
- Scale API and MCP for read traffic.
- Scale the resolution engine only after queue and Postgres telemetry show the
  reducer is the bottleneck.
- Keep `ESHU_REPO_DEPENDENCY_PROJECTION_WORKERS` at the backend-aware default:
  `4` for the proven NornicDB path and `1` for Neo4j compatibility. Set `1` or
  `2` on NornicDB only for a measured resource constraint. Other values fall
  back to the backend default. Fixed acceptance-unit
  sharding serializes the complete retract-then-rewrite cycle for the same
  source repository while allowing unrelated repositories to run concurrently.
  Each process appends its hostname, PID, and a boot-unique nonce to the
  configured lease-owner prefix. The default `5m` lease must exceed the `45s`
  whole-cycle deadline plus `ESHU_CANONICAL_WRITE_TIMEOUT` and a `30s` margin.
  Failed, deadline-exceeded, or ambiguous cycles retain the shard lease until
  expiry. Process shutdown that interrupts a cycle before its acceptance-unit
  transaction opened releases the lease immediately; shutdown after that
  point keeps the quarantine, because the commit outcome is unknown.
  Independent shards continue to run.
- `ESHU_REPO_DEPENDENCY_RETRACT_STATEMENT_TIMING` is retained for
  compatibility but no longer changes behavior: repo-dependency retract
  statements always run sequentially with per-statement timing logs (grouped
  DELETEs under-apply on NornicDB v1.1.11).
- Keep claim-driven collectors behind an active workflow coordinator.
- One workflow coordinator replica is the tested shape, and a second one does
  not buy throughput — the collectors do the collecting. A second replica does
  not duplicate work: scheduled-work admission takes a Postgres advisory lock
  per collector instance and compares planned targets on a tuple that ignores
  the schedule bucket, so two coordinators cannot queue the same target twice.
  That was measured for #4586 on the OCI registry scheduler; the other
  schedulers share the same admission path. Two coordinators running at
  different points in the cycle can start the next collection sooner than the
  configured interval once the previous run has finished.
- Keep scanner workers in their own Deployment or Compose service; do not move
  image unpacking, SBOM generation, source scanning, secret scanning, license
  scanning, OS package extraction, or misconfiguration analysis into the
  default reducer lane.
- Use `ServiceMonitor` only for long-running Kubernetes runtimes; schema
  bootstrap and bootstrap-index are excluded.
- Enable `ESHU_PPROF_ADDR` only on the runtime that owns the slow stage and keep
  it private.
- Keep `ESHU_REDUCER_HANDLES_ROUTE_PRESENCE_GATE_ENABLED` at its default (`true`)
  so the symbol→runtime edges (`Function-[:HANDLES_ROUTE]->Endpoint` and
  `Function-[:RUNS_IN]->Workload`) cannot drop on a cold first generation; it is
  independent of the secrets/IAM projection flag. See
  [Resolution engine](../services/resolution-engine.md) for the kill switch.
- The resolution engine bounds canonical and semantic graph writes with two
  independent permit pools (`ESHU_GRAPH_WRITE_CANONICAL_MAX_IN_FLIGHT`,
  `ESHU_GRAPH_WRITE_SEMANTIC_MAX_IN_FLIGHT`) so a slow write on one class
  cannot starve the other. Leave both unset to keep the legacy
  `ESHU_GRAPH_WRITE_MAX_IN_FLIGHT` behavior: while neither per-class var is
  set, an aggregate gate bounds the COMBINED canonical+semantic total to that
  legacy ceiling rather than doubling it. Set either per-class var only after
  evidence shows one class needs a different ceiling than the other; see
  `go/cmd/reducer/README.md` "Graph write backpressure" for the full knob
  table.
- The reducer always publishes the poison dead-letter stuck-gauge
  (`eshu_dp_poison_dead_letter_scopes`); a non-zero value means a scope has
  permanently wedged (`dead_letter` work items with no newer generation). The
  bounded auto-retry arm that re-drives them is **off by default**
  (`ESHU_POISON_LIVENESS_AUTO_RETRY_ENABLED=false`, surface-only); enable it
  only after an operator has reviewed the wedge, and tune the poll/attempt/batch
  budget via the `ESHU_POISON_LIVENESS_*` knobs documented in
  `go/cmd/reducer/README.md` "Poison dead-letter liveness".
- The #7584 activation obligation consumer and #7635 producer-activation
  consumer are **on by default**
  (`ESHU_ACTIVATION_OBLIGATION_CONSUMER_ENABLED=true`,
  `ESHU_PRODUCER_ACTIVATION_CONSUMER_ENABLED=true`, plus the sharded drift
  backstop `ESHU_RELATIONSHIP_BACKSTOP_ENABLED=true` when
  `ESHU_REDUCER_MAINTENANCE_ENABLED=true` since #11942 Stage 2B).
  The activation obligation consumer settles the obligations
  `ProjectorQueue.Ack` writes by running the partition-scoped deferred
  maintenance pass on the owed generation under the current repository catalog;
  set `ESHU_ACTIVATION_OBLIGATION_CONSUMER_ENABLED=false` to restore
  pending-until-retention behavior; see [Resolution Engine](../services/resolution-engine.md) "Activation obligations".
  Tune it with `ESHU_ACTIVATION_OBLIGATION_LEASE` (default `30m`,
  conservative interim bound until corpus-scale targeted p99 measurements prove
  the pass far below the deadline; a `work_pending` finalize shortens the lease
  to a fixed 5s requeue regardless of this value or the poll interval),
  `ESHU_ACTIVATION_OBLIGATION_POLL_INTERVAL` (default `10s`), and
  `ESHU_ACTIVATION_OBLIGATION_WORKERS` (default `1`); an unparsable or
  non-positive value falls back to its default without failing startup.
- The reducer's graph-backed gauges (`eshu_dp_edges_by_source_tool`,
  `eshu_dp_files_by_language`, `eshu_dp_graph_orphan_nodes`) are served from a
  background snapshot, so a slow graph read can never stall `/metrics` (#7062).
  `ESHU_GRAPH_GAUGE_REFRESH_INTERVAL` (default `5m`) sets how often the
  snapshot is rebuilt and `ESHU_GRAPH_GAUGE_REFRESH_TIMEOUT` (default `30s`)
  bounds each graph read. While refreshes succeed the gauges lag the graph by up
  to one interval plus one read; if they keep failing, the gauges stop
  reporting once the snapshot is three intervals old. Watch `eshu_dp_gauge_snapshot_age_seconds` and
  `eshu_dp_gauge_snapshot_refreshes_total{outcome}` for staleness.
- The reducer rebuilds the hardcoded-secret side table (`content_file_secret_lines`)
  whenever its state is not `ready` (#8833): after a migration that changes the
  derivation function, or a failed or abandoned bootstrap-index finalize. It
  polls the state every `ESHU_SECRET_LINES_REPAIR_POLL_INTERVAL` (default `30s`),
  takes the two bulk-load advisory locks without waiting, and skips while a
  bootstrap-index connection is alive. Its lock session comes from a dedicated
  one-connection pool, so while a secret-lines rebuild runs the reducer opens up
  to one more connection than `ESHU_POSTGRES_MAX_OPEN_CONNS` (see
  [Postgres tuning](../reference/postgres-tuning.md)). It is on by default;
  `ESHU_SECRET_LINES_REPAIR_ENABLED=false` is for diagnostics only. Until the
  state is `ready`, `investigate_hardcoded_secrets` reads use the legacy content
  scan. Every replica runs the loop and the locks let one rebuild at a time.
- The reducer owns the status summary writer (#7009), off by default
  (`ESHU_STATUS_SUMMARY_WRITER_ENABLED=false`). When enabled, every reducer
  replica runs the loop, but a transaction advisory lock lets exactly one
  replica compute per tick (`ESHU_STATUS_SUMMARY_WRITER_INTERVAL`, default `10s`,
  minimum `5s`) and the others count `skipped_lock`. A pass runs the status
  active-work statement, the two Terraform-state admin-evidence statements, and
  the workflow coordinator read (#8828: collector instances, work-item, run and
  completeness counts, claims, backpressure, terminal failures) on the primary and
  stores the results as three rows in `status_summary_snapshots`, each row in its
  own transaction under the same advisory lock, the active-work row first and
  the coordinator row last. A failed or slow companion row never discards an
  earlier row. Watch
  `eshu_dp_status_summary_writer_passes_total{model_key,outcome}` and
  `eshu_dp_status_summary_writer_overrun_total`. The API, MCP server, and
  ingester do not run the writer.
- Every runtime that builds a status store reads the stored summary only when
  `ESHU_STATUS_SUMMARY_READ_ENABLED=true` (default `false`); the API and MCP
  server read it inside the status snapshot transaction. The settings are
  resolved once at process start, and an invalid
  `ESHU_STATUS_SUMMARY_STALE_AFTER` stops the process from starting. A row older than `ESHU_STATUS_SUMMARY_STALE_AFTER`
  (default `33s`), a missing row or table, or a row from another statement
  version runs the live statement for the whole answer; the status payload's
  `active_work_source` object (`terraform_state_source` on the routes that
  render the Terraform-state section and `coordinator_source` on the routes that
  render the coordinator section) and
  `eshu_dp_status_summary_read_total{model_key,source,reason}` report which path
  answered. A runtime's `/metrics` scrape never falls back
  to the live statement: a stale or missing row serves the newest row that
  process can decode (a stale one included, with its true age), or an empty
  summary when it can decode none, and exports
  `eshu_runtime_status_summary_stale 1` and
  `eshu_runtime_status_summary_age_seconds`. The scrape also skips the
  Terraform-state, collector fact-evidence, and registry collector reads it
  never renders, with the reader on or off. See
  [Active Work Source](../reference/http-api/active-work-source.md).

## Resolution Engine Lane Topology (4+1)

Production Kubernetes deployments split the resolution engine into **four stateless worker lanes** and **one isolated maintenance lane** instead of scaling a single monolithic Deployment. Separating domain queue draining from background maintenance keeps per-lane Postgres connection pools bounded, lets each worker lane scale horizontally on its own queue backlog, and stops extra worker replicas from duplicating maintenance scans or competing for advisory locks.

### Canonical Worker Lanes

The four stateless worker lanes partition all 83 `fact_work_items` reducer domains (`reducer.CanonicalWorkerLanes()`) into pairwise-disjoint subsets with zero overlap against shared-projection domains (`ProjectionDomains()`) or `search_vector_build`:

| Lane | Count | `ESHU_REDUCER_CLAIM_DOMAINS` |
| --- | --- | --- |
| `reducer-vuln-impact` | 2 | `advisory_group_projection`, `supply_chain_impact` |
| `reducer-code-search` | 16 | `code_call_materialization`, `code_drifted`, `code_function_summary`, `code_import_repo_edge`, `code_interproc_evidence`, `code_taint_evidence`, `code_value_flow_refresh`, `codeowners_ownership`, `documentation_materialization`, `eshu_search_document`, `inheritance_materialization`, `rationale_materialization`, `semantic_entity_materialization`, `shell_exec_materialization`, `sql_relationship_materialization`, `submodule_pin` |
| `reducer-cloud-infra` | 44 | `aws_cloud_image_materialization`, `aws_cloud_runtime_drift`, `aws_relationship_materialization`, `aws_resource_materialization`, `azure_relationship_materialization`, `azure_resource_materialization`, `cloud_asset_resolution`, `cloud_inventory_admission`, `cloud_resource_ownership_correlation`, `cloud_security_finding_materialization`, `cloudflare_resource_materialization`, `config_state_drift`, `crossplane_satisfied_by_materialization`, `dns_record_materialization`, `ec2_block_device_kms_posture_materialization`, `ec2_instance_identity_materialization`, `ec2_instance_node_materialization`, `ec2_internet_exposure_materialization`, `ec2_uses_profile_materialization`, `gcp_iam_binding_read_model`, `gcp_relationship_materialization`, `gcp_resource_materialization`, `iam_can_assume_materialization`, `iam_can_perform_materialization`, `iam_escalation_materialization`, `iam_instance_profile_role_materialization`, `kubernetes_correlation_materialization`, `kubernetes_correlation`, `kubernetes_namespace_materialization`, `kubernetes_topology_materialization`, `kubernetes_workload_materialization`, `multi_cloud_runtime_drift`, `platform_infra_materialization`, `rds_posture_materialization`, `s3_external_principal_grant_materialization`, `s3_internet_exposure_materialization`, `s3_logs_to_materialization`, `secrets_iam_graph_projection`, `secrets_iam_trust_chain`, `security_group_cidr_materialization`, `security_group_reachability_materialization`, `security_group_rule_materialization`, `ssm_host_inventory_materialization`, `terraform_state_cloud_materialization` |
| `reducer-correlation` | 21 | `ci_cd_run_correlation`, `container_image_identity`, `data_lineage`, `deployable_unit_correlation`, `deployment_mapping`, `governance`, `incident_repository_correlation`, `incident_routing_materialization`, `observability_coverage_correlation`, `observability_coverage_materialization`, `ownership`, `package_source_correlation`, `runtime_declaration_projection`, `sbom_attestation_attachment`, `security_alert_reconciliation`, `service_catalog_correlation`, `terraform_catalog_projection`, `work_item_read_model`, `workload_cloud_relationship_materialization`, `workload_identity`, `workload_materialization` |

### Worker Lane Flags vs. Maintenance Lane Flags

Every stateless worker lane must set `ESHU_REDUCER_CLAIM_DOMAINS` to its lane's domain list, set a positive `ESHU_REDUCER_WORKERS`, and disable all four maintenance flags so the lane opens no background sweepers or extra secret-lines lock pool:

| Variable | Stateless worker lanes (4) | Isolated maintenance lane (1) |
| --- | --- | --- |
| `ESHU_REDUCER_WORKERS` | `>= 1` (tuned per lane) | `0` (maintenance-only mode; skips `fact_work_items` claims) |
| `ESHU_REDUCER_CLAIM_DOMAINS` | Exact lane slice from the table above | Unset (combining `0` with claim domains fails startup) |
| `ESHU_REDUCER_MAINTENANCE_ENABLED` | `false` | `true` |
| `ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_ENABLED` | `false` | `true` |
| `ESHU_ADVISORY_CATALOG_ROLLUP_ENABLED` | `false` | `true` |
| `ESHU_SECRET_LINES_REPAIR_ENABLED` | `false` | `true` |

Startup validation fails closed when `ESHU_REDUCER_WORKERS=0` is paired with `ESHU_REDUCER_MAINTENANCE_ENABLED=false` (which would run an idle pod) or with `ESHU_REDUCER_CLAIM_DOMAIN` / `ESHU_REDUCER_CLAIM_DOMAINS` set. In maintenance-only mode, `loadReducerBatchPrefetchDepth` returns `0`, the main queue claim loop waits directly on shutdown without issuing `Claim` or `ClaimBatch` queries, and all shared-projection, retention, liveness, winners, rollup, status-summary, and secret-lines repair runners stay active on the maintenance Deployment.

### Shared Maintenance Gate And Standby Read Routing

On the isolated maintenance lane (`ESHU_REDUCER_MAINTENANCE_ENABLED=true`,
`ESHU_REDUCER_WORKERS=0`), heavy Postgres scan and backfill loops coordinate
through one process-wide `*maintgate.Gate` (#12922 / #12934 / #12938):

- A non-blocking concurrency semaphore (`MaxConcurrent = 2`) caps concurrent
  heavy maintenance passes per reducer process; contending loops skip the tick
  (`reason="concurrency_limit"`) without blocking sibling work.
- `postgres.StableKeyFillProbe` pauses heavy passes when `pg_stat_replication`
  max `replay_lag` exceeds `60s` (`reason="replay_lag"`), when
  `pg_stat_progress_create_index` reports an active index build or reindex
  (`reason="index_build"`), or fail-closed on probe failure
  (`reason="probe_error"`). Lock-session backfill transactions also enforce
  `SET LOCAL statement_timeout = '60000ms'` (`60s`).
- Watch `eshu_dp_reducer_maintenance_gate_pauses_total{loop,reason}` (alert on
  sustained `reason="probe_error"`). Queue-liveness loops
  (`stale_generation_sweeper`, `waiting_auditor`, generation liveness, poison,
  retention, and status-summary runners) stay ungated so liveness never stalls
  behind a backfill.

Worker lanes that execute bounded heavy supply-chain reads can offload those
reads to streaming standbys with `ESHU_POSTGRES_READ_ROUTING=lsn-fenced`
(#11938 / #11953) alongside `ESHU_POSTGRES_READ_DSN` (or
`ESHU_POSTGRES_READ_MEMBERS`), `ESHU_POSTGRES_READ_LSN_WAIT_TIMEOUT` (default
`250ms`, max `500ms`), and `ESHU_POSTGRES_READ_STANDBY_STATEMENT_TIMEOUT`
(default `15s`, max `15s`). `ReadAtOrAfterLSN` falls back once to primary on
standby lag or `SQLSTATE 40001` recovery conflicts while maintenance sweeps
stay on primary; see
[PostgreSQL Read Routing](postgres-read-routing.md#lsn-fenced-standby-read-routing-for-reducer-reads).

### Per-Lane Horizontal Scaling

- Scale each worker lane's Deployment replicas independently based on its own domain queue depth (`eshu_dp_queue_depth`) and execution duration (`eshu_dp_reducer_run_duration_seconds`). For example, scale `reducer-vuln-impact` during NVD/advisory bursts or `reducer-code-search` during large repository backfills without adding replicas to unrelated domains.
- Disjoint `ESHU_REDUCER_CLAIM_DOMAINS` filters guarantee zero cross-lane domain stealing; within a lane, multiple replicas share `FOR UPDATE SKIP LOCKED` batch claiming and main-table conflict-domain lease fencing safely. Claim-path scaling (#12918 / #12919) eliminated `LOCK TABLE fact_work_items IN EXCLUSIVE MODE`, retired `fact_work_item_leases` dual-writes, moved `ESHU_REDUCER_BATCH_CLAIM_FUNNEL_ENABLED` onto the async gauge refresher, and consolidated `ClaimBatch` to single-scan/single-window execution (`#11941` physical hot/cold split DDL remains deferred per `#12844`); see [Local Performance Envelope](../reference/local-performance-envelope.md#postgres-fact-and-queue-growth-envelope).
- Size `ESHU_POSTGRES_MAX_OPEN_CONNS` per Deployment so the sum across all worker replicas plus the maintenance lane (and its dedicated 1-connection secret-lines lock pool) stays inside the Postgres `max_connections` budget.
- Keep the isolated maintenance lane at one replica for steady state; every maintenance loop is lease-guarded if a second standby replica is run during rolling upgrades.

## Route Map

| Need | Use |
| --- | --- |
| Commands, templates, and scaling notes for core services | [Core Runtime Services](service-runtimes-core.md) |
| Collector control-plane and hosted collector matrix | [Collector Runtime Services](service-runtimes-collectors.md) |
| Schema bootstrap and bootstrap-index contract | [Bootstrap Runtime Services](service-runtimes-bootstrap.md) |
| Guarded API/MCP reader fleets and reducer LSN-fenced standby routing | [PostgreSQL Read Routing](postgres-read-routing.md) |
| Postgres partitioning, queue claim, and maintenance scaling envelope | [Local Performance Envelope](../reference/local-performance-envelope.md) |
| Helm values and render-time guards | [Helm Values](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/helm-values.md) |
| Metrics, traces, logs, and status signal names | [Telemetry Overview](../reference/telemetry/index.md) |

# cmd/reducer

`cmd/reducer` builds the `eshu-reducer` binary — the long-running
`resolution-engine` runtime that drains the reducer fact-work queue,
executes domain handlers, materializes cross-domain truth, and writes
shared edges into the configured graph backend. The deployed service
identity is `resolution-engine`.

## Where this fits in the pipeline

```mermaid
flowchart LR
  Ingester["Ingester\n(fact emission)"] --> ProjQ["Projector\nqueue"]
  ProjQ --> Projector["internal/projector\n(source-local projection)"]
  Projector --> ReducerQ["Reducer queue\n(Postgres)"]
  ReducerQ --> Reducer["eshu-reducer\n(this binary)"]
  Reducer --> Graph["Graph backend\n(Neo4j / NornicDB)"]
  Reducer --> PhaseState["graph_projection_phase_state\n(Postgres)"]
  PhaseState --> SharedRunners["SharedProjectionRunner\nCodeCallProjectionRunner\nRepoDependencyProjectionRunner"]
  SharedRunners --> Graph
```

## Internal flow

```mermaid
flowchart TB
  run["run()"] --> Telemetry["telemetry.NewBootstrap\nNewProviders"]
  run --> DB["runtimecfg.OpenPostgres"]
  run --> Graph["openReducerNeo4jAdapters"]
  run --> Build["buildReducerService()"]
  Build --> Handlers["DefaultHandlers wired\n(all domain handlers)"]
  Build --> AdmissionDecisions["AdmissionDecisionWriter\n(admission_decisions)"]
  Build --> Queue["postgres.NewReducerQueue"]
  Build --> Runners["SharedProjectionRunner\nCodeCallProjectionRunner\nRepoDependencyProjectionRunner\nrepair.Repairer"]
  Build --> Retention["retention.Runner\nbounded superseded-generation cleanup"]
  Build --> OrphanSweep["orphan.Runner\nbounded zero-relationship graph cleanup"]
  Build --> ValueFlowCleanup["CodeValueFlowStaleCleanupRunner\nbounded stale evidence cleanup"]
  Build --> SearchVectorBuild["SearchVectorBuildRunner\nopt-in local search vector build"]
  Build --> CompletionFanout["CrossScopeCompletionRunner\ndurable producer-to-consumer convergence"]
  Build --> SvcObj["reducer.Service"]
  SvcObj --> AdminSurface["app.NewHostedWithStatusServer\n/healthz /readyz /metrics /admin/status"]
  AdminSurface --> RunLoop["service.Run(ctx)\nblocks until SIGINT/SIGTERM"]
```

## Startup sequence

1. `telemetry.NewBootstrap("reducer")` + `telemetry.NewProviders` — OTEL
   logger, tracer, meter, Prometheus handler.
2. `runtimecfg.OpenPostgres` — Postgres connection from ESHU_POSTGRES_DSN.
3. `postgres.NewQueueObserverStore` + `telemetry.RegisterObservableGauges`
   — queue-depth observable gauges (routed to a bounded read-only standby pool via `runtime/postgres.OpenStandbyGaugeReaderOrPrimary` when `ESHU_POSTGRES_READ_DSN` configures a distinct standby, falling back to primary otherwise; #11233).
4. `openReducerNeo4jAdapters` — opens graph-backend driver; backend is
   chosen by ESHU_GRAPH_BACKEND (default `nornicdb`). Invalid values fail
   at startup.
5. `buildReducerService` — loads all config, wires `DefaultHandlers`
   (including the Terraform config-vs-state drift adapters
   `TerraformBackendResolver`, `DriftEvidenceLoader`, and `DriftLogger`
   activated for chunk #163; the evidence loader carries the runtime
   `Tracer`, `Logger`, and `Instruments` so its four-query join opens
   `SpanReducerDriftEvidenceLoad`, surfaces decode-failure WARN logs,
   and increments
   `eshu_dp_drift_unresolved_module_calls_total` per unresolvable
   `module {}` source per the issue #169 module-aware join (a bounded
   redrive/retry for the handler's "no config repo owns this backend"
   rejection was built and removed across issue #5593's review, see
   `TerraformConfigStateDriftHandler`'s doc comment — the rejection is
   durably terminal per generation and self-heals on the next real `terraform apply`); the AWS runtime
   drift adapters `PostgresAWSCloudRuntimeDriftEvidenceLoader` and
   `PostgresAWSCloudRuntimeDriftWriter` are wired for issue #39 so
   `aws_resource` reducer intents can publish durable orphan/unmanaged
   findings after the bounded ARN join; the SBOM/attestation attachment
   writer publishes digest-subject attachment facts; the service-catalog
   correlation writer publishes repository-evidence-gated catalog correlation
   facts; the supply-chain impact writer publishes reducer-owned
   vulnerability impact facts without graph writes; the security-alert
   reconciliation writer publishes provider-alert comparison facts without
   promoting provider alert state into impact truth; and the PagerDuty
   incident-routing evidence loader plus graph writer materialize exact
   `IncidentRoutingEvidence` rows only; the RDS posture node writer stamps
   reducer-owned posture fields onto existing RDS CloudResource nodes; the EC2
   internet-exposure writer derives conservative exposed / not_exposed / unknown
   properties from EC2 posture, ENI, and security-group evidence onto existing
   EC2 `CloudResource` nodes only; the service-scoped incident evidence loader
   resolves PagerDuty provider service ids to catalog service ids through active
   exact/derived reducer correlations for the incidents service-evidence family;
   the work item graph projector (`WorkItemGraphProjector`, built in
   `read_models_wiring.go`) reads `work_items_current` winners and active
   incident URLs from Postgres and writes `WorkItem` nodes, their edges, and
   the incident `TRACKED_BY` bridge through the canonical work item edge
   writer; the documentation graph projector (`DocumentGraphProjector`) writes
   `DocumentationDocument` nodes and the `AlertRule` `DOCUMENTED_IN` bridge
   through the canonical document edge writer, after the documentation
   handler writes its `DOCUMENTS` edges (both writers are built in
   `canonical_graph_writers.go`);
   and the S3 internet-exposure writer derives
   bounded exposed / not_exposed / unknown properties from `s3_bucket_posture`
   onto existing S3 `CloudResource` nodes only; the value-flow fixpoint projector
   writes post-persist function-summary/source/graph-id findings and graph-backed
   cloud sink targets as a distinct `TAINT_FLOWS_TO` evidence source while
   reusing durable value-flow component results across reducer restarts),
   `SharedProjectionRunner`, `CodeCallProjectionRunner`,
   `RepoDependencyProjectionRunner`, `repair.Repairer`, the
   generation retention cleanup runner, the graph orphan cleanup runner, the
   value-flow stale evidence cleanup runner, the shared admission-decision
   writer for mapped reducer admission outcomes, the opt-in local
   search-vector build runner, and the
   `postgres.NewReducerQueue`.
6. `app.NewHostedWithStatusServer` — mounts the shared admin surface.
7. `signal.NotifyContext` for `os.Interrupt` / `syscall.SIGTERM`.
8. The search-document, config-state-drift, package-consumption, secret-lines repair, and (Neo4j only) id-anchor census loops start (see [Background maintenance](background-maintenance.md)). The completed supply-chain one-shot fills (stable-key, key-presence, standalone v1 owner-scope) and the fact write-stop poll were deleted in #12921; the supports backfill (`startSupportsBackfillIfEnabled`, gated on `startupCfg.winnersEnabled`) also steps the online known-exploited fill (#12366: marker `supply_chain_impact_known_exploited_fill_v1`, advisory lock `(5319, 10886)`, paused via the shared `*maintgate.Gate` on active index builds, replay lag, and concurrency limits, WAL-paced with a 30s per-step timeout) once supports are complete; the Stage 2B-1 asset-index backfill (`ESHU_SUPPLY_CHAIN_IMPACT_ASSET_INDEX_BACKFILL_ENABLED`, `BackfillRunner`) and the live asset dirty-trigger consumer still start with the Stage-2 loops. The fact write-stop gate reads on demand via `Armed` (30s TTL, no poller).
9. `service.Run(ctx)` — blocks until the context is canceled; hosted
   runtime drains in-flight work before returning. A cancel during a claim, an
   ack or a Fail is a clean stop (exit 0); a failure with a live context is fatal.

### Background maintenance

`run.go` starts the search-document and config-state-drift catch-up sweeps, the
package-consumption sidecar repair, the secret-lines side table repair (#8833),
and on Neo4j the id-anchor census (runner in `internal/reducer/maintenance`). Their
ownership, retry, and shutdown contracts are in
[Background maintenance](background-maintenance.md). Shutdown waits for the
lock-session loops with no deadline; the
[shutdown bound](background-maintenance.md#shutdown-bound) says what limits a
stalled transaction.

## Configuration reference

All env vars parsed in `config.go` and `neo4j_wiring.go`.

### Queue and retry

| Variable | Default | Purpose |
| --- | --- | --- |
| `ESHU_REDUCER_RETRY_DELAY` | `30s` | Base delay before a failed intent becomes re-claimable; the actual delay grows exponentially with attempt count (#4450) |
| `ESHU_REDUCER_MAX_ATTEMPTS` | `3` | Terminal failure threshold |
| `ESHU_REDUCER_HANDLER_TIMEOUT` | unset (no bound) | Default bound on one handler execution (Go duration, e.g. `10m`). Enforced (#10866): when the bound expires the worker is freed and the intent fails with the counting `reducer_handler_timeout` class (retried under `ESHU_REDUCER_MAX_ATTEMPTS`). Explicit `0s` disables the bound; empty means never configured. Unparsable or negative values fail startup |
| `ESHU_REDUCER_HANDLER_TIMEOUT_OVERRIDES` | unset | Per-domain handler bounds as `domain=duration,domain=duration` (e.g. `workload_materialization=10m`). Unknown domains, negative durations, and unparsable values fail startup. An override replaces the default for that domain; an explicit `domain=0s` exempts the domain, via env or direct `Service` override. No shipped default is set: keep the bound unset until per-domain p99 evidence lands (see (#10866)). Documented deploy-step floor: `code_import_repo_edge=2m`, applied only after the whole-handler p99 is read off `eshu_dp_reducer_handler_duration_seconds{domain="code_import_repo_edge"}` (the replay covers only the ownership load; see #11082); this repo does not set that value — the deploy step applies it as an env override, and no manifest in this repo sets it |
| `ESHU_REDUCER_MAX_RETRY_DELAY` | `1h` | Caps the exponential backoff term so a high attempt count cannot grow the delay unboundedly (#4450) |
| `ESHU_REDUCER_RETRY_JITTER_FRACTION` | `0.1` | Fraction of `ESHU_REDUCER_RETRY_DELAY` used as the random jitter window added on top of the backoff term, breaking same-instant retry storms (#4450); `0` disables jitter |
| `ESHU_REDUCER_WORKERS` | `NumCPU` NornicDB / `min(NumCPU,4)` Neo4j | Concurrent intent workers. Explicit `0` enables maintenance-only mode (#11939), skipping the `fact_work_items` claim/execute/ack loop while running maintenance side runners; requires `ESHU_REDUCER_MAINTENANCE_ENABLED=true` and neither `ESHU_REDUCER_CLAIM_DOMAIN` nor `ESHU_REDUCER_CLAIM_DOMAINS` set. |
| `ESHU_REDUCER_BATCH_CLAIM_SIZE` | `workers` NornicDB / `workers×4 (max 64)` Neo4j | Items per claim batch |
| `ESHU_REDUCER_CLAIM_DOMAIN` | `""` (all domains) | Restrict claims to one `Domain`; kept for older single-lane deployments |
| `ESHU_REDUCER_CLAIM_DOMAINS` | `""` (all domains) | Comma-separated `Domain` allowlist for a domain-specific reducer lane |
| `ESHU_REDUCER_MAINTENANCE_ENABLED` | `true` | Disable general maintenance side runners on a domain-restricted lane (`ESHU_REDUCER_CLAIM_DOMAINS` set) without tripping the production retention guard (#10792). Disables `GenerationRetentionRunner`, `ChangedSinceLinkRunner`, `InfraInventoryReconcileRunner`, `InfraInventoryBackfillRunner`, `ConfigArtifactWalkerRunner`, `GenerationLivenessRunner`, `PoisonLivenessRunner`, `GraphOrphanSweepRunner`, `CodeValueFlowStaleCleanupRunner`, `SearchVectorBuildRunner`, `SharedProjectionRunner`, `CodeCallProjectionRunner`, `RepoDependencyProjectionRunner`, `CodeReachabilityProjectionRunner`, `GraphProjectionPhaseRepairer`, `CollectorEvidenceSummaryMaintainer`, `CrossScopeCompletionRunner`, `ActivationObligationRunner`, `ProducerActivationRunner`, `RelationshipBackstopRunner`, `StatusSummaryWriter`, and the `run.go` general startup sweepers (`package_manifest_backfill`, `security_alert_key_backfill`, `relationship_reference_key_backfill`, `argocd_manifest_scope_index`, `relationship_maintenance_backstop`, `id_anchor_census`, `search_document_sweeper`, `config_state_drift_catchup_sweeper`, `stale_generation_sweeper`, `waiting_auditor`). Fails closed in production if `ESHU_REDUCER_CLAIM_DOMAINS` is empty. **Production invariant:** at least one reducer lane in production must keep `ESHU_REDUCER_MAINTENANCE_ENABLED=true`, otherwise generation retention, liveness sweep, poison recovery, and status-summary maintenance never run cluster-wide; disabling maintenance logs a startup `WARN`. |
| `ESHU_SECURITY_ALERT_KEY_BACKFILL_ENABLED` | `true` | Enable the #12012 bounded resumable security-alert reconciliation key backfill inside general maintenance (`ESHU_REDUCER_MAINTENANCE_ENABLED=true`). Companion knobs: `ESHU_SECURITY_ALERT_KEY_BACKFILL_FAST_POLL_INTERVAL` (`2s`), `ESHU_SECURITY_ALERT_KEY_BACKFILL_IDLE_POLL_INTERVAL` (`5m`), `ESHU_SECURITY_ALERT_KEY_BACKFILL_BATCHES_PER_PASS` (`25`), `ESHU_SECURITY_ALERT_KEY_BACKFILL_PAGE_SIZE` (`500`). |
| `ESHU_RELATIONSHIP_REFERENCE_KEY_BACKFILL_ENABLED` | `true` | Enable the #12019 bounded four-pass resumable `relationship_reference_candidate_keys` backfill inside general maintenance (`ESHU_REDUCER_MAINTENANCE_ENABLED=true`). Companion knobs: `ESHU_RELATIONSHIP_REFERENCE_KEY_BACKFILL_FAST_POLL_INTERVAL` (`2s`), `ESHU_RELATIONSHIP_REFERENCE_KEY_BACKFILL_IDLE_POLL_INTERVAL` (`5m`), `ESHU_RELATIONSHIP_REFERENCE_KEY_BACKFILL_BATCHES_PER_PASS` (`25`), `ESHU_RELATIONSHIP_REFERENCE_KEY_BACKFILL_PAGE_SIZE` (`500`). |
| `ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_ENABLED` | `true` | Wire `SupplyChainImpactWinnersMaintainer` and the supports backfill loop (#10792); set `false` on a general lane when a vulnerability lane owns them. **Production invariant:** at least one production reducer lane must keep `ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_ENABLED=true`, otherwise supply-chain impact winners reconciliation and stale-access rebuild never run cluster-wide; disabling logs a startup `WARN`. |
| `ESHU_SUPPLY_CHAIN_IMPACT_ASSET_DIRTY_TRIGGER_CONSUMER_ENABLED` | `true` (`supply_chain_impact`/winners/maintenance lanes) | Enable the multi-worker `SKIP LOCKED` + CAS `dirty_version` consumer for `supply_chain_impact_asset_dirty_triggers` (#11943 Stage 2A). Companion knobs: `ESHU_SUPPLY_CHAIN_IMPACT_ASSET_DIRTY_TRIGGER_CONSUMER_WORKERS` (`2`), `..._BATCH_SIZE` (`32`), `..._LEASE_DURATION` (`60s`), `..._POLL_INTERVAL` (`2s`), `..._BACKOFF` (`30s`). |
| `ESHU_ADVISORY_CATALOG_ROLLUP_ENABLED` | `true` | Wire `AdvisoryCatalogRollupMaintainer` (#10792); set `false` on a general lane when a vulnerability lane owns it (honored alongside `ESHU_ADVISORY_CATALOG_ROLLUP_MAINTAINER_ENABLED`). **Production invariant:** at least one production reducer lane must keep `ESHU_ADVISORY_CATALOG_ROLLUP_ENABLED=true`, otherwise advisory catalog rollup reconciliation never runs cluster-wide; disabling logs a startup `WARN`. |

Set only one claim-domain variable. The reducer fails startup when both are
present so a global legacy value cannot silently override a Helm lane allowlist.

### Claim gating

| Variable | Purpose |
| --- | --- |
| `ESHU_QUERY_PROFILE` | With ESHU_GRAPH_BACKEND=nornicdb, `local-authoritative` enables the projector drain gate |
| `ESHU_REDUCER_EXPECTED_SOURCE_LOCAL_PROJECTORS` | Semantic-entity claims wait until this many source-local projectors have published |
| `ESHU_REDUCER_SEMANTIC_ENTITY_CLAIM_LIMIT` | Optional cap on cross-scope semantic-entity claims; unset keeps the cap disabled |

### Poison dead-letter liveness (#4740)

The poison **stuck-gauge** (`eshu_dp_poison_dead_letter_scopes` / `_items` /
`_oldest_age_seconds`) is always published and needs no configuration — a
non-zero value alarms that a scope has permanently wedged (`fact_work_items`
rows stuck in `dead_letter` with no strictly-newer generation). The gauge
excludes `operator_skipped` rows (deliberate operator acknowledgement) while
keeping unacknowledged unsafe-replay classes
(`recovery.UnsafeReplayFailureClasses`) visible until investigated or skipped
(#11218). The bounded **auto-retry arm** that re-drives such rows
`dead_letter -> pending` is **off by default** (surface-only); when enabled, it
fences out `operator_skipped` and every class in
`recovery.UnsafeReplayFailureClasses` across candidate selection, lock recheck,
and update while continuing to recover safe classes and `NULL`/empty
`failure_class` rows across both stages (#11218). Enable and tune it with:

| Variable | Default | Purpose |
| --- | --- | --- |
| `ESHU_POISON_LIVENESS_AUTO_RETRY_ENABLED` | `false` | Opt into the bounded recovery arm. When `false` only the stuck-gauge runs and nothing is mutated. When `true`, skips `operator_skipped` and `recovery.UnsafeReplayFailureClasses` (#11218) |
| `ESHU_POISON_LIVENESS_POLL_INTERVAL` | `5m` | How often the arm sweeps for poison rows to re-drive |
| `ESHU_POISON_LIVENESS_MAX_RECOVER_ATTEMPTS` | `1` | Per-item recovery budget; at the ceiling the row is left `dead_letter` for the operator while the gauge keeps alarming. Each recovery gives a projector row a new row's retry allowance (3 projection failures, 48 admission waits, #11217), so with budget M the worst case per row is 3 x (1 + M) counting projection claims and 48 x (1 + M) admission waits. A non-retryable failure still dead-letters on the first claim |
| `ESHU_POISON_LIVENESS_BATCH_LIMIT` | `200` | Max poison work items re-driven per sweep |

The #7584 activation obligation consumer, #7635 producer activation consumer, and #11942 Stage 2B Option 2A sharded relationship drift backstop are **on by default**:

| Variable | Default | Purpose |
| --- | --- | --- |
| `ESHU_ACTIVATION_OBLIGATION_CONSUMER_ENABLED` | `true` | Start `obligation.Runner` with the partition-scoped `postgres.ActivationMaintainer` (`activation_obligation_wiring.go`). Requires a transactional database. On by default since the #7638 flip; set `false` to restore the old pending-until-retention behavior. |
| `ESHU_ACTIVATION_OBLIGATION_LEASE` | `30m` | How long one claim holds an obligation (arbiter-ruled #7638 item-2 interim; fits the measured 395 s full-corpus pass inside the lease-minus-a-fifth deadline). Unparsable or non-positive values fall back to the default without failing startup. Lower back only when a corpus-scale targeted pass measurement proves p99 far below the deadline. |
| `ESHU_ACTIVATION_OBLIGATION_POLL_INTERVAL` | `10s` | Wait after a cycle that claimed nothing. Unparsable or non-positive values fall back to the default without failing startup. |
| `ESHU_ACTIVATION_OBLIGATION_WORKERS` | `1` | Concurrent claim loops; workers claim through SKIP LOCKED so they never share work. Unparsable or non-positive values fall back to the default without failing startup. |
| `ESHU_PRODUCER_ACTIVATION_CONSUMER_ENABLED` | `true` | Start `producer.Runner` (`producer_activation_wiring.go`) to reopen only dependent correlation domains linked to activated producer generations (#11942 Stage 2B). Accepts `1/true/t/yes/y/on` or `0/false/f/no/n/off` (`loadBoolOrDefault`); unset or unparsable values fall back to `true` without failing startup. |
| `ESHU_RELATIONSHIP_BACKSTOP_ENABLED` | `true` | Start `backstop.Runner` (`relationship_backstop_wiring.go`) inside general maintenance (`ESHU_REDUCER_MAINTENANCE_ENABLED=true`) to sweep active repository shards and converge missing/stale/reopen-owed partitions. Accepts `true` or `false` (`strconv.ParseBool`); an unparsable value fails reducer startup. |
| `ESHU_RELATIONSHIP_BACKSTOP_SHARD_COUNT` | `16` | Deterministic `hashtext(scope_id)` shard count for `backstop.Runner`. Non-positive or unparsable values fail reducer startup. |
| `ESHU_RELATIONSHIP_BACKSTOP_WINDOW_LIMIT` | `64` | Active repository partitions scanned per shard cursor tick. Non-positive or unparsable values fail reducer startup. |
| `ESHU_RELATIONSHIP_BACKSTOP_POLL_INTERVAL` | `1m` | Delay between sharded backstop sweep cycles. Non-positive or unparsable durations fail reducer startup. |
| `ESHU_RELATIONSHIP_BACKSTOP_WORKERS` | `2` | Concurrent shard workers inside each backstop sweep. Non-positive or unparsable values fail reducer startup. |
| `ESHU_RELATIONSHIP_BACKSTOP_LEASE_TTL` | `2m` | Transient shard lease duration held only around active window work and released immediately at tick end. Non-positive or unparsable durations fail reducer startup. |

### Shared projection

Parsed by `LoadSharedProjectionConfig` in `internal/reducer`.

| Variable | Default | Purpose |
| --- | --- | --- |
| ESHU_SHARED_PROJECTION_PARTITION_COUNT | `8` | Partitions per domain |
| ESHU_SHARED_PROJECTION_BATCH_LIMIT | `100` | Intents per batch |
| ESHU_SHARED_PROJECTION_POLL_INTERVAL | `500ms` | Base poll interval |
| ESHU_SHARED_PROJECTION_LEASE_TTL | `60s` | Partition lease TTL |
| ESHU_SHARED_PROJECTION_WORKERS | `min(NumCPU,4)` | Concurrent partition workers |
| ESHU_SHARED_PROJECTION_LEASE_OWNER | `shared-projection-runner:<hostname>:<pid>:<boot-nonce>` | Per-process partition lease owner; a configured value replaces the prefix |

### Symbol→runtime presence gate (#2809, #2855)

| Variable | Default | Purpose |
| --- | --- | --- |
| `ESHU_REDUCER_HANDLES_ROUTE_PRESENCE_GATE_ENABLED` | `true` | Gate the symbol→runtime edges on their target having committed, so they cannot drop on a cold first generation: `Function-[:HANDLES_ROUTE]->Endpoint` on the target `(repo_id, path)` `:Endpoint` (#2809), and `Function-[:RUNS_IN]->Workload` on the repo having a committed `:Workload` (#2855). Set to a false value (`false`, `0`) to restore pre-gate behavior for both. |

Both gates share one presence store and this one flag — they are the same
symbol→runtime concern, published by the workload materializer. The flag is wired
independently of `ESHU_REDUCER_SECRETS_IAM_GRAPH_PROJECTION_ENABLED`: disabling
secrets/IAM never disables these gates, and this kill switch never widens the
secrets/IAM uid presence writes onto the cloud/Kubernetes materializers. A
phase-ready row whose target never materializes (a route-only repo with no
endpoint, or a repo with no workload) is drained with no edge — reported as
`terminal_no_endpoint` with its `domain` in the shared projection cycle log —
never deferred, so the backlog cannot stall.

### Code-call projection

| Variable | Default |
| --- | --- |
| `ESHU_CODE_CALL_PROJECTION_POLL_INTERVAL` | `500ms` |
| `ESHU_CODE_CALL_PROJECTION_LEASE_TTL` | `60s` |
| `ESHU_CODE_CALL_PROJECTION_BATCH_LIMIT` | `100` |
| `ESHU_CODE_CALL_PROJECTION_ACCEPTANCE_SCAN_LIMIT` | `250000` |
| `ESHU_CODE_CALL_PROJECTION_LEASE_OWNER` | `code-call-projection-runner:<hostname>:<pid>:<boot-nonce>` |
| `ESHU_CODE_CALL_PROJECTION_PARTITION_COUNT` | `8` |
| `ESHU_CODE_CALL_PROJECTION_WORKERS` | `4` |

### Repo-dependency projection

| Variable | Default |
| --- | --- |
| `ESHU_REPO_DEPENDENCY_PROJECTION_POLL_INTERVAL` | `500ms` |
| `ESHU_REPO_DEPENDENCY_PROJECTION_LEASE_TTL` | `5m` |
| `ESHU_REPO_DEPENDENCY_PROJECTION_CYCLE_TIMEOUT` | `45s` |
| `ESHU_REPO_DEPENDENCY_PROJECTION_BATCH_LIMIT` | `100` |
| `ESHU_REPO_DEPENDENCY_PROJECTION_LEASE_OWNER` | `repo-dependency-projection-runner:<hostname>:<pid>:<boot-nonce>` |
| `ESHU_REPO_DEPENDENCY_PROJECTION_WORKERS` | `4` on NornicDB; `1` on Neo4j |
| `ESHU_REPO_DEPENDENCY_RETRACT_STATEMENT_TIMING` | `false` |

Workers accept `1`, `2`, or `4`; invalid values fall back to the backend default
of `4` on NornicDB or `1` on Neo4j. See the
[`internal/reducer` safety proof](../../internal/reducer/evidence-5122-repo-dependency-safety-proof.md)
for the lock, timing, owner, and quarantine contract.

`ESHU_REPO_DEPENDENCY_RETRACT_STATEMENT_TIMING` is retained for compatibility
but no longer changes behavior. Repo-dependency retracts always execute the
`repository_relationship_edges`, `runs_on_relationships`, and
`evidence_artifacts` statements sequentially as auto-commit writes, with timing
for each role. The grouped COMMIT cancellation and ambiguity contract applies
to the subsequent canonical upsert group, not to these retract statements.

### Edge writers

| Variable | Default | Purpose |
| --- | --- | --- |
| `ESHU_CODE_CALL_EDGE_BATCH_SIZE` | `1000` | Code-call edge rows per graph write |
| `ESHU_CODE_CALL_EDGE_GROUP_BATCH_SIZE` | `1` | Code-call grouped-write batch |
| `ESHU_INHERITANCE_EDGE_GROUP_BATCH_SIZE` | `1` | Inheritance grouped-write batch |
| `ESHU_SQL_RELATIONSHIP_EDGE_GROUP_BATCH_SIZE` | `1` | SQL relationship grouped-write batch on Neo4j; NornicDB routes SQL relationship writes through one-statement autocommit because its managed-transaction path acknowledges these writes without persisting edges (#5410) |

NornicDB SQL relationship writes keep the same row batching, statement count,
retry wrapper, backpressure permits, and worker concurrency as the grouped path.
Only the driver transaction API changes. `MERGE` keeps duplicate delivery and
retry idempotent, and production already used a group size of one, so the fix
does not split a formerly atomic multi-statement SQL write.

The canonical handler edge writer is also wired into the direct-emitted
CODEOWNERS ownership domain, so `codeowners.ownership` facts can materialize
`Repository-[:DECLARES_CODEOWNER]->CodeownerTeam` without a nil adapter.

### Graph write backpressure (#3560, #3652, #4448)

| Variable | Default | Purpose |
| --- | --- | --- |
| `ESHU_GRAPH_WRITE_MAX_IN_FLIGHT` | `0` (disabled) | Legacy shared ceiling. On the reducer, this is now the fallback that sizes BOTH the canonical and semantic gates only while neither per-class env below is set — see `AggregateMaxInFlight` in `internal/graphbackpressure/backpressure.go`. It remains the projector's only graph-write knob (the projector has a single write class). |
| `ESHU_GRAPH_WRITE_CANONICAL_MAX_IN_FLIGHT` | unset (falls back to the legacy var) | Bounds the canonical/handler-edge/shared-projection/secrets-IAM/orphan-sweep/materializer permit pool independently of the semantic pool. Setting this (or the semantic var below) disables the legacy-only aggregate ceiling for the whole reducer and makes both class gates fully independent. |
| `ESHU_GRAPH_WRITE_SEMANTIC_MAX_IN_FLIGHT` | unset (falls back to the legacy var) | Bounds the semantic-entity-write permit pool independently of the canonical pool. |

`newReducerGraphWriteGate` (`graph_write_backpressure_wiring.go`) builds three
gates: `canonicalGate`, `semanticGate`, and an `aggregateGate` that is active
ONLY while neither per-class var is set. While the aggregate is active, both
classes draw a permit from it IN ADDITION to their own class gate, so the
combined canonical+semantic total in-flight stays bounded by the legacy
`ESHU_GRAPH_WRITE_MAX_IN_FLIGHT` ceiling rather than doubling to 2x that value
— an existing deployment that only ever set the legacy knob keeps an
identical total concurrency budget. Setting either per-class env disables the
aggregate and gives each class a fully independent pool, so a slow write on
one class can no longer starve the other (head-of-line blocking, issue
#4448). See `docs/public/reference/telemetry/index.md` "Graph-Write Permit
Pool Split By Class (#4448)" for the full design note and evidence.

### Repair runner

| Variable | Default |
| --- | --- |
| `ESHU_GRAPH_PROJECTION_REPAIR_POLL_INTERVAL` | `1s` |
| `ESHU_GRAPH_PROJECTION_REPAIR_BATCH_LIMIT` | `100` |
| `ESHU_GRAPH_PROJECTION_REPAIR_RETRY_DELAY` | `1m` |

### Generation retention

| Variable | Default | Purpose |
| --- | --- | --- |
| `ESHU_GENERATION_RETENTION_ENABLED` | `true` | Run the bounded superseded-generation cleanup loop beside reducer work. `false` requires an explicit local `ESHU_QUERY_PROFILE`; production/default binaries and Helm renders reject disabled retention. |
| `ESHU_GENERATION_RETENTION_POLL_INTERVAL` | `1h` | Delay between empty or failed cleanup cycles |
| `ESHU_GENERATION_RETENTION_BATCH_COOLDOWN` | `5s` | Per-pod pause between consecutive pruned retention batches so primary Postgres IO recovers (#10792); runs after releasing the partition lease so a cooling pod never stalls failover (multi-replica retention lanes interleave per pod unless single-replica/split-lane); `0` / `0s` disables; negative or unparsable fails startup |
| `ESHU_GENERATION_RETENTION_LEASE_OWNER` | `generation-retention-runner:<host>:<pid>:<nonce>` | Prefix for the single-owner `generation_retention` partition lease (#10792) |
| `ESHU_GENERATION_RETENTION_LEASE_TTL` | `5m` | TTL for the single-owner `generation_retention` partition lease (renewed at `TTL/2`, released on exit, #10792) |
| `ESHU_GENERATION_RETENTION_MIN_SUPERSEDED_GENERATIONS` | `5` | Minimum superseded generations retained per active non-vulnerability-intelligence scope after the active one (#11936) |
| `ESHU_GENERATION_RETENTION_VULN_INTEL_MIN_SUPERSEDED_GENERATIONS` | `2` | Minimum superseded generations retained per active `vulnerability_intelligence` scope after the active one (#11936) |
| `ESHU_GENERATION_RETENTION_DEACTIVATED_MAX_SUPERSEDED_AGE` | `24h` | Grace window before superseded generations of deactivated scopes (`active_generation_id IS NULL`) prune with 0 kept (#11936) |
| `ESHU_GENERATION_RETENTION_FAILED_MAX_AGE` | `168h` | Grace window before never-activated failed generations (`status = 'failed' AND activated_at IS NULL`) become eligible for cleanup (#11936) |
| `ESHU_GENERATION_RETENTION_MAX_SUPERSEDED_AGE` | `168h` | Superseded generations newer than this remain retained |
| `ESHU_GENERATION_RETENTION_HARD_MAX_SUPERSEDED_AGE` | `2160h` | Hard history ceiling (#7585): ordinary superseded history older than this is eligible even when the retained count would keep it; unset resolves to `2160h`, or to `ESHU_GENERATION_RETENTION_MAX_SUPERSEDED_AGE` when that is longer (#7611, logged once at startup); an explicit value below `ESHU_GENERATION_RETENTION_MAX_SUPERSEDED_AGE` is rejected |
| `ESHU_GENERATION_RETENTION_BATCH_GENERATION_LIMIT` | `100` | Maximum candidate generations selected per cleanup transaction |
| `ESHU_GENERATION_RETENTION_BATCH_ROW_LIMIT` | `100000` | Maximum estimated dependent rows, including content cleanup rows and changed-since ledger rows, pruned per cleanup transaction of two or more generations; a transaction of one generation may exceed it by that generation's ledger rows only (#7127) |
| `ESHU_GENERATION_RETENTION_POLICY_SCOPE` | `global` | Safe policy source recorded in retention events |
| `ESHU_GENERATION_RETENTION_POLICY_REVISION` | `global-default-v1` | Policy revision recorded with hashed scope/generation retention events |
| `ESHU_GENERATION_RETENTION_RELATIONSHIP_SWEEP_ENABLED` / `_ROW_CAP` | `false` / `100000` | Relationship retention sweep (#10823, `generation_retention_wiring.go`): removes the evidence, candidate and generation rows of relationship generations nothing keeps alive. Deletes are off by default; the read-only orphan census and `eshu_dp_relationship_retention_orphan_generations` run whenever retention runs. `_ROW_CAP` bounds the rows one pass deletes (about 170 MB of WAL per pass at the default); a capped pass re-runs after a sixth of the poll interval. See `internal/storage/postgres/retention/relationships/README.md` and the 3 AM runbook |
| `ESHU_RETENTION_CONTAINER_IMAGE_SUPPORT_DELETES_ENABLED` | `false` | Opt-in container-image support-set GC (#12152, `generation_retention_wiring.go`): removes unreferenced `container_image_identity_support_sets` and child `container_image_identity_supports` rows older than 1h and referenced by neither `active_set_id` nor `last_set_id` in bounded `<= 10,000`-row wait-free transactions. Off by default; the read-only census (`eshu_dp_retention_container_image_support_unreferenced_sets`) runs whenever retention runs. See `internal/storage/postgres/retention/containerimage/README.md` |
| `ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_ENABLED` | `false` | Opts into automated bounded online per-leaf `REINDEX INDEX CONCURRENTLY` PK bloat reclamation after the per-partition size census (`#11944` Stage 2, max 1 leaf/cycle, `lock_timeout = '0'`); accepts `strconv.ParseBool` tokens and rejects invalid values at startup |
| `ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_TIMEOUT` | `30m` | Bounds one `REINDEX INDEX CONCURRENTLY` statement and Go context timeout (positive Go duration; `<= 0` or unparsable fails startup) |
| `ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_COOLDOWN` | `24h` | Per-leaf cooldown between automated search-index PK reindex attempts (positive Go duration; `<= 0` or unparsable fails startup) |
| `ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_MIN_INDEX_BYTES` | `4294967296` | Minimum PK `IndexBytes` (`4 GiB`) required to admit a terms leaf for reindex (positive integer; `<= 0` or unparsable fails startup) |
| `ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_MAX_INDEX_BYTES` | `274877906944` | Maximum PK `IndexBytes` (`256 GiB`) operator guard; leaves above skip with `skipped_max_index_bytes` and enter cooldown without running DDL or consuming another leaf's slot (`<= 0`, unparsable, or `< _MIN_INDEX_BYTES` fails startup) |
| `ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_MIN_INDEX_BYTES_PER_ROW` | `8192` | Minimum PK `IndexBytes / EstimatedRows` (`8 KiB/row`) required to admit a non-empty terms leaf (positive integer; `<= 0` or unparsable fails startup) |
| (none) | always on | Infra read model backfill runner (`infra_inventory_backfill_wiring.go`, #11196): records the `infra_resource_entities_v2` marker on a fresh install, a wiped database, or a marker bump. It retries with backoff (30s doubling to 10m) until the marker exists, then exits; every replica runs it and the per-repository derive lock and idempotent marker insert make concurrent passes safe. The reconcile loop below returns early until the marker exists. |
| `ESHU_INFRA_INVENTORY_RECONCILE_ENABLED` / `_INTERVAL` / `_REPO_BUDGET` | `true` / `5m` / `500` | Infra read model reconcile loop (`infra_inventory_reconcile_wiring.go`): per cycle, claim up to the budget of repositories from the shared walk and re-derive drifted ones, after repairing rolling-upgrade fence marks first. Disabling it leaves fence marks unrepaired, so one write from an older binary or manual SQL keeps unscoped infra aggregate reads on the graph (`eshu_dp_infra_inventory_dirty_repos`, admin status `infra_inventory`) |
| `ESHU_STATUS_SUMMARY_WRITER_ENABLED` / `ESHU_STATUS_SUMMARY_WRITER_INTERVAL` | `false` / `10s` | Status summary writer (`status_summary_wiring.go`, #7009): every interval one replica, under a transaction advisory lock, stores the status active-work summary as one row in `status_summary_snapshots`; the other replicas skip. Off by default: no goroutine and no writer SQL. An interval below the `5s` minimum or one that does not parse fails startup |
| `ESHU_CHANGED_SINCE_LINK_ENABLED` / `_SLOTS` / `_STATEMENT_TIMEOUT` / `_POLL_INTERVAL` / `_WORKERS` / `_BACKFILL_SCOPES_PER_CYCLE` / `_MAX_ATTEMPTS` | `false` / `2` / `120s` / `5s` / `4` / `10` / `5` | Dark changed-since link domain (#7127, `generation_retention_wiring.go`): off by default, and off it builds no runner and issues no SQL. `_ENABLED` is parsed by `linksfreshnessstore.Enabled`, which the ingester and bootstrap-index share for the Ack journal (PR-3b). `_SLOTS` caps concurrent full links database-wide; `_STATEMENT_TIMEOUT` bounds one link statement (the transaction gets 30s more); `_WORKERS` scopes link at once per reducer; `_MAX_ATTEMPTS` counting failures poison an activation into a `link_poisoned` chain break. See `internal/reducer/freshness/links/README.md` |

### Graph orphan sweep

| Variable | Default | Purpose |
| --- | --- | --- |
| `ESHU_GRAPH_ORPHAN_SWEEP_ENABLED` | `true` | Run the bounded zero-relationship graph cleanup loop beside reducer work |
| `ESHU_GRAPH_ORPHAN_SWEEP_POLL_INTERVAL` | `1h` | Delay between empty or failed graph orphan sweep cycles |
| `ESHU_GRAPH_ORPHAN_SWEEP_LEASE_OWNER` | unique per process | Owner token for the single graph orphan sweep lease |
| `ESHU_GRAPH_ORPHAN_SWEEP_LEASE_TTL` | `10m` | TTL for the single graph orphan sweep lease (keep above the graph write budget plus margin, #7047) |
| `ESHU_GRAPH_ORPHAN_SWEEP_TTL` | `168h` | Minimum time a zero-relationship node marker must age before deletion |
| `ESHU_GRAPH_ORPHAN_SWEEP_BATCH_LIMIT` | `100` | Maximum nodes marked or deleted per label in one sweep cycle |
| `ESHU_GRAPH_ORPHAN_SWEEP_COUNT_LIMIT` | `10000` | Maximum nodes counted per label for the observable orphan gauge |

### Value-flow stale cleanup

| Variable | Default | Purpose |
| --- | --- | --- |
| `ESHU_CODE_VALUE_FLOW_STALE_CLEANUP_ENABLED` | `true` | Run the bounded reducer-owned cleanup loop that removes stale `CodeTaintEvidence` nodes and `TAINT_FLOWS_TO` edges from generations older than each active repository scope |
| `ESHU_CODE_VALUE_FLOW_STALE_CLEANUP_POLL_INTERVAL` | `1h` | Delay between empty or failed value-flow cleanup cycles |
| `ESHU_CODE_VALUE_FLOW_STALE_CLEANUP_LEASE_OWNER` | unique per process | Owner token for the single value-flow stale cleanup lease |
| `ESHU_CODE_VALUE_FLOW_STALE_CLEANUP_LEASE_TTL` | `10m` | TTL for the single value-flow stale cleanup lease (keep above the graph write budget plus margin, #7047) |
| `ESHU_CODE_VALUE_FLOW_STALE_CLEANUP_SCOPE_BATCH_LIMIT` | `100` | Active repository scopes scanned per cleanup cycle |
| `ESHU_CODE_VALUE_FLOW_STALE_CLEANUP_DELETE_BATCH_LIMIT` | `500` | Maximum stale evidence nodes or edges deleted per scope and evidence family in one Cypher statement |

### Semantic search vectors

| Variable | Default | Purpose |
| --- | --- | --- |
| `ESHU_SEMANTIC_PROVIDER_PROFILES_JSON` | unset | Optional governed provider profiles. A single eligible `search_documents` profile with `embedding_dimensions` can enable provider-backed vector builds when the local override is unset. |
| `ESHU_SEMANTIC_SEARCH_LOCAL_EMBEDDER` | unset | `hash` or `local_hash` force the reducer side runner to build deterministic no-network vector sidecar rows for active curated search documents; `auto_hash` does the same only when no governed `search_documents` provider profile is configured. |
| `ESHU_SEMANTIC_SEARCH_PROVIDER_PROFILE_ID` | unset | Required when more than one governed `search_documents` profile is eligible. |

`SearchVectorBuildRunner` scans active repository scopes whose
`reducer_eshu_search_document` facts do not have complete ready sidecar vector
rows, then calls the shared search-vector builder with the selected embedder.
It writes only Postgres metadata/value rows keyed by provider profile id, source
class, model id, content hash, vector index version, scope, generation, and
document id. It does not write graph truth or mark an external vector store
ready. API, MCP, and reducer must share the same selected provider profile or
local override before reads can claim vector participation.

**#4233 versioned scope readiness:** at startup the reducer seeds the
`eshu_search_document_projection_state` and `eshu_search_vector_scope_state`
tables via `postgres.SeedSearchVectorScopeState` — a one-time, idempotent
migration that counts the persisted search-index projection and records
existing non-empty vector scopes conservatively as `building`. Startup never
runs a corpus-wide exact-ready proof; the bounded scheduler verifies each
scope and CAS-publishes `ready`. Successful scope finalization counts as sweep
progress, so an upgrade with already-present vectors does not wait on the
no-progress backoff between batches. The seeder runs after schema apply and
before the SearchVectorBuildRunner starts, gated on the same condition that
wires the runner (disabled when vectors are off). The runner
uses the versioned scope-state store (`EshuSearchVectorScopeStateStore`)
instead of the retired corpus-wide `EshuSearchVectorPendingStore`, which is
retained only as the equivalence-test reference and is no longer wired into
any runtime path.

Default wiring guard: `go test ./cmd/reducer -run
TestProductionWiringConsumesCapabilityDefaults -count=1` asserts that
production config consumes capability-owned defaults instead of duplicating
them silently. It currently covers graph orphan sweep labels from
`storage/cypher.DefaultOrphanSweepLabels()` and generation retention policy from
`postgres.DefaultGenerationRetentionPolicy()`. Intentional divergence must use
an explicit tested override case with a reason.

### Terraform drift

| Variable | Default | Purpose |
| --- | --- | --- |
| `ESHU_DRIFT_PRIOR_CONFIG_DEPTH` | `10` | Number of prior repo-snapshot generations the drift loader walks to detect `removed_from_config`. `0` means use the default (10). Invalid or non-positive input falls back to `0` with a structured WARN log and the env key `failure_class=env_parse`. Parsed by `parsePriorConfigDepth` in `config.go:311` and stored in `PostgresDriftEvidenceLoader.PriorConfigDepth`. |

### Identity fact cache

| Variable | Default | Purpose |
| --- | --- | --- |
| `ESHU_IDENTITY_CACHE_MAX_BYTES` | `0` (use default 500 MiB) | Maximum in-process byte size of the cached identity fact set for `ListActiveContainerImageIdentityFacts`. Zero or unset uses the evidence-based default (500 MiB, measured from a 500k-fact shim with 2.2× headroom). Negative disables the cache entirely, returning the byte-identical uncached path. Override only to cap at a lower bound for memory-constrained deployments. |

### Cloud security findings

| Variable | Default | Purpose |
| --- | --- | --- |
| `ESHU_AWS_DELEGATED_ADMIN_ACCOUNTS` | unset (default-deny) | Comma-separated canonical 12-digit non-zero AWS account IDs authorized for delegated-admin `cloud_security_finding` admission (`delegated_admin_wiring.go`, #13074). Unset or empty quarantines all foreign-account findings as `input_invalid`; any empty or non-canonical segment fails reducer startup. |

### NornicDB knobs (narrow seam)

| Variable | Purpose |
| --- | --- |
| `ESHU_CANONICAL_WRITE_TIMEOUT` | Per-write timeout for graph writes. NornicDB defaults to `30s`; Neo4j defaults to `300s` (#7471), and only an explicit non-positive duration leaves writes unbounded |
| `ESHU_NORNICDB_CANONICAL_GROUPED_WRITES` | Enable NornicDB semantic grouped writes for conformance testing |
| `ESHU_NORNICDB_SEMANTIC_ENTITY_LABEL_BATCH_SIZES` | Override label batch sizes for NornicDB semantic entity writes |

### Profiling

| Variable | Purpose |
| --- | --- |
| `ESHU_PPROF_ADDR` | Opt-in `net/http/pprof` endpoint via `runtime.NewPprofServer`; unset disables; port-only inputs (`:6060`) bind to `127.0.0.1` |

## Exported surface

`buildReducerService` (unexported) returns a `reducer.Service` value. The
binary itself exports nothing; all domain logic is owned by
`internal/reducer`. Wiring-level adapters in `neo4j_wiring.go` expose
unexported executor adapters (`reducerNeo4jExecutor`,
`reducerCypherExecutor`) used only inside this package.

The direct process contract includes `eshu-reducer --version` and
`eshu-reducer -v`. Both flags print the build-time version through
`buildinfo.PrintVersionFlag` before telemetry, Postgres, or graph setup begins.

## Dependencies

- `internal/reducer` — `Service`, `DefaultHandlers`, all domain handler
  types, `SharedProjectionRunner`, `CodeCallProjectionRunner`,
  `RepoDependencyProjectionRunner`, `repair.Repairer`,
  `orphan.Runner`, `SearchVectorBuildRunner`
- `internal/storage/postgres` — `NewReducerQueue`, `InstrumentedDB`,
  `NewSharedIntentStore`, `NewGraphProjectionPhaseStateStore`,
  `NewGraphProjectionPhaseRepairQueueStore`, `NewGenerationRetentionStore`,
  `NewAdmissionDecisionStore`, `NewReducerGraphDrain`,
  `NewEshuSearchVectorPendingStore`, all fact/relationship stores
- `internal/storage/cypher` — `InstrumentedExecutor`, `NewEdgeWriter`,
  `NewOrphanSweepStore`
- `internal/runtime` — `OpenPostgres`, `LoadGraphBackend`, retry policy
- `internal/query` — `GraphQuery` port, `ParseQueryProfile`
- `internal/app` — `NewHostedWithStatusServer`
- `internal/telemetry` — bootstrap, providers, instruments

Graph writes flow through `storage/cypher.EdgeWriter` and
`storage/cypher.InstrumentedExecutor`, never through a raw driver.

## Telemetry

See [Operations and telemetry](OPERATIONS.md) for runtime signals and scaling guidance.

## Gotchas / invariants

See [Gotchas and invariants](OPERATIONS.md#gotchas-and-invariants) for reducer runtime constraints.

## Related docs

- [Service runtimes — Resolution Engine](../../../docs/public/deployment/service-runtimes.md#resolution-engine)
- [NornicDB tuning](../../../docs/public/reference/nornicdb-tuning.md)
- [Telemetry overview](../../../docs/public/reference/telemetry/index.md)
- `go/internal/reducer/README.md`

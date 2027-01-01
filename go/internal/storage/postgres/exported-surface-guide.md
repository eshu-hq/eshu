# storage/postgres exported surface guide

This guide keeps the package's exported store and helper inventory. Keep
`README.md` focused on package orientation; update this file when callers gain,
lose, or materially change a Postgres store, constructor, schema helper, or
reducer/query adapter.

## Exported surface

**Database interfaces**

The seven shared contracts live in `db/` (`go/internal/storage/postgres/db`);
the concrete adapters stay here.

- `db.ExecQueryer` — combined read/write adapter; accepted by all store
  constructors
- `db.Transaction` — `db.ExecQueryer` + `Commit`/`Rollback`
- `db.Beginner` — `Begin(ctx) (db.Transaction, error)`; implemented by `SQLDB`
- `db.LockedWriteBatcher` — `ExecLockedWriteBatch(ctx, db.LockedWriteBatch)`:
  one READ COMMITTED transaction (`BEGIN ISOLATION LEVEL READ COMMITTED`, a
  lock statement, a write, `COMMIT`) sent in one client flush; implemented by
  `SQLDB` over `DB.Conn` + `Raw` + `*stdlib.Conn`
  (`adapters_locked_write_batch.go`). On any error it rolls the connection back
  or discards it before the pool reuses it. A flush that fits one TCP segment
  cannot arrive in part; a partial flush (the client host dies mid-write)
  leaves the server holding the lock, state active and wait_event ClientRead,
  until the socket fails, and `idle_in_transaction_session_timeout` does not
  bound that wait. The lease batches are pinned to one segment by test in
  pgx's default `cache_statement` exec mode, for typical domain and owner
  string lengths (long keys or TLS record framing can still split the write).
  A batch needs an extended-protocol exec mode: under
  `default_query_exec_mode=simple_protocol` it fails with
  `db.ErrLockedWriteBatchUnsupported` and runs no statement.
- `SQLDB` — adapts `*sql.DB`; `SQLTx` adapts `*sql.Tx`
- `InstrumentedDB` — wraps `db.ExecQueryer` with OTEL spans and
  `eshu_dp_postgres_query_duration_seconds`. Its transactions (`Begin`) record
  the duration metric for every exec and emit no per-statement span, so writers
  that label a transaction once with `db.WithQuerySummary` and exec per batch
  (cloud DNS, Kubernetes, PagerDuty, cloud posture, Terraform catalog) emit
  none. It forwards `db.LockedWriteBatcher` (`ExecLockedWriteBatch`) to its
  inner handle and records one `postgres.exec` span per batch, with the batch's
  `db.query.summary` and, once the lock is granted, the server-measured
  `eshu.postgres.lock_wait_seconds`, plus one duration observation
  (`operation=write`) that runs through `COMMIT`. An inner handle without the
  capability, or a `simple_protocol` pgx connection, yields
  `db.ErrLockedWriteBatchUnsupported`. The relationship backstop builds its
  lease store over a plain `SQLDB`
  (`cmd/reducer/relationship_backstop_wiring.go`), so its claims and releases
  record no span and no duration metric; its shard outcomes come from
  `eshu_dp_relationship_backstop_*`.

**Fact store**

- `facts/store.FactStore` / `facts/store.NewFactStore` — `UpsertFacts`, `LoadFacts`, `ListFacts`,
  `ListFactsByKind`, `ListFactsByKindAndPayloadValue`, `ListFactsByKindForScopeGenerations` (`factload.ScopeGenerationFactKindLoader`),
  `LoadActiveCodeCallSymbolDefinitionFacts`,
  `ScopeMayHoldWorkloadCandidates`, `ListScopeWorkloadCandidateFacts`,
  `ListScopeOverlayEnvironmentFileFacts` (delegating to `serviceevidence.WorkloadCandidateStore`),
  `ListActiveRepositoryFacts`, `ListActivePackageOwnershipFacts`,
  `ListActiveCICDWorkflowImageFacts`,
  `ListCICDRunFactsForRunKeys`, `ListCICDRunFactsForScopePatch`, `CountFacts`
  (`supply/advisory.Store` owns `ListOSPackageAdvisoryTargets`, `ListSBOMComponentAdvisoryTargets`, `ListVulnerabilityChangedNames`, `ListStoredAdvisoryPackageNames`, and `SupplyChainImpactKnownExploitedFill`; `supply/suppression` owns `VulnerabilitySuppressionStore`; `supply/impact` owns `WinnersReader`, `NewAuthorizedSupplyChainImpactEvidenceLoader*`, and `PackageManifestConsumptionKeyBackfill`)
- `trustchain.EvidenceLoader.LoadSecretsIAMTrustChainEvidence` (`secret/trustchain`) — expansion drives from
  migration 495's partial index over its consumed kinds, never a
  per-generation keyset sweep. `Truncated` is true only if the last
  pass finds anchors never queried; else it expanded fully (`false`).
- `containerimage` leaf (`go/internal/storage/postgres/containerimage`) — owns
  `ContainerImageIdentity{ScopeStateStore,HeldSupportStore,ClaimedExecer,Beginner,CutoverStore}`,
  `CutoverSchemaSQL`, `Probe{IdentityEpoch,ContainerIdentityEpoch}`,
  `LoadIdentityFactsWithEpochSnapshot`, `RunningImage{SourceStore,ManifestSHA256}`,
  and `ListRunningScannerImageFactsPage`.
- `ListActiveCICDWorkflowImageFacts` — owner-bounded active Git workflow-image
  evidence for CI run correlation. It joins canonical repository IDs through
  `ingestion_scopes.partition_key`, accepts active repository and
  repository-ref scopes, excludes inactive generations and tombstones, orders
  deterministically, and uses a cap-plus-sentinel read that fails closed above
  12,000 facts.
- `serviceevidence` (`go/internal/storage/postgres/serviceevidence`) — owns
  `ServiceCatalogIDResolver`, `ErrAmbiguousCatalogService`,
  `Service{Documentation,Incident}EvidenceLoader`, `ServiceIncidentEvidenceQuery`,
  `ServiceMaterializationBeginner`, `ServiceVulnerabilityAdvisoryLoader`,
  `IncidentRoutingEvidenceLoader`, `WorkloadCandidateStore`, and
  `ECSBindingDeclarationCensusStore`.
- `AWSCloudRuntimeDriftFindingStore` /
  `NewAWSCloudRuntimeDriftFindingStore` — active-generation reads over
  `reducer_aws_cloud_runtime_drift_finding` facts for the IaC management API;
  filters must include `scope_id` or a 12-digit `account_id`, optional regions
  must use AWS region characters only, exact `arn` filters use payload equality,
  and direct list reads cap at 500 rows. `ValidAWSCloudRuntimeDriftAccountID`
  and `ValidAWSCloudRuntimeDriftRegion` export those two rules so the IaC
  handler rejects bad input with 400 before the store would fail it.
  The decoded row preserves optional read-model payload fields such as
  `management_status`, matched Terraform state/config handles, candidate
  service/environment labels, dependency paths, warning flags, missing
  evidence, and recommended action. Older facts without those fields still
  decode and let the query layer derive the current AWS drift statuses.
- `search.EshuSearchDocumentStore` / `search.NewEshuSearchDocumentStore` — active-generation
  reads over `reducer_eshu_search_document` facts for the design-430 curated
  search lane; filters must include `scope_id`, accept optional `repo_id` and
  `source_kind` predicates, and direct list reads cap at 500 rows. The decoded
  row carries the curated `searchdocs.Document`; documents stay derived
  retrieval evidence and never canonical graph truth.
- `search.EshuSearchVectorMetadataStore` / `search.NewEshuSearchVectorMetadataStore` —
  additive vector lifecycle metadata for active curated search documents, keyed
  by scope, generation, document, embedding model, and vector index version.
- `search.EshuSearchVectorValueStore` / `search.NewEshuSearchVectorValueStore` — bounded
  derived vector payload persistence for active curated search documents.
  Reads require scope, embedding model, and vector index version, join through
  `ingestion_scopes.active_generation_id`, cap pages at 500 rows, and return
  deterministic document ordering.
- `code/functions`: `functions.FunctionSummaryStore`, `functions.FunctionSourceStore`,
  `functions.FunctionGraphIDStore` (durable value-flow summary, source-port,
  and graph-UID stores), and `functions.SourceFactLoader` /
  `functions.SummaryFactLoader` (raw fact-envelope loaders).
- `code/valueflow`: `valueflow.ValueFlowFixpointComponentStore` (bounded
  solved weak-component cache converging on `component_key`),
  `valueflow.ValueFlowProgramInputStore`, `valueflow.CodeValueFlowBackfillStateStore`,
  `valueflow.CodeValueFlowCurrentGenerationStore`,
  `valueflow.ProjectedSourceEdgeStore`, and `valueflow.TaintEvidenceLoader` /
  `valueflow.InterprocEvidenceLoader`.
- `code/drifted`: `drifted.PostgresCodeDriftedEvidenceLoader` and
  `drifted.PostgresCodeDriftedFindingStore` — LSH-nominated drifted-pair
  candidate loading and active drifted finding reads.

**Queue stores**

- `ProjectorQueue` / `NewProjectorQueue` — `Claim`, `Ack`, `Heartbeat`, `Fail` (with `GoEvidenceFencer` pre-fencing active non-spared `go-reachability://` generations before nulling `active_generation_id`),
- `RetirementFencer` / `NewRetirementFencer` / `WithGoEvidenceFencer` / `GoEvidenceFencer` — phase-1 repository retirement fence with pre-tx Go-evidence fencing and under-lock recheck
  `Enqueue`; `ErrProjectorClaimRejected`
- `ReducerQueue` / `NewReducerQueue` — `Claim`, `Ack`, `Fail`, `Enqueue`
  (batch); `ErrReducerClaimRejected`
- `observer.QueueObserverStore` / `observer.NewQueueObserverStore` — queue depth, age, and
  blockage queries for the status surface
- `PostgresAWSCloudRuntimeDriftEvidenceLoader` — bounded AWS resource →
  active Terraform state → owned Terraform config join for the
  `aws_cloud_runtime_drift` reducer domain, including explicit unknown and
  ambiguous owner evidence when coverage or deterministic owner signals are
  insufficient
- `cloudevidence.PostgresCloudInventoryEvidenceLoader` (`cloud/evidence`) — bounded read of the provider
  inventory source fact kinds (`aws_resource`, `gcp_cloud_resource`,
  `azure_cloud_resource`, Cloudflare kinds) for one scope generation, mapped into the shared
  `reducer.CloudInventoryRecord` shape for the `cloud_inventory_admission`
  reducer domain
- `cloudevidence.PostgresCloudIdentityPolicyEvidenceLoader` (`cloud/evidence`) — bounded read of Azure identity
  observation facts for one scope generation, mapped into safe
  `reducer.CloudIdentityPolicyEvidenceRecord` rows. The loader keeps only
  bounded identity/role classes and keyed principal/client/object/tenant
  fingerprints, never raw principal GUIDs or assignment scopes.
- `cloudevidence.PostgresCloudTagEvidenceLoader` and
  `cloudevidence.PostgresCloudResourceChangeEvidenceLoader` (`cloud/evidence`) — bounded
  tag-fingerprint and additive Azure resource-change evidence loaders;
  `cloudevidence.RequireCloudAdmissionDrainedForScope`,
  `cloudevidence.LiveAdmissionCloudUIDsForScope`, and
  `cloudevidence.LiveEC2PostureUIDs` enforce global liveness probes for graph
  retraction.
- `clouddrift.PostgresMultiCloudRuntimeDriftEvidenceLoader` (`cloud/drift`) — bounded observed →
  active Terraform state → owned Terraform config join for the
  `multi_cloud_runtime_drift` reducer domain, keyed on canonical
  `cloud_resource_uid` so AWS, GCP, and Azure share one drift path; resolves
  every layer through `cloudinventory` without inventing a second keyspace and
  reuses the shared `tfstatebackend` config-owner resolution
- `clouddrift.TerraformDriftOverlay`, `clouddrift.ConfigStateDriftRuntimeTrigger`,
  `clouddrift.MultiCloudRuntimeDriftFindingStore`, and
  `clouddrift.TerraformConfigStateDriftFindingStore` (`cloud/drift`) — delta-overlay
  Terraform drift readers, runtime/repo-reopen config-state drift trigger, and
  active drift-finding readback stores.

**Content stores**

- `ContentStore` — batch-write access (`UpsertFileBatch`, `UpsertEntityBatch`);
  `FileContentRow`, `EntityContentRow` row shapes
- `ContentWriter` / `NewContentWriter` — writes `content_files` and
  `content_entities`. Entity-batch upserts fan out through
  `runConcurrentBatches` in `content_writer_batch.go`; the per-file batch
  loop stays serial because each file batch is preceded by a per-batch
  `delete_content_references` whose interleaving the existing tests gate.
  Auto-default concurrency is `runtime.NumCPU()` clamped to
  `contentWriterBatchConcurrencyAutoCap` (4); operators can opt up to
  `contentWriterBatchConcurrencyCap` (8) via
  `ESHU_CONTENT_WRITER_BATCH_CONCURRENCY`. The env value is resolved once in
  `NewContentWriter`, so a long-running ingester does not pick up live env
  changes mid-run; explicit overrides flow through
  `WithBatchConcurrency(int)`. The `upsert_entities` `logStage` line carries
  a `batch_concurrency` attribute so operators reading the log can
  reconcile the new wall-clock value with the per-batch
  `eshu_dp_postgres_query_duration_seconds` metric.

  Pool budgeting: peak Postgres demand is `ESHU_PROJECTOR_WORKERS *
  ESHU_CONTENT_WRITER_BATCH_CONCURRENCY` plus connections held by
  collector, status reads, and heartbeats. The auto cap of 4 reduces
  pressure relative to the prior unbounded fan-out, but does not on
  its own guarantee the product stays under the 30-connection default
  pool (`internal/runtime/data_stores.go`). Hosts with more than 7 CPUs
  (and the `local_authoritative` + NornicDB ingester wiring, which sets
  `ESHU_PROJECTOR_WORKERS = runtime.NumCPU()` uncapped) will see
  `4 * NumCPU` peak demand. When that exceeds the pool, `database/sql`
  queues new acquires rather than failing — throughput drops while the
  writer waits for a connection. Operators on high-core hosts, or
  operators raising the env knob, should raise the Postgres pool
  ceiling (the ESHU_POSTGRES_MAX_OPEN_CONNS env in
  `internal/runtime/data_stores.go`) or lower
  `ESHU_PROJECTOR_WORKERS` so the product stays inside the configured
  pool.

**Phase state**

- `GraphProjectionPhaseStateStore` / `NewGraphProjectionPhaseStateStore` / `NewTxGraphProjectionPhaseStateStore` — batched phase-state upsert; tx constructor always defers `waiting_wake` requeues until `AfterCommit`, and `NewGraphProjectionPhaseStateStore` auto-defers on `db.Transaction`
- `GraphProjectionPhaseRepairQueueStore` / `NewGraphProjectionPhaseRepairQueueStore`
  — repair queue for phase re-publish
- `NewGraphProjectionReadinessLookup` / `NewGraphProjectionReadinessPrefetch`
  — implement `gpphase.ReadinessLookup`

**Shared projection**

- `ownerstore.GraphNodeOwnerStore` / `ownerstore.NewGraphNodeOwnerStore` —
  per-uid advisory-lock and max-order-key resolver for canonical CloudResource
  and KubernetesWorkload writers.
- `ownerstore.GraphNodeOwnerBackfillStore` / `ownerstore.NewGraphNodeOwnerBackfillStore`
  — bounded, monotonic seed and durable completion marker for CloudResource
  graph rows written before the owner ledger existed.

- `SharedIntentStore` / `NewSharedIntentStore` — reads
  `shared_projection_intents` and writes shared projection intents in bounded
  multi-row batches (`intents/upsert.go`). It also exposes history
  lookups for prior acceptance-unit completion and current source-run chunk
  completion. It also owns partition lease claim and release
  (`intents/lease.go`). `ClaimPartitionLease` and
  `ReleasePartitionLease` need a database that implements
  `db.LockedWriteBatcher`; over any other handle, or over a pgx connection in
  `simple_protocol` exec mode, they fail with
  `db.ErrLockedWriteBatchUnsupported` and run nothing. Each sends one locked
  write batch: `BEGIN ISOLATION LEVEL READ COMMITTED`, the domain lock, its
  lease statement (the claim's `INSERT ... ON CONFLICT`, the release's
  `UPDATE`), and `COMMIT`, in one flush. The lease statement's snapshot starts
  after the lock is granted, so the claim's `partition_count` check sees a
  lease the previous holder committed under another count and refuses,
  and a claim holding the lock when a release asks for it commits first.
  A claim already waiting on the lock went first in the release live
  proof; PostgreSQL does not document the waiter grant order, so that is
  tested, not guaranteed. No client round trip falls inside the lock: a warm
  claim or release is one client write, holding the domain lock only while the
  server runs the lease statement and commit. That write is pinned to one TCP
  segment by test in pgx's default `cache_statement` exec mode, for typical
  domain and owner lengths (long keys or TLS framing can still split it), so in
  that mode it cannot arrive in part; a partial flush would leave the server
  holding the lock, state active and wait_event ClientRead, until the socket
  fails, a wait `idle_in_transaction_session_timeout` does not bound. The
  caller's context bounds the whole batch, `COMMIT` included, so the caller
  returns at its deadline; `ReleasePartitionLease`'s godoc says when a
  cancelled `COMMIT` aborts and when it still commits, and the caller's error
  does not say whether the release committed. The claim reports claimed only
  after its commit, and not claimed on any error. Over an `InstrumentedDB`,
  each claim and each release is one `postgres.exec` span (`db.query.summary` =
  `shared_partition_lease_claim` or `shared_partition_lease_release`) carrying
  `eshu.postgres.lock_wait_seconds`.
- `SharedIntentAcceptanceWriter` / `NewSharedIntentAcceptanceWriter` — writes
  intent acceptance rows; `NewSharedIntentAcceptanceWriterWithInstruments` adds
  metrics
- `valueflow.CodeCallIntentWriter` / `valueflow.NewCodeCallIntentWriter`
  (`code/valueflow`) — type alias for `SharedIntentAcceptanceWriter`
- `SharedProjectionAcceptanceStore` / `NewSharedProjectionAcceptanceStore`

**Status**

- `StatusStore` / `NewStatusStore` — reads scope, generation, queue, blockage,
  failure, coordinator, registry collector, and domain backlog aggregates.
  `status_queries.go` merges `fact_work_items` with pending
  `shared_projection_intents` and active `shared_projection_partition_leases`
  for domain backlog rows. Lease-only rows stay visible even after the last
  pending intent is claimed, so `/admin/status` does not report healthy while
  reducer-owned shared projection work is still becoming graph-visible and does
  not report stalled while a reducer lease is actively moving that domain.
  `status_registry.go` derives OCI and package-registry aggregate counts from
  workflow tables without reading private registry object names. With
  `StatusStore.WithClaimPlaneClient` (a `CoordinatorStatusClient`) or
  `NewInstrumentedStatusStore` / `NewInstrumentedStatusStoreFromEnv` when
  `ESHU_WORKFLOW_CLAIM_PLANE_URL` is set, the live coordinator fallback and
  these registry counts read one shared claim-plane `CoordinatorStatusSnapshot`
  per status call instead, and `ReadCoordinatorSummaryEntriesWithClient` is
  the summary writer's form of that read; a nil client keeps the core statements. The same store
  also runs the bounded Terraform-state admin queries via
  `statestore.ReadTerraformStateAdminEvidence`
  (`terraform/state/status.go`) so the admin status response carries one row
  per Terraform-state safe locator hash or Git backend-source handle plus up
  to `tfstate.MaxRecentWarnings` recent warning facts grouped by
  `warning_kind`. Git-scope unresolved-backend warnings use repo id plus
  repo-relative source path as the safe handle and do not invent a state
  locator.

**AWS pagination checkpoints**

**Decision store**

- `admissionstore.AdmissionDecisionStore` / `admissionstore.NewAdmissionDecisionStore` (`storage/postgres/admission`) — upserts
  `admission_decisions` and `admission_decision_evidence`; reads require
  domain, scope, and generation bounds before optional state/anchor filters.
  `admissionstore.AdmissionDecisionSchemaSQL` registers the schema in bootstrap as
  `007a_admission_decisions.sql`, preserving compatibility with existing
  projection decisions and reducer fact payloads.

**Hosted tenant/workspace grants**

- `tenantstore.TenantWorkspaceGrantStore` /
  `tenantstore.NewTenantWorkspaceGrantStore` — additive hosted isolation
  storage for `tenants`, `workspaces`, `tenant_scope_grants`, and
  `tenant_repository_grants`
- `tenantstore.TenantRecord`, `tenantstore.WorkspaceRecord`,
  `tenantstore.TenantScopeGrant`, `tenantstore.TenantRepositoryGrant`, and
  `tenantstore.TenantWorkspaceGrantQuery` — typed rows and bounded
  active-grant read filters for future hosted enforcement
- `IdentitySubjectStore` / `NewIdentitySubjectStore` — user-management
  schema and local identity/bootstrap credential lifecycle writes for users,
  provider configs, external identity links, local credential hashes, MFA factor
  handles, tenant memberships, roles, grants, sessions, service principals,
  service-principal role assignments, and token metadata. The schema uses opaque
  IDs, hashes, and credential handles only.

**Recovery**

- `recovery.RecoveryStore` / `recovery.NewRecoveryStore` — replays `dead_letter` and `failed`
  work items to `pending` and marks collector generation commit failures for
  source-level replay
- `collector.CollectorGenerationDeadLetterStore` /
  `collector.NewCollectorGenerationDeadLetterStore` — records commit failures before
  normal projector work items exist, reports unresolved status aggregates, and
  updates matching generations to `replay_requested` or `replayed`

**Status**

- `StatusStore` / `NewStatusStore` — scope counts, generation counts, stage
  counts, queue depth
- `auditstore.GovernanceAuditStore` / `auditstore.NewGovernanceAuditStore` —
  validation-safe hosted governance audit persistence with retry-idempotent
  `Append`, private operator-authorized bounded `List`, aggregate-only
  `Summary`, and retention-oriented `DeleteExpired`. `List` keeps an
  `event_type`, `actor_class`, `scope_class`, or `decision` outside the
  running build's registry and logs `governance audit list kept a value this
  build does not know; this pod is likely on an older build than the writer`
  at WARN, once per field per call, with `field`, `rows`, and `values`
  (distinct shape-checked tokens, sorted, comma-joined). A nil
  `Logger` means `slog.Default`; `WithLogger` sets one.
- `auditstore.GovernanceAuditEventsSchemaSQL` — idempotent DDL for the private
  `governance_audit_events` sink

**Ingestion**

- `IngestionStore` / `NewIngestionStore` — scope and generation upserts plus
  claim-fenced fact commits that re-check and lock hosted tenant grants before
  writing source facts when the claim mutation carries a tenant boundary

**Relationships & Owned Packages**

- `relationship.RelationshipStore` (`storage/postgres/relationship`) — relationship evidence facts and backfill.
- `ownedpackage.Store` (`storage/postgres/ownedpackage`) — owned-package name resolution and dependency-target iteration.
- `freshness.{RepoScopeResolver,RepositoryFreshnessStore,PageSelectionStore,RepoDependencyAcceptanceUnitGate}` (`storage/postgres/freshness`) — repository freshness, selection, scope resolution, and acceptance-unit fencing.
- `deltaunion.CompletenessStore` (`storage/postgres/deltaunion`) — ACTIVE-side delta-union completeness reads and chain union helpers.

**Workflow coordination**

- `WorkflowControlStore` / `NewWorkflowControlStore` — claim, heartbeat,
  release with lease fencing; `ErrWorkflowClaimRejected`, `ClaimSelector`,
  `ClaimMutation`, including optional hosted tenant boundary fields copied into
  claimed fact commits
- `webhookstore.WebhookTriggerStore` / `webhookstore.NewWebhookTriggerStore`
  (`go/internal/storage/postgres/webhook`) —
  `StoreTrigger`, `ClaimQueuedTriggers`, `MarkTriggersHandedOff`,
  `MarkTriggersFailed`, and `WebhookTriggerSchemaSQL`
- `awsfreshnessstore.AWSFreshnessStore` / `awsfreshnessstore.NewAWSFreshnessStore`
  (`go/internal/storage/postgres/freshness/aws`) —
  coalesced AWS Config/EventBridge freshness triggers with
  `awsfreshnessstore.AWSFreshnessSchemaSQL`; `StatusStore` also reads
  aggregate freshness trigger counts and oldest queued age for `/admin/status`
- `vulnerabilitystore.VulnerabilitySourceStateStore` /
  `vulnerabilitystore.NewVulnerabilitySourceStateStore` — durable
  OSV/NVD/KEV/EPSS source freshness, checkpoint, retry, and terminal state
  with `vulnerabilitystore.VulnerabilitySourceStateSchemaSQL`; `StatusStore`
  reads the bounded source-state rows for `/admin/status`

**Schema bootstrap**

- `BootstrapDefinitions`, `ApplyBootstrap`,
  `ApplyBootstrapWithoutContentSearchIndexes`, `EnsureContentSearchIndexes`,
  `ValidateDefinitions`, `ApplyDefinitions`, `ApplyDefinitionsWithLockTimeout`
- Per-table DDL helpers: `RelationshipSchemaSQL`,
  `SharedIntentSchemaSQL`, `SharedProjectionAcceptanceSchemaSQL`,
  `GraphProjectionPhaseStateSchemaSQL`, `GraphProjectionPhaseRepairQueueSchemaSQL`,
  `WorkflowControlSchemaSQL`, `WorkflowCoordinatorStateSchemaSQL`,
  `iacstore.IaCReachabilitySchemaSQL`, `reachabilitystore.CodeReachabilitySchemaSQL`,
  `vulnerabilitystore.VulnerabilitySourceStateSchemaSQL`,
  `tenantstore.TenantWorkspaceGrantSchemaSQL`,
  `IdentitySubjectSchemaSQL`,
  `search.EshuSearchVectorMetadataSchemaSQL`, `search.EshuSearchVectorValuesSchemaSQL`,
  `functions.FunctionSummarySchemaSQL`, `functions.FunctionSourceSchemaSQL`,
  `functions.FunctionGraphIDSchemaSQL`, `valueflow.ValueFlowFixpointComponentSchemaSQL`,
  `valueflow.CodeValueFlowBackfillStateSchemaSQL`, `valueflow.ProjectedSourceEdgeSchemaSQL`

**IaC reachability**

- `iacstore.IaCReachabilityStore` / `iacstore.NewIaCReachabilityStore` — IaC-to-workload
  reachability rows; `iacstore.IaCReachabilityRow`, `iacstore.IaCReachability`, `iacstore.IaCFinding`
- `reachabilitystore.CodeReachabilityStore` / `reachabilitystore.NewCodeReachabilityStore`
  — reducer-materialized code reachable-set rows keyed by active source
  generation; dead-code reads use `ListLatestByEntities` before falling back
  to completed shared intents.

**Freshness checks** (implement `reducer` interfaces)

- `liveness.NewAcceptedGenerationLookup` / `liveness.NewAcceptedGenerationPrefetch`
- `NewGenerationFreshnessCheck` / `NewPriorGenerationCheck` —
  `NewGenerationFreshnessCheck` reads the active pointer and the intent
  generation's lifecycle row in one statement; a pending generation, either
  before first activation or newer than the active one, returns the retryable
  `GenerationNotYetActiveError` instead
  of reporting supersession. `NewPriorGenerationCheck` reports a generation
  strictly older than the intent's in activation order
  (`ingested_at`, `generation_id`); a newer generation never counts, so the
  first-generation retract skip does not depend on queue timing. A
  missing intent row falls back to "any other generation exists".

**Terraform drift adapters** (implement reducer drift ports for chunk)

- `PostgresTerraformBackendQuery` (`tfstate_backend_canonical.go:68`) — answers
  `tfstatebackend.TerraformBackendQuery` from durable parser facts; recomputes
  each row's locator hash with `terraformstate.ScopeLocatorHash` (the
  version-agnostic join key) so the join stays aligned with the state-snapshot
  scope ID built by `scope.NewTerraformStateSnapshotScope`. Using
  `terraformstate.LocatorHash` here would silently reject every drift candidate
- `PostgresDriftEvidenceLoader` (`tfstate_drift_evidence.go:56`) — builds the
  per-address `tfconfigstate.AddressedRow` slice from four logical inputs:
  config facts, active state facts, prior-generation state facts (skipped when
  current serial is zero), and prior-config-snapshot addresses. The config and
  backend queries gate on `jsonb_array_length > 0` so files with empty parser
  buckets are not decoded. `PriorConfigDepth` (default 10, set from
  `ESHU_DRIFT_PRIOR_CONFIG_DEPTH`) controls how many prior repo-snapshot
  generations the prior-config walk covers.
  As of the loader also walks `terraform_modules` parser facts
  (`buildModulePrefixMap` in
  `tfstate_drift_evidence_module_prefix.go`) to learn which `.tf` files
  live under a `module {}` callee directory. Resources whose path matches a
  callee inherit the canonical
  `module.<name>[.module.<name>...]` prefix so their config-side address
  matches the state-side `terraform state list` shape. The prior-config walk
  builds a prefix map per prior generation before calling
  `collectPriorConfigAddresses` so module-nested `removed_from_config`
  detection stays alive even when a module block is renamed across
  generations. Local-source modules resolve; registry, git, archive, and
  cross-repo sources fall back to `added_in_state` and increment
  `eshu_dp_drift_unresolved_module_calls_total{reason}`. Module rename
  detection increments the same counter with `reason="module_renamed"` once
  per prior generation and callee path.
  Row construction is split across four sibling files:
  - `configRowFromParserEntry` (`tfstate_drift_evidence_config_row.go:22`) —
    maps one HCL-parser `terraform_resources` JSON entry to a
    `tfconfigstate.ResourceRow`; copies the flat dot-path `attributes` map and
    decodes `unknown_attributes` as `ResourceRow.UnknownAttributes`.
  - `stateRowFromCollectorPayload` (`tfstate_drift_evidence_state_row.go:29`)
    — decodes the collector's `terraform_state_resource` payload and calls
    `flattenStateAttributes` (same file, line 90) to produce a flat dot-path
    `map[string]string`. Singleton repeated blocks (e.g. `versioning`,
    `server_side_encryption_configuration`) arrive as `[]any` of length 1
    whose element is `map[string]any`; the flattener unwraps the array and
    recurses into the object so paths align with the parser's dot-path form.
    Multi-element repeated blocks (`len(typed) > 1`) hit the same first-wins
    unwrap and emit a debug-level slog record with
    `LogKeyDriftMultiElementPrefix`, `LogKeyDriftMultiElementCount`, and
    `LogKeyDriftMultiElementSource="state_flatten"` so the dropped signal is
    observable. The dot-path encoding MUST stay byte-identical to
    `ctyValueToDriftString` in
    `go/internal/parser/hcl/terraform_resource_attributes.go` so the
    classifier's value-equality check fires deterministically.
  - `loadPriorConfigAddresses` (`tfstate_drift_evidence_prior_config.go`)
    — walks the most recent `PriorConfigDepth` prior repo-snapshot generations
    for the config scope and returns the union of all declared resource
    addresses. `mergeDriftRows` sets `PreviouslyDeclaredInConfig=true` on
    state-only addresses present in this set, activating `removed_from_config`
    classification as of. Addresses outside the depth window keep
    `PreviouslyDeclaredInConfig=false` and surface as `added_in_state`. The
    walk is bounded by `listPriorConfigAddressesQuery`'s `LIMIT` so cost
    stays proportional to depth. It builds one prior-generation module-prefix
    map per generation returned by the bounded walk.
  - `buildModulePrefixMap` (`tfstate_drift_evidence_module_prefix.go`) —
    walks `terraform_modules` facts in the same `(scope_id, generation_id)`
    and returns a callee-directory to module-prefix map keyed by
    forward-slash paths. Uses `path.Clean` (NOT `path/filepath.Clean`)
    because the inputs are Postgres-stored strings, not live filesystem
    paths. Bounds the chain at `maxModulePrefixDepth = 10` (hard-coded
    const, no env knob) and breaks cycles with a per-expansion visited
    set. Multiple distinct callers of the same callee produce a slice of
    prefix strings; the loader's emission loop fans out to one
    `ResourceRow` per prefix.
- `IngestionStore.EnqueueConfigStateDriftIntents` (`drift_enqueue.go:61`) —
  Phase 3.5 trigger that enqueues one `config_state_drift` reducer intent per
  active `state_snapshot:*` scope after bootstrap Phase 3 finishes. It records
  `eshu_dp_correlation_drift_intents_enqueued_total` with the number of intents
  attempted so operators can compare queue trigger volume with downstream drift
  admission volume.

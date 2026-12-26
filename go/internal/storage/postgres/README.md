# storage/postgres

`storage/postgres` owns Eshu's relational persistence layer: facts, queue state,
content store, status, recovery data, projection and admission decisions,
webhook refresh triggers, shared projection intents, AWS scan status, and
workflow coordination tables. It is the single durable source of truth for
pipeline state that projector, reducer, ingester, collectors, and the API
surface all share.

## Where this fits in the pipeline

```mermaid
flowchart LR
  A["Ingester\n(collector + parser)"] -->|UpsertFacts| B["postgres.FactStore\n(fact_records)"]
  B -->|Enqueue| C["postgres.ProjectorQueue\n(fact_work_items stage=projector)"]
  C -->|Claim| D["internal/projector\nService.Run"]
  D -->|Ack| C
  D -->|Enqueue intents| E["postgres.ReducerQueue\n(fact_work_items stage=reducer)"]
  E -->|Claim| F["internal/reducer\nService.Run"]
  D -->|WriteContent| G["postgres.ContentWriter\ncontent_files, content_entities,\nrepository_refs"]
  D -->|Publish phases| H["postgres.GraphProjectionPhaseStateStore\n(graph_projection_phase_state)"]
  H -->|ReadinessLookup| F
  I["decisionsstore.DecisionStore\n(projection_decisions)"] -->|ListDecisions| AQ["internal/query/admin\ndecision reads"]
  F -->|WriteAdmissionDecisions| I2["admissionstore.AdmissionDecisionStore\n(admission_decisions)"]
  F -->|WriteIntents| J["postgres.SharedIntentStore\n(shared_projection_intents)"]
  J -->|ReadBacklog| K["postgres.StatusStore\n/admin/status domain backlog"]
  J -->|ClaimPartitions| L["shared_projection_partition_leases\nactive reducers"]
  L -->|ReadActiveLeases| K
```

## Internal flow

```mermaid
flowchart TB
  A["ExecQueryer / SQLDB"] --> B["InstrumentedDB\n(optional OTEL wrapper)"]
  B --> C{"store type"}
  C --> D["FactStore\nUpsertFacts / LoadFacts\nbatched INSERT 500 rows"]
  C --> E["ProjectorQueue\nClaim / Ack / Heartbeat / Fail\nFOR UPDATE SKIP LOCKED"]
  C --> F["ReducerQueue\nClaim / Ack / Fail\nFOR UPDATE SKIP LOCKED"]
  C --> G["ContentWriter\ncontent_files / content_entities"]
  C --> H["GraphProjectionPhaseStateStore\ngraph_projection_phase_state\nbatched INSERT"]
  C --> I["SharedIntentStore\nshared_projection_intents\n+ SharedIntentAcceptanceWriter"]
  C --> J["decisionsstore.DecisionStore + admissionstore.AdmissionDecisionStore\nprojection and admission decisions"]
  C --> K["RecoveryStore\nreplay/count dead_letter / failed\nwork items + collector generation DLQ/status"]
  C --> L["WorkflowControlStore\nworkflow coordinator\nclaim lease fencing"]
  C --> M["auditstore.GovernanceAuditStore\ngovernance_audit_events\nprivate bounded audit sink"]
  C --> N["IncidentFreshnessStore\nincident_freshness_triggers\nFOR UPDATE SKIP LOCKED"]
  E --> O["Beginner.Begin\natomic ack transaction:\nlocal lock_timeout → update scope → mark owned work succeeded → supersede obsolete terminal → supersede active → activate"]
```

## Lifecycle / workflow

The detailed lifecycle contract lives in
[`lifecycle-and-workflow-guide.md`](lifecycle-and-workflow-guide.md). Keep that
guide current when changing bootstrap DDL ordering, fact persistence, projector
or reducer queue behavior, workflow fencing, graph projection phase state,
webhook triggers, AWS scan status, or runtime drift evidence loading.

How retired, removed, tombstoned, and superseded evidence is kept out of
active-generation reads — the candidate-case matrix, the two retirement
mechanisms, and the index/pointer-bounded retraction shape — is documented in
[`retirement-proof-matrix.md`](retirement-proof-matrix.md) and proven by
`proof_domain_retirement_test.go` here plus `retirement_retract_proof_test.go`
in `internal/reducer`. Operator retirement also removes the repository's derived
scopes and refuses a scan still in flight:
[`derived-scope-retirement.md`](derived-scope-retirement.md) (#10054).
`ReconcileCollectorInstances` writes the typed `extension_hosted` and scan
interval projection of each configuration, `ReconcilePublicAdvisoryRegistrations`
sends the same projection for migration 368's protected reconcile, and
`RepairCollectorInstanceProjections` repairs rows another writer left stale (and counts the acknowledged disabled rows the acknowledgements reader still refuses), and `BackfillCollectorInstanceProjections` runs that sweep as the owner role from `bootstrap-data-plane`, failing closed on fence-suppressed rows (#11755), so `NewProjectedTerminalFailureAckStore` never needs `configuration`:
[`terminal-failure-acknowledgement.md`](terminal-failure-acknowledgement.md).

High-signal invariants for this package:

- Bootstrap DDL is idempotent and ordered through `BootstrapDefinitions`.
- `TestDDLMigrationParity` (`ddl_migration_parity_test.go`) scans non-test Go
  DDL string literals and requires every declared table, column, index, named
  constraint, trigger, function, sequence, view, type, and domain to appear in
  a numbered `migrations/*.sql` file (unreadable dynamic DDL must be listed in
  `ddlParityDynamicDDL`). Keep Go `EnsureSchema` DDL in lockstep with
  `migrations/*.sql`.
- Cold-bootstrap content search indexing (`content_substring_index_state`)
  defers the four trigram GIN indexes during cold bootstrap until projection
  drains, then builds, `ANALYZE`s, verifies catalog shape, and publishes `ready`.
- Fact writes batch at 500 rows, deduplicate `fact_id` per batch, strip JSONB
  control bytes (`sanitizeJSONB`), record `delta_incremental` on
  `scope_generations.payload` JSONB for incremental deltas, and skip unchanged
  pending/active generations. `FactStore.ListFactsByKindForScopeGenerations` (#13036, `generation_pair_facts.go`) implements `factload.ScopeGenerationFactKindLoader` via one `UNNEST ... WITH ORDINALITY` + `CROSS JOIN LATERAL` statement per call, grouping rows in pair order with `(observed_at, fact_id)` stability, closed-enum `domain_family` pruning (all eight on unknown kind), no `LIMIT`/tombstone filter, empty `generation_id` equality, and protected static snapshot support, matching per-pair `ListFactsByKind`.
- Incremental delta chains `[F, D1, ..., Dk]` resolve cycle-safely up to
  `MaxDeltaChainDepth = 32` (`delta_union_base.go`) via strictly backward
  `(activated_at, generation_id)` ordering, a `visited` guard, and
  `generation_retention_events` probing across every superseded link (failing
  closed with `DeltaBaseMissingError` on broken, cyclic, pruned, or over-depth
  chains, and supporting unfenced incremental filesystem chains alongside
  commit-linked Git chains). All seven delta-chain readers (`delta_union`,
  `delta_overlay`, `eshu_search_document`, `changed_since`,
  `delta_union_completeness`, `successor_guard`, and `ingestion_queries` /
  `backfill/argocd_scope_index`) fold the verified chain in lockstep.
- `FactStore.LoadProjectionFacts` takes an `O(changed)` fast path for pending
  deltas over a live active prior generation (metadata-only chain check, zero
  base `fact_records` loaded, with automatic union fallback for Helm/Flux
  cross-file rules or rebuild/refinalize), and `FactStore.CountFacts` counts
  only the pending delta's own rows so small deltas skip large-generation
  semaphore waits. `IngestionStore.DeltaChainDepth` reports active chain depth
  (returning `0` for full/absent generations and `MaxDeltaChainDepth`
  fail-closed on invalid chains). Retention's `delta_base` protection across
  `CandidateQuery`, `targeted_candidate_lock`, and
  `generation_retention_expired_blocked` protects generations with
  `activated_at IS NOT NULL AND activated_at >= base_activated_at` alongside
  `(ingested_at, generation_id)` ordering so collector pod clock skew cannot
  prune an active delta chain.
- `VulnerabilitySuppressionStore` serializes operator scope mutations with a
  row lock, clones the latest pending/active/failed full set into an immutable
  generation ordered by lock-acquisition timestamp, and commits identical
  payloads as no-ops unless the lineage head failed.
- Canonical impact winners denormalize `suppression_expires_at` (migration 083)
  so expired suppressions fail open without scanning all winners.
- The guarded winners full (`ResweepWinnersUnlessCurrent`) runs as a bounded
  sweep of short transactions over a persisted cursor (#11119, migration 371):
  start, identifier-edged batches, and one final watermark and contract stamp.
  A roll loses at most one batch. No maintainer route reaches the
  single-transaction full: a closed supports gate writes nothing (it aborts a
  running sweep), the supports-ready full (`ResweepWinnersUnlessNewer`) runs as
  the sweep, and a keyed tick past the cap starts the sweep in its own
  transaction and continues it. The start records the scope marks it sees, and
  the final transaction drains the ones that still match; it runs only after its
  own staging collapse folded everything (else a prefold step commits, #11836).
  A keyed tick expands scope pairs up to a 50,000-supports-row budget and leaves
  the rest queued. Each call slow-starts the copies budget at 2,500, each step
  runs under a 55 s deadline, and a batch that aborts on `statement_timeout` or
  that deadline retries the same cursor at half the budget. Its signals and log
  lines live in `docs/public/reference/telemetry/supply-chain-impact-supports.md`.
- `SupplyChainImpactOwnerScopeFill` and `SupplyChainImpactAssetDirtyTriggerConsumer` (#11943 Stage 2A/2B-1; standalone v1 loop deleted in #12921, `owner_scope_fill_v2` driven by `startAssetIndexBackfillIfEnabled` / `BackfillRunner` and parity proofs): `owner_scope_id` backfill (`v1`/`v2`, `contract_version=1`, widening non-derived `image:`/`scanner-worker:`/`sbom_attestation:`/`sbom-attestation:`/`aws-ssm://` excluding `image://derived/`) runs online without gating any reader (supports are unconditionally ready since #12921). The multi-worker consumer claims `supply_chain_impact_asset_dirty_triggers` via `SKIP LOCKED`, reopens active asset scopes (including manifest markers when `AssetOwnedEvaluationEnabled`), and CAS-fences `dirty_version`. Normalized catalog/asset tables (migrations 429–433) live in `storage/postgres/supply/chain/index`.
- Projector claims enforce one active source-local generation per `scope_id`,
  reclaim expired leases first, coalesce stale work (anchoring Branch 1 of
  `supersedable_projector_generations` on
  `scope_generations_scope_latest_lookup_idx` via row-value freshness before
  probing `fact_work_items`), and atomically activate generations
  (`ProjectorQueue.Ack`), hoisting live leases once into `live_projector_leases`
  / `projector_source_inflight` and active/waiting rows plus hold floors into
  `projector_pool_work`, `projector_marked_hold_floor`,
  `projector_full_hold_floor`, and `oldest_ready_projector_work` (`DISTINCT ON`,
  `#11941`) without per-row correlated subplans. Superseded work preserves prior
  failure metadata in `failure_details.prior_failure` (`priorFailure*SQL`). Delta
  generations are fenced at preflight and Ack against the active commit
  (`deltaBaselineFenceQuery`); marked writing generations and full generations
  are spared from premature supersede by the claim sweep and oldest-ready hold.
- Under `ESHU_CHANGED_SINCE_LINK_ENABLED` (dark), `ProjectorQueue.Ack` journals
  activations into `changed_since_activations` under the try-only shared gate
  (`linksfreshnessstore.AckJournalGateSQL`) and records
  `eshu_dp_changed_since_ack_journal_total`.
- Generation liveness reopens `source_local` only for non-progressing blockage
  (`generationIntentProgressingPredicate`), excluding `repo_dependency` runs
  owned by the shared resolver.
- Reducer claims fence unleased older-generation rows read-only at hand-out
  (`reducer_claim_stale_gate_sql.go`) while `ReducerStaleGenerationSweeper`
  supersedes them out of band. Supply-chain holder fan-out rules live in
  [`HOLDER_FANOUT.md`](../../reducer/supplychain/core/HOLDER_FANOUT.md) and
  [`HOLDER_FANOUT_INFLIGHT.md`](../../reducer/supplychain/core/HOLDER_FANOUT_INFLIGHT.md).
- Workflow, AWS pagination, AWS scan-status, webhook, incident freshness, and
  hosted tenant/workspace grant stores use fencing, coalescing, or idempotent
  conflict keys so stale workers or replayed deliveries cannot overwrite newer
  durable truth; authorization catalog reconciliation is insert-only during bootstrap/startup, preserves custom/inactive rows, and only active `owner` mappings are `AllScopes`.
- `GovernanceAuditStore`, tenant/workspace grants, scoped API tokens, hash-only
  browser sessions (with OIDC staleness and policy-revision rechecks), local
  identity bootstrap/invites/MFA/break-glass, and hash-only SAML SSO never store
  raw secrets, cookies, tokens, or IdP XML; active reads enforce status,
  tombstone, expiry, and policy revision in SQL. `IdentitySubjectStore.EnsureExternalIdentityUser` (#12783) makes a GitHub or OIDC SSO subject durable for personal tokens under a per-subject advisory lock: it never writes a credential row, refuses a disabled, tombstoned, future-dated, expired, or local-password identity (`ErrExternalIdentityInactive`), syncs only roles that exist as active durable roles, and returns `ErrExternalIdentityNoDurableRoles` after committing revocations when none remain; `IdentityAPITokenResolution.AllScopes` is true only for a personal token whose user holds `owner`; proof is `identity_external_provision_live_test.go`.
- Repository refs (`repository_refs`) stay bounded by `(repo_id, ref_kind, name)`
  and replace only fresh ref sets. Documentation finding reads retain three
  partial indexes (migrations 065, 066, and 003 for ACL-filtered aggregates).
  Secrets/IAM trust-chain expansion invariants (#12614): see [`exported-surface-guide.md`](exported-surface-guide.md). A Vault AWS or GCP auth role also anchors the exact ARN or GCP email digest it binds, never a wildcard (#12263).
- Curated search-document projection persists BM25 documents, terms, and stats
  (`eshu_search_index_*`) plus write-fenced derived vector metadata/values
  (`EshuSearchVectorScopeStateStore`), keeping startup seeding fast without
  corpus-wide fact scans.
- Deferred relationship maintenance runs whole-corpus barrier epochs strictly
  from `eshu-bootstrap-index` (`deferred_maintenance_barriers` /
  `deferred_maintenance_barrier_arrivals`, committing per-repository batches
  under sorted per-repo advisory locks); live ingestion no longer runs
  ingester-side sweeps, using reducer activation-obligation, producer-activation,
  and sharded backstop loops instead (#11942 Stage 2B).
- `value_flow_fixpoint_components` caches solved value-flow components by
  content-derived key across restarts and replicas.

### Current IaC inventory index (#5262)

Migration `067_iac_active_inventory_index.sql` adds a concurrent partial
expression index for active-generation Terraform resource, module, and data
source discovery. It leads with `(scope_id, generation_id)` and carries only
entity kind, name, and id; source bodies and other large payload fields remain
outside the index. `PostgresIaCInventoryStore` uses this shape to select exact
current identities before graph hydration and to compute caller-authorized
search and bounded facets.

### Deferred maintenance lock partitioning (issue #3482)

Deferred relationship maintenance commits bounded per-repository-batch
transactions keyed with two-argument transaction advisory locks
(`hashtext(namespace), hashtext(repo)`), while normal generation commits take the
matching shared lock for their repository partition. Locks are acquired in sorted
repository order, evidence/readiness writes are idempotent, open barrier epochs
are recoverable by later shard arrivals, and non-repository scopes no longer wait
on repository maintenance.

### Multi-cloud runtime drift evidence loader (issues #1997, #1998)

`PostgresMultiCloudRuntimeDriftEvidenceLoader` backs
`DomainMultiCloudRuntimeDrift` by joining observed cloud inventory, active
Terraform state, and Terraform config through one canonical `cloud_resource_uid`
keyspace. The reads are bounded by `(scope_id, generation_id)`, observed-identity
allowlists, active generation joins, and tombstone filters; Azure ARM ids are
case-folded only for `/subscriptions/` identities, while AWS/GCP identity casing
stays exact.

This is the WRITE-side join; the READ-side sibling
(`cloud_runtime_drift_aggregate_findings.go`, #5759 follow-up) is a different
concern living on `MultiCloudRuntimeDriftFindingStore`:
`ListActiveFindingsAcrossProviders`/`CountActiveFindingsAcrossProviders` query
BOTH `reducer_multi_cloud_runtime_drift_finding` and
`reducer_aws_cloud_runtime_drift_finding` (the fact kind
`AWSCloudRuntimeDriftFindingStore` also reads) in one SQL query, so the
provider-neutral runtime drift readback genuinely covers all three providers
instead of silently returning nothing for `provider=aws`. The write-side
partition is untouched: `DomainAWSCloudRuntimeDrift` is still the sole writer
of `reducer_aws_cloud_runtime_drift_finding`, and
`MultiCloudRuntimeDriftHandler.Handle`'s `excludeAWSOwnedRows` still drops any
AWS-provider row before publication. The fact_kind set to scan is chosen
BEFORE the query is built (`cloudRuntimeDriftAggregateFactKinds`): `aws`
selects only the AWS fact kind, `gcp`/`azure` select only the provider-neutral
one (narrowed by its stored `payload->>'provider'` column, unchanged from
before this aggregation), and an unfiltered request selects both with no
provider predicate at all -- so ordering (`observed_at DESC, fact_id ASC`)
and `LIMIT`/`OFFSET` are computed once, globally, by Postgres, and a deep
page stays correct across the merged set rather than requiring the caller to
over-fetch and re-sort in Go.

### Graph node owner ledger (#5007)

`ownerstore.GraphNodeOwnerStore` (`graph/owner/store.go`, migration
`056_graph_node_owner.sql`) is the Postgres-atomic resolver for cross-scope
same-uid node ownership. When two ingestion scopes carry the same resource
identity, both project the same canonical node uid and race to write its scope-derived properties; NornicDB does
not reliably detect concurrent property-write conflicts on a shared existing
node (#5062), so the graph write alone cannot pick a deterministic winner.
`ResolveOwnedUIDs` runs the per-uid critical section against a caller
transaction: it acquires all per-uid transaction-scoped advisory locks in one
sorted statement (deadlock-free), batch-upserts the `graph_node_owner` ledger
keeping the max `(observed_at, source_fact_id)` order key
(`ON CONFLICT (uid) DO UPDATE ... WHERE excluded.source_order_key >
graph_node_owner.source_order_key`), reads the winning order key back, and
returns the uid set the batch currently owns plus a contended-lost count. The
caller (`internal/graphowner`) writes only the owned rows to the graph and
commits to release the locks. The table is keyed on uid alone (canonical uids
are globally unique across labels) and stores the winning row as JSONB for the
Stage 2 provenance foundation.

Migrations `070` through `073` add four concurrent, partial ordered indexes over
the winning row's resource type and the optional provider, region, or account
prefix. Each concurrent index is its own bootstrap definition so Postgres can
build it in autocommit mode. `PostgresCloudResourceListStore` uses them
to select an authorized `limit+1` CloudResource identity page before graph
hydration. The indexes intentionally do not `INCLUDE (winning_row)`: copying
every JSONB document into four indexes would multiply write and storage cost for
fields the page order does not need.

Migration `086_cloud_resource_owner_runtime_digest_index.sql` adds the ordered
`(running_image_digest, arn, uid)` read path used by supply-chain runtime
evidence. Its strict partial predicate admits only CloudResource rows with
nonblank, non-whitespace digest and ARN anchors. On a representative
200,000-row, mostly-empty owner ledger this kept 10,000 entries instead of
200,000, reduced index size from 8,536,064 B to 1,720,320 B, and reduced
concurrent build time from 71.065 ms to 39.480 ms. Identical 20,000-row inserts
improved from 61.638 ms to 44.413 ms and unrelated JSON updates from 78.884 ms
to 50.167 ms, with `EXCEPT ALL` reporting `0/0` table differences. The query
repeats the exact trim-aware predicate so Postgres can prove partial-index
eligibility, then materializes at most 200 deterministic candidates before
freshness and authorization checks.

Migration `074_graph_node_owner_backfill_state.sql` records completion of the
one-time CloudResource upgrade backfill. `ownerstore.GraphNodeOwnerBackfillStore`
(`graph/owner/backfill.go`) seeds graph rows written before migration 056 in
500-row transactions, using the same sorted per-uid advisory locks and monotonic max-upsert as the reducer gate. Each
seed uses a year-1 order key. It can populate an empty ledger, but it cannot
displace any real reducer owner, including one committed while the backfill is
running. The completion marker is written only after every graph page commits;
a failed or interrupted run retries idempotently on the next API or MCP startup.
See `graph/owner/README.md` for the package's own documentation.

## Exported surface

The full exported store inventory lives in
[`exported-surface-guide.md`](exported-surface-guide.md). Keep that guide in
lockstep with public constructors, schema helpers, reducer/query adapters, and
callable store contracts.

Primary groups:

- Database adapters: `db.ExecQueryer`, `db.Transaction`, `db.Beginner`,
  `SQLDB`, `SQLTx`, `InstrumentedDB` (`db.*` in `storage/postgres/db`).
- Fact, queue, recovery, status, workflow, and webhook stores. SSM host fact reads serve each host's last complete capture, not the active generation alone ([facts/ssmhost](facts/ssmhost/README.md), #12589). `FactStore` also
  provides a bounded CI/CD source-snapshot rebuild for artifact-only correlation
  patches. The history read selects the newest older generation containing
  `ci.run`, unions exact live artifact keys, and reloads tombstone-aware
  workflow-image and deployment evidence at or after that normal snapshot. A
  live artifact may recover only an older omitted run's `ci.run` anchor; its
  pre-baseline ancillary evidence stays absent. Payload-empty artifact
  tombstones are negative stable-key controls, never run-routing inputs. The
  reducer applies current non-artifact facts by exact typed stable identity,
  removes valid tombstone controls before classification, and fails closed only
  when a tombstone has no stable identity.
  For static workflow correlation, `ListActiveCICDWorkflowImageFacts` resolves
  the CI runs' canonical repository owners through the indexed Git scope
  `partition_key`, admits active default and explicit-ref scopes only, excludes
  tombstones and inactive generations, and returns deterministic rows with a
  12,000-fact cap-plus-sentinel failure. The reducer applies a second typed
  owner fence before using those facts.
- Governance audit store for validation-safe private event persistence,
  authorized bounded detailed reads, retention pruning, and aggregate-only
  status readback.
- Generation retention store for bounded superseded-generation cleanup,
  hashed retention events, changed-since expiry proof, identity-safe content
  pruning, and the pruned generations' changed-since ledger rows (#7127).
  Each pass first pre-deletes its candidates' `eshu_search_index_terms` and
  `eshu_search_index_documents` rows in committed 20,000-row batches through
  `search/index/retention` (#7427), bounded by
  `GenerationRetentionPolicy.SearchIndexPredeleteRowCap` (default 2,000,000)
  and `SearchIndexPredeleteDeadline`, and admits to its prune only drained
  generations whose advisory lock (class 7427) it takes (`search_index_undrained`
  or `advisory_lock_busy` otherwise). Failed generations with replayed `pending`
  work are spared across selection, `NOWAIT` post-lock work recheck (a work row
  another session holds defers its candidate with the `work_lock_busy` skip,
  #13068), search-index drain, and chunk predrain; Batch 1 fences
  `scope_generations` (`superseded_at = ingested_at`, payload marker) and
  terminal work rows before commit (#12049).
  Migration 191 (#7427) dropped the terms generation key; late orphans are swept.
- Service-scoped incident evidence loader for the incidents service-evidence
  family. It resolves PagerDuty provider service ids to catalog service ids
  through active exact/derived reducer correlation facts and fails closed for
  ambiguous repository ownership.
- Installed advisory target readers for active OS package and active attached
  SBOM component evidence used by vulnerability-intelligence planning.
- Content stores and content writers, including bounded entity-batch
  concurrency and Postgres pool-budget notes.
- Graph projection phase, shared projection intent, acceptance, freshness, and
  readiness helpers used by reducer domains. Exact intent retries preserve
  completion; the repo-refresh history lookup includes `generation_id` so a
  reused source run cannot open a later generation's fence. Acceptance rows
  are advance-only (#6679): each row stores its generation's ordering key,
  `generation_ingested_at` (migration 125, no backfill), and an upsert
  carrying a generation that sorts before the stored one by
  `(generation_ingested_at, generation_id)` is skipped and counted in
  `eshu_dp_shared_acceptance_stale_writes_total`. A same-generation retry still
  refreshes the row. A NULL stored key (a row from before #6679) is resolved
  from `scope_generations` inside the guard and filled by the next applied
  write. Batches are written in primary-key order so overlapping writers
  cannot deadlock.
- Hosted isolation and dashboard auth stores, including tenant/workspace
  grants, scoped API tokens, browser sessions, OIDC login state and group-role
  mappings, and dormant identity subject tables.
- Projection and admission decision stores for reducer-owned write decisions
  and scope/generation/domain-bounded correlation admission explanations.
- Fact indexes for reducer-owned package and service-catalog correlations,
  including service-catalog candidate repository IDs used by ambiguous
  repository-scoped API/MCP readbacks.
- `AWSCloudRuntimeDriftAdmissionBeginner` (#5848) adapts `Beginner` into `awscloud.AWSCloudRuntimeDriftBeginner`/`AWSCloudRuntimeDriftTx`, wiring
  `PostgresAWSCloudRuntimeDriftWriter`'s admission check, versioned upsert, and generation-authoritative retire into one transaction — mirroring
  `servicecatalog.ServiceMaterializationBeginner`. `PostgresAWSCloudRuntimeDriftReadinessChecker` reports whether a Terraform
  `state_snapshot:*` scope is still mid-ingestion, backing the reducer's bounded readiness defer for #5837's cross-scope activation race. Terraform and AWS
  drift adapters keep reducer joins bounded by scope, generation, ARN allowlists, backend ownership, and active read-model indexes.
  The `tfstate` pending reopen store (`config_state_drift_repo_reopen_pending`, migration 535, #12248 Wave 2A) durably records a failed KindRepository
  `config_state_drift` reopen trigger at Ack time and lets the reducer catch-up sweep claim due rows and retry them, so an idle repository still converges.
- `EshuSearchDocumentStore` reads curated design-430 search documents
  (`reducer_eshu_search_document`) for a scope's active generation, bounded by
  repository, source kind, and a capped page. `EshuSearchVectorScopeStateStore`
  reads only ready active projection scopes whose vector state is missing,
  building, failed, or on an older projection revision, bounded by the requested
  limit and vector identity.
- `FunctionSummaryStore`, `FunctionSourceStore`, `FunctionGraphIDStore`, and
  `ValueFlowFixpointComponentStore` persist durable value-flow inputs and solved
  component results used by the reducer's post-summary fixpoint.

## Dependencies

- `internal/facts` — `facts.Envelope`
- `internal/projector` — `projector.ScopeGenerationWork`, `projector.Result`,
  `projector.IsRetryable`
- `internal/reducer` — `gpphase.ReadinessLookup`, `reducer.AcceptedGenerationLookup`; `internal/reducer/sharedintent` — `sharedintent.Row`; `internal/reducer/contract` — `reducercontract.Domain`
- `internal/recovery` — recovery store interface contracts
- `internal/scope` — `scope.ScopeKind`, `scope.GenerationStatus`,
  `scope.TriggerKind`
- `internal/status` — status store interface contracts
- `internal/telemetry` — `telemetry.Instruments` for `InstrumentedDB`
- `internal/workflow` — `workflow.ClaimSelector`, `workflow.ClaimMutation`; with `IngestionStore.ClaimPlane` set, claimed commits whose claim the extracted claim plane holds are fenced across services (pin before BEGIN, `generation_commit_fences` row, Go-clock deadline before COMMIT; migration 270, #9376) instead of `HeartbeatClaim` on the fact transaction, see `claim/fence/README.md` and `ingestion_claim_fence.go`
- `database/sql` — standard library

## Telemetry

- `eshu_dp_postgres_query_duration_seconds` — histogram per SQL operation
  (`operation=read|write`, `store=<StoreName>`) via `InstrumentedDB`. Spans
  `postgres.exec`/`postgres.query` carry `db.system=postgresql`, `db.operation`,
  and `eshu.store`.
- `InstrumentedDB.Begin` (#5848) wraps returned transactions
  (`instrumented_transaction.go`) so transactional `ExecContext`/`QueryContext`
  calls (`PostgresServiceMaterializationWriter`, `PostgresAWSCloudRuntimeDriftWriter`)
  still record `eshu_dp_postgres_query_duration_seconds`, with no span. The
  partition lease batch span and its lock wait: `exported-surface-guide.md`.
- `awsstore.AWSPaginationCheckpointStore` records AWS checkpoint load, save,
  resume, expiry, and failure events through
  `eshu_dp_aws_pagination_checkpoint_events_total`.
- `PostgresAWSCloudRuntimeDriftEvidenceLoader` and
  `PostgresMultiCloudRuntimeDriftEvidenceLoader` label reads on `postgres.query`
  spans (`aws_runtime_drift_resources`, `aws_runtime_drift_active_state_by_arn`),
  log malformed rows with fingerprints only (`state_resource_payload_decode`,
  `state_resource_arn_redacted`), and drop redacted comparable attributes (and
  image-packaged Lambdas missing `image_uri`) per-attribute via
  `valueAttributeDecode`/`DegradedAttributes` so readable attributes still report
  drift while unreadable pairs report `value_comparison_inconclusive` instead of
  silently converging.

To add instrumentation to a store, wrap the `ExecQueryer` passed to its
constructor with `InstrumentedDB{Inner: db, StoreName: "my_store", ...}`.

## Operational notes

- `eshu_dp_postgres_query_duration_seconds{store="queue", operation="read"}` elevated means high claim
  latency (check `FOR UPDATE SKIP LOCKED` contention and `fact_work_items` index coverage);
  `{store="facts", operation="write"}` elevated means slow fact batch writes (check pool and default 500-row batch).
- Dead-letter items accumulate in `fact_work_items` when a retry budget is
  spent; replay with `RecoveryStore` after investigating `failure_class`. A
  replay grants a new row's retries via `replay_attempt_baseline` (#11182) and consumes `cross_scope_replay_required`, while a flagged reducer row that fails safe reopens at fail time and a flagged unsafe fail keeps the flag for its force-replay (#11159); bounded shutdown releases dead-letter under the original class (#11109).
- An unbounded `ReplayFailedWorkItems` locks rows first in
  `work_item_id COLLATE "C"` order (`FOR NO KEY UPDATE`), matching `AckBatch`,
  own-gate wake, poison recovery, retention cascade, admin skip, and projector
  Ack obsolete supersede so overlapping sweeps stay deadlock-free; bounded
  replays keep `SKIP LOCKED`.
- A `*_producer_dead_lettered` or `*_producer_missing` dead letter on `deployable_unit_correlation`
  or `workload_materialization` means the scope's `deployment_mapping` producer is dead-lettered or
  absent; replay the producer first. `RelationshipStore.activateWithConsumerWake` reopens matching
  consumers in the activation transaction and records `eshu_dp_reducer_own_gate_wake_total`; `ClaimBatch` also ranks ready `deployment_mapping` rows ahead of shared `platform_graph` consumers in `w_fairsame` (`conflict_producer_rank`, #12991) so older deferred consumers cannot shadow the producer.
- `ErrProjectorClaimRejected` or `ErrReducerClaimRejected` in logs means a
  heartbeat or ack arrived after lease expiry; the original worker must stop and
  not retry the ack.
- Projector Heartbeat, Ack and Fail match `lease_owner`, `attempt_count` and the claimed `work_item_id` (#11185). An empty id is refused before any SQL, and zero matched rows is `ErrProjectorClaimRejected`.
- `graph_projection_phase_state` rows gate reducer edge domains. If missing
  for a scope generation, check `GraphProjectionPhaseRepairQueueStore` depth and
  projector logs for `publish_phases` stage errors.
- `graph_endpoint_presence` (migration `024`, `GraphEndpointPresenceStore`) is
  the uid-exact, **cross-scope** endpoint-readiness primitive for the secrets/IAM
  graph projection (issue #1380). Keyed by `(keyspace, uid)`, it is written
  idempotently by the CloudResource and KubernetesWorkload node materializers
  only when the projection feature is enabled, and read via `MissingUIDs` (one
  bounded `uid = ANY(...)` query). Unlike `graph_projection_phase_state` it proves
  a *specific node* committed, which the scope/generation-keyed phase table
  cannot express across scopes.
- `secrets_iam_endpoint_not_ready` is a non-counting reducer retry class. It
  parks as `target_committed` at the audit wake site (2s-to-10m backoff,
  #12919), stays `retrying`, and preserves the failure class, but claims do
  not increment `attempt_count` while it is pending, so cross-scope endpoint
  readiness can wait past `ESHU_REDUCER_MAX_ATTEMPTS` without dropping edges.
- `reducer_handler_abandoned_at_shutdown_bounded` is non-counting (#11109): shutdown releases
  on bound domains retry without spending attempts, tracked in a `failure_details` marker with
  escalating backoff; release 21 flips to the counting original class.
- The package-consumption sidecar backfill (`package_manifest_consumption_backfill.go`)
  rebuilds each scope through `consumption.Rebuilder`. A short start transaction
  clears the scope's sidecar rows and fences it dirty. Then one transaction per
  500-fact page re-derives the keys, and the last page clears the dirty row only
  when its `xmin` is unchanged. Each transaction holds the scope row `FOR NO KEY
  UPDATE`, so foreign-key inserts for the scope never wait, and a lock wait over
  5 s fails the pass with SQLSTATE 55P03 so the scope retries on the next pass.
  Per-scope `package_manifest_consumption_keys.backfill.progress` and
  `.scope_failed` log lines carry pages, facts, transactions, the longest
  transaction, and scope-row lock wait.
  `eshu_dp_package_manifest_backfill_page_duration_seconds`,
  `eshu_dp_package_manifest_backfill_scope_lock_wait_seconds`, and
  `eshu_dp_package_manifest_backfill_scope_rebuilds_total` carry the same
  signals as metrics. Migration 181's partial index and bare-literal `domain_family IN ('code', 'supply_chain')` pruning on both the scope-list and page queries keep every scan on only `fact_records_code` and `fact_records_supply_chain` as an ordered index range scan (#7663, #13160). The pre-524 `fact_records.domain_family` backfill loop, `backfill/domain/family` subpackage, and `ESHU_FACT_RECORDS_DOMAIN_FAMILY_BACKFILL_*` settings are retired (#12922); `ApplyBootstrap` keeps the pre-515 deferral probe (`FactRecordsDomainFamilyBackfillMarker` and `fact_records_domain_family_backfill_progress`) so historical 515/516/517/517b tests still defer while residual `NULL` rows remain, while `524` is never deferred and `/readyz` never falls back to `514` for it. Migration `523b` (#12940) lets a pure `NULL` -> family `UPDATE` pass the three `fact_records` stop-write trigger functions (358, 092, 513) and skip the 338 supports and 139 package-manifest dirty marks; every other write to those rows still raises or marks as shipped.
- The online shadow-partition backfill that converged migration 517's staging for the 524 cutover is deleted (#12920): migration `531` drops its side tables (`fact_records_partition_delta`, `fact_records_partition_backfill_markers`, `fact_records_partition_backfill_progress`), the `fact_records_capture_partition_delta()` function, the isolated shadow and rollback tables, and both staging schemas (`eshu_partition_cutover_old`, `eshu_partition_stage`, public path only) behind a fail-closed `relkind = 'p'` guard, and the reducer loop plus its `ESHU_FACT_RECORDS_PARTITION_SHADOW_BACKFILL_*` settings are gone. A populated pre-524 database must finish its cutover on a pre-531 build. Migration `530` recreates `container_image_identity_current_supports` with `domain_family = 'reducer_derived'` in its legacy arm, pruning that scan to `fact_records_reducer_derived` while keeping `security_invoker = true` (readers without `SELECT (domain_family)` fail closed with `42501`).

## Extension points

- New store — implement against `db.ExecQueryer`; wrap with `InstrumentedDB` for
  observability; add a `*SchemaSQL()` function and register in
  `BootstrapDefinitions` if the store needs a new table.
- New queue domain — extend `ReducerQueue.Claim` domain filter; add the domain
  constant in `internal/reducer`.
- New schema table — add a `Definition` to `bootstrapDefinitions` in
  `schema.go`; keep DDL idempotent; place FK-dependent tables after their
  referenced tables in the slice.

## Gotchas / invariants

Key sidecar deletes (#7420): every statement that deletes `fact_records` rows,
directly or through the `scope_generations` cascade, either deletes only kinds
that own no key sidecar rows or first deletes the three key sidecars
(`relationship_reference_candidate_keys`, `package_manifest_consumption_keys`,
`package_registry_identity_keys`) explicitly, in that order, keyed by
`(scope_id, generation_id)` and, on the over-limit chunk path, the page's fact
ids (`facts/keys`, migrations 182 and 183 for the package key partition
indexes). `TestFactRecordDeleteSitesAreKeySidecarSafe` fails on an unclassified
or unpaired fact delete. Retention refuses the cycle with
`ErrGenerationRetentionKeyIndexUnavailable` when a partition index or a
generation index (intents, migration 292, #10512; work-items count arm and lock,
migration 294, #10525) is missing, invalid or misshapen, as for the #7279 key
indexes. Migrations 188 to 190 drop the per-fact foreign keys, so these deletes
alone remove key rows with their facts; `factkeys.OrphanCensusSQL` counts any
orphan (see `facts/keys/README.md`). Evidence: (#7420).

Detailed query, queue, fact-readback, runtime, and fencing invariants live in
[`gotchas-and-invariants.md`](gotchas-and-invariants.md). Keep that companion
note current when changing storage behavior that touches those contracts. Producer-terminal wake locality (#11114): an Ack reopens a narrowed same-scope wait (`same_scope_generation`, the #8827 reconciliation and #11105 impact waits) only through the keyed wake for its own scope, generation, and domain; only `cross_scope` classes (the #7816 catalog runtime wait, whose fence reads other repository scopes) ride the cross-scope leg, so a foreign Ack no longer costs every parked waiter a claim, probe, and re-park. A commit that refuses or skips a generation still returns nil and says so on the caller's `collector.CommitDisposition` box (#10037): the destructive-successor guard and the retirement gate mark it refused, and the duplicate check and a finalized replay mark it `unchanged_skip`. The ingestion commit's #7926 destructive-successor guard sizes like for like (#8750): collector rows only, and a git delta by its file union against the anchor the projector also overlays on; see the guard bullet there.

- A `fact_records` write whose `fact_id` is already held by another scope or another generation never changes that row (#11203): the upsert's conflict WHERE requires the stored `scope_id` and `generation_id` to match, `selectUnchangedFactIDs` classifies the skipped ids as unchanged, owner conflict, or fenced out in one statement, and the streaming save returns `*FactIDOwnerConflictError` at the first conflicting batch. `IngestionStore` answers by refusing the whole generation (rolled back, the prior generation keeps serving) with the closed reason `fact_id_owner_conflict`, `eshu_dp_fact_id_scope_conflicts_total{reason}`, and one ERROR log of ids, never payloads. `ListScopeCodeImportFileFacts` (`facts_active_package_ownership.go`, #12994, #13008) projects scope-local `file` payloads in SQL to `repo_id`, `relative_path`, optional `language`, `parsed_file_data->'imports'`, and manifest `parsed_file_data->'variables'` using single-detoast `CROSS JOIN LATERAL` (`OFFSET 0`), pre-`LATERAL` first-page `LIMIT`, `(domain_family = 'code' OR domain_family IS NULL)`, and O(N) tail-keys PK hydration. `ListScopeContainerImageContentEntityFacts` (`facts_active_container_image_slsa.go`, #12993) loads scope-local git `content_entity` rows declaring `container_images` metadata via `WITH candidates AS MATERIALIZED` matching `identityFactFilterSQL` verbatim on `fact_records_identity_epoch_scope_gen_idx` (migration 418) plus bounded PK tail hydration. `ListActiveContainerImageIdentityFacts` and the OCI-only kubernetes-correlation load (`facts_active_container_image_identity.go`, #13184) stream active generations in one statement over the same index inside the caller's repeatable-read snapshot. `ListScopeWorkloadCandidateFacts` and `ListScopeOverlayEnvironmentFileFacts` (`workload_candidate_precondition.go`, #13003) apply single-detoast lateral `jsonb_to_record` projection and pagination to workload-candidate and overlay-environment file reads.
- `ReducerQueue.ClaimBatch` gates `claimed` through `locked_fenced` (sorted `(conflict_domain, ckey, work_item_id)` + non-blocking `pg_try_advisory_xact_lock`) and orders `leased` upserts by `work_item_id COLLATE "C"` so cross-lane shared keys never 40P01 deadlock; both `Claim` and `ClaimBatch` also retry 40P01/40001 with jittered backoff (`eshu_dp_queue_claim_conflict_retries_total{queue="reducer"}`) and wrap `failure.ErrWorkClaimConflict` on exhaustion (#12143). Under #11941 Wave 11B-PR1 (zero-DDL scan consolidation shared with `reducerClaimBatchFunnelQuery` via `reducerClaimBatchCandidateChainCTEs`), `live_fence_keys` scans claimed/running reducer rows once globally (narrow columns, no raw `payload`, no `$2`/`claim_until` filter) to feed conflict fencing plus `reducer_source_inflight` and `reducer_domain_inflight`; and `active_reducer_work` materializes narrow eligible active reducer rows once ahead of the stale gate (synthesizing only the payload keys readiness and the fan-out-debt spare probe), so `stale_gate_rows` and `base` both read it, readiness joins in `base` against this scan with no separate missing-set scan, `source_heads` and `candidate` read the once-derived `reps.not_live_fenced`, and `candidate` carries `(conflict_domain, ckey)` through both lock arms so `locked_fenced` never re-probes `fact_work_items`. The NornicDB projector-drain and semantic-cap precomputes those CTEs once fed were deleted in #12918 (Neo4j is the canonical graph backend), together with the duplicate single-claim statement: `Claim` now delegates to `ClaimBatch` with limit 1, the batch limit is `$5`, and the claim composes only `reducer_claim_readiness_domains` (the per-keyspace requirements list stays for the status blockage and source-backpressure surfaces). On a 10k-row PostgreSQL 18 fixture (`5,000` succeeded `source_local` projector rows + `5,000` reducer rows, `plan_cache_mode = force_generic_plan`, stale-sweep PR2 not yet applied), shared buffer hits dropped across every regime (`6,134 -> 5,320` on candidate drain-off / semantic-excluded, `-814` buffers by removing the `755`-buffer `readiness_missing` `Seq Scan`, `25`-buffer `semantic_ranked`, `18`-buffer `semantic_scalars`, and `16`-buffer inflight re-scans; `6,134 -> 5,325` when semantic enabled with `$6 = 500`; `7,099 -> 6,285` on full `ClaimBatch`; `6,152 -> 5,330` on funnel), while wall time on hot RAM cache was `~57 -> 58 ms` (`cand_drain_off`) / `~48 -> 49 ms` (`cand_sem_excluded`) / `~58 -> 60 ms` (`full_claim_sem_excluded`) / `~57 -> 59 ms` (`funnel_drain_off`) because `stale_reducer_candidates` (`3,889` buffers, `21.7 ms`, reserved for PR2) still dominates and materializing narrow `active_reducer_work` tuplestores adds ~3 ms in RAM while eliminating table-wide readiness `Seq Scan` scaling on terminal-bloated production tables (the #11941 differential and 10k benchmark proofs were deleted with the gates they proved in #12918). The scan cleanup measured the frozen pre-change claim against the shipped claim on the same 10,000-row PostgreSQL 18 backlog (`TestClaimBatchScanCleanupExplainLive`, rolled-back `EXPLAIN (ANALYZE, BUFFERS)`): root shared hits `5,649 -> 3,107` (`force_custom_plan`) and `5,748 -> 3,156` (`force_generic_plan`), summed executed `fact_work_items` leaf-scan shared hits `5,220 -> 2,676` and `5,316 -> 2,724` (JSON plan tree; always within the root total), executed leaf scans on `fact_work_items` `6 -> 4` in both modes, planning `2.242 -> 1.950 ms` / `2.242 -> 1.971 ms`, and median warm execution `38.431 -> 36.097 ms` / `38.431 -> 36.230 ms` (readiness as bounded LEFT JOINs instead of a per-row SubPlan, and fan-out payload probes only on the rows that can consume them; proven behavior-identical by `TestClaimBatchScanCleanupMatchesPreChangeLive`). The sort/window collapse (#12919 PR 3b) merges `reps_ranked`'s dual windows into one `w_fairsame` sort/WindowAgg (`array_agg(...) FILTER` + `first_value` + `row_number`), switches `source_heads` to `DISTINCT ON`, replaces `locked_rest`'s full-backlog `w_gate_boost` window with a 1-row `gate_boost_winner AS MATERIALIZED` CTE, and leads both lock-arm projections with fixed-width sort columns so `tuplesort` keeps O(1) `attcacheoff` offsets; on the 10,000-row PG18 backlog (`TestClaimBatchSortCollapseExplainLive`, `TestClaimBatchSortCollapseMatchesPreChangeLive` EXCEPT 0/0), executed `Sort` nodes drop `11 -> 10` and `WindowAgg` `6 -> 3` with identical root/fact buffers (`3,085`/`2,652` gate-empty, `3,108`/`2,658` gate-nonempty), cutting median warm execution from `36.023 -> 31.037 ms` (`force_custom_plan`) and `35.998 -> 31.087 ms` (`force_generic_plan`) when gate-empty and from `70.694 -> 31.721 ms` / `69.989 -> 31.517 ms` when `gate_waited_generations` is non-empty. Pivot 1d (#11941) single-detoasts `work_item_id` and `ckey` with `|| ''` in `active_reducer_work` and `live_fence_keys` (keeping `scope_id` plain, dropping unused `w.scope_id` from `base`, and projecting `not_live_fenced` behind `OFFSET 0` ahead of `w_fairsame` in `reps_ranked` so neither dead `scope_id` nor `lfk` keys inflate the sort tuplestore past default `4MB` `work_mem` while keeping the hash LEFT JOIN intact) so out-of-line TOAST pointers never ride the materialized tuplestores into the `reps_ranked`/`reps` window sorts and `source_heads` `DISTINCT ON`, where every comparison otherwise re-fetches `pg_toast`; both expressions are value-identical because `work_item_id` is the primary key and `scope_id` is `NOT NULL`, so `COALESCE(conflict_key, scope_id)` is never `NULL`. Measured live (2026-12-20, `783` active reducer rows, `work_item_id` up to `3,741` bytes): all-domain claims `338.9 -> 171.5 ms` with `198,522 -> 41,569` shared hits (`-79.1%`), vuln-impact lane `262.8 -> 147.9 ms` with `167,030 -> 37,450` shared hits (`-77.6%`); on the in-repo PG18 fixture at default `work_mem=4MB` (`TestClaimBatchSingleDetoastExplainLive`, `600` active rows verified out-of-line via `pg_column_toast_chunk_id` including TOASTed non-NULL `conflict_key` and live holds, `TestClaimBatchSingleDetoastMatchesPreChangeLive` EXCEPT 0/0 under both plan cache modes), root shared hits drop `62,171 -> 14,758` (`force_custom_plan`) and `62,167 -> 14,758` (`force_generic_plan`), temp disk blocks stay `0/0`, and median warm execution drops `36.3 -> 18.7 ms` and `35.5 -> 18.8 ms`. Operator signal stays the existing claim latency/funnel telemetry; this change adds no new instrumentation because it alters only how the same values are materialized.
- `ReducerQueue.Fail` parks waiting deferrals atomically via `db.Beginner`: the `fact_work_items` retry `UPDATE` then the `reducer_waiting_items` `INSERT`(s) (sorted by key) commit in one transaction (UPDATE first takes the `fact_work_items` lock before any wait row, the order `lockAndWake` uses via `lockInflightOwnGateConsumersSQL` then `wakeWaitingByKey`, while every wake's reopen `UPDATE` matches only `status = 'retrying'` rows and so skips a still-claimed row without waiting; a zero-row lease miss returns before any insert, SQLSTATE `54000` rolls back the aborted transaction before committing the retry without a wait row, and multi-row producer parks are all-or-none; a `40P01` deadlock abort retries bounded under the shared claim bound (`reducerClaimConflictAttempts`, #12143) with jitter — the whole park transaction, or only the re-check — counting `eshu_dp_reducer_waiting_park_deadlock_retries_total{phase}` per retry, with the retry outcome recorded once after the commit that sticks), while the satisfaction re-check runs separately on the pool after commit (#12617, preserving #11228). The waiting audit drops a moved wait row only through `reconcileWaitingRow` (#12621): one READ COMMITTED transaction locks the wait row `FOR UPDATE SKIP LOCKED`, re-reads the queue row, then deletes. It never waits for a row lock, so it joins no cycle; a re-park arriving after the lock waits for the commit and inserts its row afresh, and a held or re-parked row is kept and counted on `eshu_dp_reducer_waiting_reconcile_skipped_total{reason}`. Tx-backed `GraphProjectionPhaseStateStore` construction goes through `NewTxGraphProjectionPhaseStateStore(tx)`, which always defers `waiting_wake` requeue counts until the owner's `AfterCommit`; `NewGraphProjectionPhaseStateStore` auto-defers when handed a `db.Transaction` as a fail-safe backstop, and `DeferWakeRequeues` is idempotent so buffered counts are never discarded (#12299). Every in-transaction `reducer_waiting_items` provider wake — projector `Ack` (`wakeAckWaitsAfterCommit`, #11228), winners keyed/sharded/full resweeps (`wakeWinnersWaitsAfterCommit`, #11250), relationship activation (`wakeRelationshipActivationWaitsAfterCommit`, #11250), and tx-backed phase publish (`WakePhaseWaitsAfterCommit` coarse + exact, #11104/#11250) — runs a detached, bounded, best-effort post-commit re-wake on the pool after `tx.Commit()`, enforced across all seven `WaitingWakeKind` values and all `reducer_waiting_items` DML sites by `TestWaitingWakeCensus`, `TestWaitingWakeCallerOwnedTxPhaseStoreAudit`, and `TestWaitingItemsMutationSitesCensused`. `QueueObserverStore` depth, oldest-age, source, and requeue-reason reads (`queue_observer.go`, `observer_requeue_reason.go`) pre-filter `fact_work_items` to `('pending', 'claimed', 'running', 'retrying')` via `outstandingActiveFactWorkItemsCTE` and probe `ingestion_scopes`/`scope_generations` only for distinct active scope/generation pairs, while `activeWorkSummaryQuery` (`status_queries.go`, `status_active_work_summary.go`) gates its grouped `active_fact_work_items_scope_state` `LATERAL` probe via `active_work_stale_candidate_scopes` (#11233).

## Related docs

- `docs/public/architecture.md` — pipeline and ownership table
- `docs/public/deployment/service-runtimes.md` — runtime lanes and Postgres config
- `docs/public/reference/telemetry/index.md` — metric and span reference
- `docs/public/reference/local-testing.md` — Postgres verification gates
- ADR: `docs/internal/gates/backend-conformance.md`
- ADR: `docs/public/reference/graph-backend-operations.md`

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package postgres owns Eshu's relational persistence: facts, queue state,
// content store, source-backed repository refs, status, recovery data,
// projection and admission decisions, webhook refresh triggers, incident
// freshness triggers, AWS scan status, hosted tenant/workspace grant state, and
// workflow coordination tables. SSM host reads serve last complete captures (facts/ssmhost).
//
// Schema bootstrap runs under a session advisory lock; the bounded wait for
// another bootstrapper and the retry of a migration statement that lost a
// lock race (SQLSTATE 55P03) are the coordination subpackage's loops, and the
// lock, the session locker, and the migration ledger stay here (#6956).
//
// The package wraps the Postgres driver with OTEL-instrumented helpers and
// exposes typed access to queue claim, lease, batch, and recovery
// operations. Callers must respect transaction scope, lease timing,
// per-scope projector ordering, pending-or-active generation freshness checks,
// stale-generation coalescing, terminal-failure supersession, live-generation
// supersession, expired-lease priority, duplicate-lease reclaim, idempotency
// keys, and partial-failure behavior documented on each helper; queue and
// status writes are retry-safe by design and must stay that way. ReducerQueue
// lifecycle methods and helper methods are split across sibling files, but
// share the same lease, retry, and scan contract. Parking deferrals in Fail commit the fact_work_items retry UPDATE and the reducer_waiting_items INSERT(s) (sorted by key) in one db.Beginner transaction (UPDATE first, so the failer locks fact_work_items before any wait row — the order lockAndWake uses, while every wake's reopen UPDATE only matches status='retrying' rows and so skips a still-claimed row without waiting; zero-row lease loss returns before any INSERT; SQLSTATE 54000 rolls back and retries without a wait row; multi-row producer parks are all-or-none; a 40P01 deadlock abort retries bounded under the shared claim bound with jitter — the whole park transaction, or only the re-check — counting eshu_dp_reducer_waiting_park_deadlock_retries_total{phase} per retry, with the retry outcome recorded once after the commit that sticks), then run the satisfaction re-check separately after commit (#12617). A tx-backed GraphProjectionPhaseStateStore defers its waiting_wake requeue counts until the transaction owner calls AfterCommit (NewTxGraphProjectionPhaseStateStore is the sanctioned constructor; NewGraphProjectionPhaseStateStore auto-defers when handed a db.Transaction, #12299). Every in-transaction reducer_waiting_items provider wake (projector Ack, winners keyed/sharded/full resweeps, relationship activation, and tx-backed coarse+exact phase publish) runs a detached, bounded, best-effort post-commit re-wake on the pool after Commit, enforced across all seven WaitingWakeKind values by TestWaitingWakeCensus (#11228, #11250). The waiting audit reconciles a wait row only after locking it SKIP LOCKED and re-reading the queue row in the same transaction, so it never waits and never deletes a re-parked wait (#12621). Reducer work item ids end with "_" plus 16 hex of SHA-256 over the length-framed raw (scope, generation, domain, entity key) tuple (#11215), so distinct tuples never coalesce onto one id; legacy unsuffixed rows drain by their stored id. ClaimBatch fences its bounded
// locked set with a deterministic non-blocking per-conflict-key advisory lock
// (locked_fenced) before UPDATE so concurrent lanes sharing conflict keys never
// cycle on fact_work_items_reducer_live_lease_uniq (40P01), while Claim and
// ClaimBatch also retry transient 40P01/40001 with jittered backoff and wrap
// failure.ErrWorkClaimConflict on exhaustion (#12143), and ranks ready deployment_mapping rows ahead of shared platform_graph consumers inside w_fairsame (conflict_producer_rank) so older deferred workload_materialization siblings cannot starve the producer holding the cross-repo fence (#12991). A workload_materialization
// ACK (single and batch) also re-triggers service_catalog_correlation in the
// same statement (#8169, service_catalog_runtime_retrigger.go): it reopens the
// succeeded catalog rows whose committed decisions name the acked repository
// and sets cross_scope_replay_required on the claimed or running ones, locking
// them in work_item_id C order after the producer row, and records
// eshu_dp_service_catalog_runtime_retrigger_total. Supersession of projector
// rows and their scope generations must remain atomic. Reducer claims
// supersede unleased stale same-scope rows from generations older than the
// active generation, and status/drain/observer reads exclude those inactive
// rows from live readiness while preserving durable audit rows. Schema and
// queue contract changes require migration and a matching update to the
// recovery and status surfaces. Status readers include pending shared
// projection intents and lease-only active shared-projection lanes in domain
// backlog aggregates because those rows gate whether reducer-owned graph edges
// are ready for query truth. Generation liveness leaves exact cross-repository
// repo_dependency source runs with that shared resolver instead of reopening
// source-local projection; stuck-age reporting uses the same ownership rule.
// Content substring index readiness requires exact full trigram GIN indexes
// for file content, entity source, and entity names; bulk bootstrap defers all
// three and publishes readiness only after catalog-shape validation succeeds.
// SQLDB bootstrap owns one bounded session-level advisory lock on one
// connection for the complete definition sequence, while each definition
// retains its own lock timeout. Migration 062 also takes a transaction-scoped
// advisory lock around the entity-name index check-and-create boundary so
// concurrent migrators cannot race on the same catalog name. ReducerGraphDrain
// gives local NornicDB code-call projection a read-only view of reducer
// graph-domain backlog before it starts its edge write lane. Its canonical-code
// quiescence probe admits only scopes whose collector contract requires the
// code_entities_uid canonical-nodes phase (git, excluding repository_ref
// overlays), so cloud, Terraform-state, and synthetic scopes such as eshu:global
// cannot hold the code_calls or repo_dependency lane (#7133). Its
// DescribeUncommittedCanonicalCodeScopes sibling names a capped sample of the
// blocking scopes for the runner's blocked-lane log. Shared projection partition
// leases use a domain-scoped advisory lock and reject active partition-count
// rescaling for one domain so remapped file partitions cannot overlap old
// in-flight writer claims. CloudResource-consuming reducer edge domains stay unclaimed until
// their matching cloud_resource_uid canonical-nodes phase exists, including
// provider relationship domains such as AWS and Azure.
// Resource materialization conflict keys are versioned and hashed before they
// reach durable queue rows; domains whose handlers still load, write, or
// retract whole scope generations stay behind an explicit resource-scope
// fallback fence until partition-filtered semantics are proven.
// CodeValueFlowCurrentGenerationStore pages active repository scope generations
// from ingestion_scopes so reducer-owned value-flow stale cleanup can run even
// when a current generation emits no value-flow facts.
// ValueFlowProgramInputStore loads active completed CALLS edges with repo-scoped
// function summaries and function_sources so reducer Program assembly has
// durable param-level source ports without reading transient parser memory.
// ValueFlowFixpointComponentStore persists solved value-flow component results
// by content-derived component key so unchanged components can be reused across
// reducer restarts without widening reducer transactions around the solve.
// CollectorGenerationDeadLetterStore persists bounded commit-failure metadata
// for generations that failed before projector work rows existed and exposes a
// source-level replay request/completion path plus unresolved status aggregates
// without storing consumed fact payloads.
// GenerationRetentionStore prunes superseded source-generation history in
// bounded transactions after recording safe hashed retention events; changed
// since queries use those events to report retention_expired instead of a false
// empty delta when a prior generation has aged out. Its delta-base protection
// across CandidateQuery, targeted_candidate_lock, and
// generation_retention_expired_blocked protects the base full generation plus
// every link ingested after it or activated at or after base_activated_at,
// preventing collector pod clock skew on ingested_at from pruning an active
// incremental delta chain.
//
// Incremental delta chains [F, D1, ..., Dk] are resolved cycle-safely up to
// MaxDeltaChainDepth = 32 via strictly backward activation chronology, a
// visited generation_id array, and retention-event probing across every
// superseded link (supporting both commit-linked Git deltas and unfenced
// incremental filesystem deltas stamped with delta_incremental in
// scope_generations.payload). All seven delta-chain readers (delta_union,
// delta_overlay, eshu_search_document, changed_since, delta_union_completeness,
// successor_guard, and ingestion_queries plus argocd_scope_index) fold the
// verified chain in lockstep. FactStore.LoadProjectionFacts takes an O(changed)
// fast path for pending deltas over a live active prior generation (metadata-
// only chain verification, zero base fact_records rows loaded, falling back to
// full chain union on Helm/Flux cross-file rules or rebuild/refinalize), and
// FactStore.CountFacts counts only the pending delta's own facts so small PR
// deltas do not queue behind the large-generation semaphore.
// IngestionStore.DeltaChainDepth reports the active delta chain depth (0 when
// full or absent; MaxDeltaChainDepth fail-closed when broken, cyclic, or
// over-depth). The same transaction
// prunes the changed-since link ledger rows of the pruned generations through
// linksfreshnessstore, whose row counts join BatchRowLimit. It deletes the
// three per-fact key sidecars (relationship_reference_candidate_keys,
// package_manifest_consumption_keys, package_registry_identity_keys)
// explicitly, by (scope_id, generation_id) before the generation delete and
// by the page's fact ids on the over-limit chunk path, in that table order
// (#7420), so no fact delete relies on their per-fact foreign key cascade.
// Migrations 188 to 190 dropped those foreign keys, so these explicit key
// sidecar deletes are what keep the sidecars free of orphan rows.
// Before that transaction opens, each pass pre-deletes its candidates' search
// index terms and documents in committed batches through the
// search/index/retention leaf (#7427) and admits only generations that
// drained and whose per-generation advisory lock it takes. Migration 191
// dropped the terms generation foreign key, so no terms statement runs under
// the scope lock, and the documents cascade finds no row.
// FactStore kind-filtered reads load the first 500-row page directly and, on
// full first pages, scan tail fact_ids once and hydrate bounded PK chunks (#12963) in the same facts.Envelope metadata shape as full fact loads. FactStore also implements factload.ScopeGenerationFactKindLoader (#13036, generation_pair_facts.go): one UNNEST/WITH ORDINALITY + LATERAL statement reads one fact kind for many (scope, generation) pairs in pair order with closed-enum domain_family pruning (all eight on unknown kind), no LIMIT or tombstone filter, and protected static snapshot support, matching per-pair ListFactsByKind. Fact writes remove
// JSONB-incompatible U+0000 characters without changing literal source text
// such as `\u0000`. Payload value filters are available only for top-level
// payload fields that are part of a reducer domain's truth contract. Active
// CI/CD artifact-patch reads treat the newest older normal run generation as
// the ancillary-evidence lower bound. Exact live artifacts may recover an older
// ci.run anchor, while artifact tombstones remain negative stable-key controls
// and never add an omitted run to the rebuilt snapshot. Active code-call symbol
// definition reads join through ingestion_scopes.active_generation_id and only
// return non-tombstoned file facts whose parsed definitions match the requested
// stable symbol allowlist. Shared projection intent writes use bounded multi-row upserts so
// high-cardinality package, code-call, and correlation facts reduce Postgres
// round trips without changing idempotency semantics.
// Exact shared-intent retries preserve completed_at; generation-scoped refresh
// history prevents an older completion from opening a later generation's
// repo-wide retract fence when source_run_id is reused. The one write that
// clears completed_at is RefinalizeScopeProjections, and only for the
// generations a disaster-recovery rebuild is replaying: the shared partition
// workers drain completed_at IS NULL, so a rebuild that could not reopen those
// rows would restore source-local structure and leave every shared edge family
// missing. That reset also deletes the succeeded reducer work items and the
// graph projection phase rows for the same generations, in one transaction with
// the projector re-enqueue.
// Relationship evidence backfill reads latest file/content facts plus
// gcp_cloud_relationship facts so cloud provider relationships without file
// content can still flow through the resolver's catalog-admission contract.
// Streaming commit-time relationship discovery remains repository-scope only.
// LoadSecretsIAMTrustChainEvidence expands active facts frontier-only through
// explicit redaction-safe anchors only (Kubernetes service-account joins, AWS
// and GCP identity fingerprints, Vault policy/path joins, and the ARN or email a Vault
// cloud auth role binds exactly, #12263), driving from the partial index
// fact_records_secrets_iam_trust_chain_idx (migration 495) over the consumed kinds only.
// New hops update the SQL predicate, index predicate, and extractor in lockstep, never broad-scan.
// PackageRegistryIdentityLocker uses transaction-scoped advisory locks to
// coordinate package UID graph writes across projector processes; callers must
// acquire sorted, de-duplicated keys and keep the protected callback bounded to
// the canonical graph write.
// Package correlation indexes cover reducer ownership, publication, and
// consumption fact rows under package_id and repository_id anchors; their v2
// names force existing databases to build the expanded publication predicate.
// Service-catalog correlation indexes cover exact repository IDs and ambiguous
// candidate repository IDs so repository-scoped API and MCP reads stay bounded
// while explaining ambiguous catalog evidence.
// Container-image identity active reads stream each scope's active
// generation over fact_records_identity_epoch_scope_gen_idx (migration 418,
// #13184), so an OCI scan can re-evaluate existing runtime references
// without scanning superseded generations or unrelated facts.
// Documentation fact readbacks use visible finding, source, packet, and
// target-reference indexes so repo- or service-scoped documentation queries can
// distinguish raw target facts from admissible findings without a broad JSONB
// scan.
// Eshu search-document reads use reducer-maintained BM25 postings and stats for
// the active generation so API/MCP semantic-search requests do not rebuild a
// full repository corpus index. Vector metadata rows track additive ANN build
// state and vector value rows persist derived numeric embeddings by active
// generation, model, content hash, and index version without changing API/MCP
// query behavior.
// EshuSearchVectorScopeStateStore lists active curated search-document scopes
// from versioned projection/scope state and exact-checks readiness against the
// persisted search-index projection. Vector metadata and value batch writes
// carrying a projection revision and build fence are accepted only for the
// current active generation, ready projection, building vector scope, and
// projected document content hash. EshuSearchVectorPendingStore retains the
// retired corpus-wide fact scan only as an equivalence-test reference; neither
// store builds vectors itself.
// reachabilitystore.CodeReachabilityStore (reachabilitystore child package,
// internal/storage/postgres/code/reachability) persists reducer-materialized
// code reachable-set rows keyed by active generation plus per-repository
// completion watermarks so dead-code reads can use a standing lookup before
// falling back to completed relationship intents, and empty reachable-set
// snapshots still make durable progress.
// FactStore.LoadIncidentRoutingRawEvidence serves the PagerDuty incident-routing
// graph materialization domain by returning the raw incident and routing fact
// envelopes undecoded (the reducer decodes them through the typed
// sdk/go/factschema seam) plus the Terraform-source PagerDutyDeclaration content
// rows resolved through a bounded service-name allowlist. Current source-run
// history lookups let chunked code-call projection avoid retracting edges
// written by earlier chunks from the same accepted run. StatusStore also runs
// the bounded Terraform-state admin queries via
// statestore.ReadTerraformStateAdminEvidence (terraform/state/status.go): one
// row per state_snapshot scope keyed by safe locator hash, plus up to
// tfstate.MaxRecentWarnings recent warning_fact rows per locator so the
// admin status surface shows tfstate liveness without scanning the fact stream.
// PostgresTerraformBackendQuery and PostgresDriftEvidenceLoader serve the
// reducer's Terraform config-vs-state drift handler: the first answers
// tfstatebackend.TerraformBackendQuery from durable parser facts (recomputing
// each row's locator hash with terraformstate.ScopeLocatorHash so the join
// stays aligned with the version-agnostic state-snapshot scope ID — see
// issue #203) so the resolver can deterministically pick the latest sealed
// config commit owning a state snapshot. It shares the Terraform backend
// candidate helper (terraformBackendCandidatesFromContext ->
// terraformstate.EvaluateBackendConfig) with graph discovery, including
// same-module literal variable/local recovery and the fail-closed treatment
// of unresolved backend expressions, so discovery and config-owner lookup
// cannot disagree on a locator. The two callers deliberately diverge on one
// input: PostgresTerraformBackendQuery's query joins the repository fact's
// local_path and threads it through as repoLocalPath so a bare
// `backend "local" {}` block can resolve ownership against Terraform's own
// default state-file location (issue #5594); the discovery-reading callers in
// tfstate_backend_filter.go pass "" instead, because reading an arbitrary
// local state file still requires explicit operator approval regardless of
// backend-config content (see TerraformStateBackendFactReader's
// localStateCandidates/ApprovedLocalCandidates gate) — EvaluateBackendConfig
// treats a blank repoLocalPath as "no candidate", never a guess. The second
// performs the four-input join across terraform_resources (config), the active
// terraform_state_resource rows, the prior generation (skipping the prior lookup when current serial is
// zero), and prior-config-snapshot addresses (the union of declared
// addresses across the most recent PriorConfigDepth prior repo-snapshot
// generations). Row construction is split across three sibling files:
// tfstate_drift_evidence_config_row.go provides configRowFromParserEntry,
// which maps each HCL-parser terraform_resources entry to a
// tfconfigstate.ResourceRow by copying the flat dot-path attributes map and
// decoding unknown_attributes; tfstate_drift_evidence_state_row.go provides
// stateRowFromCollectorPayload and flattenStateAttributes, which decode the
// collector payload and recursively produce a flat dot-path map so singleton
// repeated blocks (e.g. versioning, server_side_encryption_configuration)
// produce paths that match the parser's config-side dot-path form;
// tfstate_drift_evidence_prior_config.go provides loadPriorConfigAddresses,
// which walks prior repo-snapshot generations, builds one module-prefix map
// per prior generation, and returns the address set used by mergeDriftRows to
// set PreviouslyDeclaredInConfig=true on state-only addresses — activating
// removed_from_config classification as of issue #168. The dot-path encoding
// produced by coerceJSONString and flattenStateAttributes must stay
// byte-identical to ctyValueToDriftString in go/internal/parser/hcl/terraform_resource_attributes.go; the
// classifier's value-equality check depends on both sides agreeing at the
// leaf level. IngestionStore.EnqueueConfigStateDriftIntents is the bootstrap
// Phase 3.5 trigger that enqueues one config_state_drift reducer intent per
// active state_snapshot:* scope and records
// eshu_dp_correlation_drift_intents_enqueued_total for enqueue-volume
// diagnostics.
// PostgresAWSCloudRuntimeDriftEvidenceLoader serves the reducer's AWS
// runtime drift handler: it loads current aws_resource facts for one AWS
// scope generation, joins only active terraform_state_resource facts whose
// attributes.arn is in that AWS allowlist, resolves each state_snapshot
// backend to the owning config snapshot, and reuses the Terraform
// config-resource loader to decide whether a state-backed resource is truly
// absent from config. Unresolved backend ownership produces unknown-management
// evidence and ambiguous backend ownership produces ambiguous-management
// evidence because config absence is not proven.
// PostgresMultiCloudRuntimeDriftEvidenceLoader serves the reducer's
// provider-neutral runtime drift handler: it loads observed AWS, GCP, and Azure
// inventory facts for one scope generation, resolves each provider raw identity
// into the shared cloud_resource_uid keyspace, joins active
// terraform_state_resource facts whose provider-native identity re-resolves to
// the same uid, and reuses the AWS loader's state-backend config resolution to
// decide config presence. It keys every layer on the canonical uid instead of an
// ARN so AWS, GCP, and Azure share one drift path, and it never fabricates a uid
// for an identity that cannot key into the shared keyspace.
// AWSCloudRuntimeDriftFindingStore is the fact-backed read side for that
// publication path; it rejects unscoped filters, keeps reads on the active
// generation, validates account and region values before building 3-part
// exact / 4-part prefix scope predicates (avoiding region-prefix collisions),
// and caps direct list pages at 500 rows so internal callers cannot bypass
// the query API's bounds. Decode-failure logs use telemetry safe-resource
// fields so operator logs correlate rows without raw cloud identifiers.
// SBOM/attestation attachment readers use the same active-generation keyset
// page shape, with referrer-subject, subject-digest, document, document-digest,
// and status indexes so MCP/API reads stay digest-first and bounded.
// TenantWorkspaceGrantStore (tenantstore child package) persists the additive
// hosted isolation control plane: tenants, workspaces, scope grants, and
// repository grants. It stores opaque IDs plus redacted display-handle hashes,
// requires tenant/workspace bounds on reads, filters out inactive, tombstoned, not-yet-effective, and
// expired rows inside SQL, and keeps repository grants joined to an active
// scope grant so later read enforcement cannot widen beyond source-scope
// truth. PrimaryWorkspaceForTenant resolves a tenant's single active
// workspace_id for callers that hold a tenant-scoped record with no workspace
// of its own (a DB-backed OIDC provider login-start); it fails closed with
// ErrTenantWorkspaceAmbiguous when a tenant has more than one active workspace
// and ErrTenantWorkspaceNotFound when it has none, so the caller must require
// an explicit workspace_id rather than guess.
// ScopedAPITokenStore adds the default-off hash-only token registry for that
// control plane. It stores bearer-token digests, scoped subject hashes, expiry,
// revocation, and policy revision hashes while relying on the tenant/workspace
// tables for active boundary checks.
// BrowserSessionStore adds server-managed dashboard session persistence for the
// API console. It stores only session and CSRF digests, copies the active
// workspace policy revision when a scoped-token registry entry omits optional
// audit metadata, and rejects resolution if the tenant, workspace, expiry,
// revocation, CSRF proof, or policy revision no longer matches.
// IdentitySubjectStore owns the user-management schema for users, provider
// configs, external subject links, email history, credential hashes, MFA factor
// handles, memberships, roles, grants, sessions, service principals,
// service-principal role assignments, and token metadata. Local identity writes
// stay hash-only: first-owner bootstrap is advisory-lock serialized, invited
// signup row-locks the invite, failed-attempt lockouts increment atomically,
// and break-glass recovery windows are consumed on session creation.
// OIDCLoginStore persists hash-only Authorization Code state and resolves
// external group hashes through active Eshu role, scope, and repository grants
// at login time without storing raw provider tokens or group names.
// SAMLSSOStore adds hash-only AuthnRequest and replay ledgers for SAML browser
// login. IdentitySubjectStore resolves SAML external subjects from hash-only
// provider, subject, and group-claim inputs through active provider, user,
// membership, role, and all-scope role-grant rows. These paths keep raw SAML
// assertions, NameID, group values, certificates, provider secrets, and IdP
// metadata XML out of Postgres. WorkflowControlStore persists optional
// tenant/workspace/policy revision identity on workflow work items; guarded
// planning treats that identity as part of target eligibility, and claim
// heartbeat/complete paths re-check active tenant scope grants before accepting
// stale hosted work. IngestionStore re-checks and locks the same active tenant
// grant before claimed source facts are written, so grant revocation waits for
// the commit transaction instead of racing past it.
// WorkflowControlStore.CreateRunWithWorkItemsRecordingBaselinePlans is the
// guarded admission plus the NVD baseline per-year plan rows (#10828): the same
// transaction and per-instance advisory lock, one extra upsert after the
// work-item insert for the chunks the insert accepted, and nothing for a chunk
// the guard or the insert dropped.
//
// State-only addresses absent from the prior-config address set keep
// PreviouslyDeclaredInConfig=false and surface as added_in_state — the
// conservative outside-window fallback for operator-imported resources or
// addresses first declared beyond the depth window. The drift queries gate
// on jsonb_array_length > 0 so files whose parser buckets are empty (the
// base-payload default) are not scanned.
// Terraform-state admin status warning reads also carry warning
// severity/actionability from fact payloads so API status can distinguish
// blocking source evidence from accepted parser guardrails without inspecting
// raw warning fact history.
//
// As of issue #169 the loader also walks terraform_modules facts within the
// active commit anchor and builds a callee-directory to module-prefix map
// (tfstate_drift_evidence_module_prefix.go) so resources declared inside a
// local-source module {} block join on the canonical state-side address
// shape `module.<name>[.module.<name>...].<type>.<name>`. Local sources only
// in v1; registry, git, archive, and cross-repo sources fall back to
// added_in_state with a per-call increment of
// eshu_dp_drift_unresolved_module_calls_total{reason}. Module renames across
// generations increment that counter with reason module_renamed once per prior
// generation and callee path. The module-prefix helpers normalize
// forward-slash paths exclusively (path package, not
// path/filepath) because terraform_modules.path is a Postgres-stored string,
// not a live filesystem path.
// WebhookTriggerStore (webhookstore child package) persists provider webhook
// trigger decisions in webhook_refresh_triggers, deduplicates refresh requests
// by refresh_key, moves a prior ignored row back to queued when a later accepted
// delivery has the same refresh key, claims queued triggers with FOR UPDATE SKIP LOCKED in
// received_at order, records handed-off rows or failed rows with failed_at,
// and preserves merged pull-request provenance without making repository or
// graph freshness claims.
// incidentfreshnessstore.IncidentFreshnessStore persists PagerDuty and Jira webhook wake-ups in
// incident_freshness_triggers, coalesces duplicate source events by
// freshness_key, claims queued rows with FOR UPDATE SKIP LOCKED, and records
// coordinator handoff or failure without storing provider payloads or emitting
// facts. ReducerQueue readiness gates keep EC2 internet-exposure work waiting
// for the EC2 instance CloudResource canonical-nodes phase before graph writes
// are claimed.
// StatusStore.ListGenerationLifecycle serves the bounded generation lifecycle
// drilldown: a paged_generations CTE selects one ordered page (observed_at DESC,
// generation_id ASC) of scope_generations joined with ingestion_scopes first,
// then joins correlated LATERAL rollups over fact_work_items (queue counts and
// latest failure) and active aws_warning facts in fact_records (seeking
// fact_records_scope_generation_idx) strictly for the bounded page rows. It
// fetches the page limit plus one row to set Truncated and clamps the requested
// limit through the status filter so a broad scan cannot return an unbounded
// payload.
// StatusStore.ComputeChangedSinceDelta serves the bounded repository-scope
// changed-since delta. It resolves the scope and its current active generation,
// resolves the prior generation named by since_generation_id or observed at or
// before since_observed_at, then diffs the two fact_records sets keyed by
// (scope_id, generation_id, stable_fact_key) via a FULL OUTER JOIN on
// (fact_category, stable_fact_key) using SHA-256 of a normalized payload for
// payload identity: content_entity object payloads drop the per-run indexed_at
// stamp, and reducer-derived kinds (fact_kind starting with reducer_) are
// excluded from every scan because they track reducer scheduling, not
// repository change. Counts are exact per category and verdict (added,
// updated, unchanged, retired, superseded). One statement evaluates the diff
// once and returns each non-empty bucket's count with its first sample keys,
// ordered by stable_fact_key and capped at the sample limit plus one to set
// Truncated. An unknown scope returns an empty ScopeID, an unresolved since
// reference returns an empty SinceGenerationID, and a scope with no current
// active generation returns Unavailable so callers never read zero deltas as
// confident truth.
// ReducerInputInvalidFactStore persists durable reducer_input_invalid_facts
// rows (issue #4630) and implements factdecode.QuarantinedFactWriter directly,
// mirroring GraphProjectionPhaseStateStore's direct implementation of
// gpphase.PhasePublisher. WriteQuarantinedFacts batches records
// into bounded multi-row INSERT statements with an ON CONFLICT (scope_id,
// generation_id, fact_id, missing_field) DO NOTHING clause, so replaying the
// same reduction (a retried intent or a re-projected generation) converges on
// one row per fact/field rather than duplicating it or erroring.
//
// ProjectorQueue.ChangedSinceJournalEnabled (#7127 PR-3b, off by default)
// makes Ack journal the activation it commits into the changed-since ledger
// (changed_since_activations, source 'ack') in the same transaction, gated by
// the shared side of the journal pass's try-only advisory key
// (linksfreshnessstore.AckJournalGateSQL). Off, Ack sends exactly the
// statements it sent before.
//
// ConfigStateDriftRuntimeTrigger addresses the runtime delta-trigger gap
// EnqueueConfigStateDriftIntents' doc comment anticipated (issue #5593): a
// terraform_state_snapshot landing outside a bootstrap-index pass was never
// drift-evaluated until the next bootstrap run, because bootstrap's Phase 3.5
// sweep was the only producer of config_state_drift reducer intents. Wired
// only on the ingester's ProjectorQueue (never bootstrap-index's — see
// ProjectorQueue.ConfigStateDriftTrigger's doc comment), it enqueues one
// config_state_drift intent through the same ReducerIntentWriter contract
// immediately after a state_snapshot:* scope generation activates via Ack,
// using the identical (scope_id, generation_id, domain) shape the bootstrap
// sweep uses so the two producers dedupe against each other through the
// reducer queue's existing ON CONFLICT DO NOTHING work_item_id fence rather
// than racing to write different rows. This still leaves one race: a
// state_snapshot scope can activate before the config-side repo that owns
// its backend has synced its own terraform_backends fact, which the resolver
// reads directly (tfstate_backend_canonical.go) with no dependency on this
// generation's own correlation.
//
// Repository Terraform config changes (#12217): ConfigStateDriftRuntimeTrigger also
// implements ConfigStateDriftRepositoryTrigger. When an activated scope.KindRepository
// generation changes HCL TerraformBackend or TerraformResource facts (or removes a
// declared backend or last .tf file) relative to config_state_drift_repo_reopen_fingerprints
// (migration 434), it evaluates union(prior backend_targets, current backends) via one
// batched canonical ownership scan (ListTerraformBackendsByLocators) and inside a single
// lock-ordered bounded retry tx flags claimed/running items with cross_scope_replay_required,
// reopens succeeded items, enqueues absent items, and upserts/deletes the fingerprint row
// fenced on active_generation_id, emitting bounded RepoReopenOutcomes telemetry; ambiguous or
// unowned targets stay skipped unless previously declared and released. A failed trigger records
// config_state_drift_repo_reopen_pending (migration 535, #12248 Wave 2A), which the catch-up
// sweep claims and retries with backoff so an idle repository's failed reopen still converges.
//
// RelationshipStore.GetResolvedRelationshipsForReposWithCorpusFence fuses the
// corpus-completeness fence and the by-repos resolved read into one statement
// (a MATERIALIZED fence CTE LEFT JOINed to the read), so the verdict and the
// rows share one READ COMMITTED snapshot (#6740).
//
// RunDeferredRelationshipMaintenanceForPartitions (#7584, #11942 Stage 2B) runs
// targeted maintenance from the whole pass's shipped queries under the current
// catalog, stamping deferred_backfill_partition_memo solely for contributing
// partitions and returning typed outcomes (published, not_active, inapplicable,
// retry). aws_cloud_runtime_drift, container_image_identity, and both
// kubernetes correlation/topology reopens use changed-evidence gates (#12231
// epochs). RelationshipBackstopStore drives
// backstop.Runner, and RelationshipStore exposes
// ListPriorActiveResolvedReposForScope so CrossRepoRelationshipHandler wakes
// both newly resolved and retracted target repos after activation commit.
//
// Operator repository retirement fences and purges derived scopes with it
// (mapped by repo id), pre-fences Go evidence before nulling active_generation_id
// (#11357; ProjectorQueue.Fail mirrors this for active non-spared Go scopes),
// and refuses commits under an open tombstone (derived-scope-retirement.md).
//
// ReconcileCollectorInstances writes each collector instance's
// extension_hosted and scan interval projection in the same upsert as its
// configuration, derived from the jsonb-canonical text by the helper the
// status reader shares, at CollectorInstanceProjectionVersion.
// ReconcilePublicAdvisoryRegistrations sends the same projection on each
// element, and migration 368's reconcile_public_advisories_v1 stores it on the
// public-advisory-owned rows the migration 254 fence hides from the
// coordinator. RepairCollectorInstanceProjections is a single-row
// compare-and-set sweep of rows whose generated projection_current flag is
// false; a miss whose row is unchanged counts as suppressed by a row trigger, not raced. Under the same gate it counts AckedDisabledNotCurrent (#11755): disabled or deactivated rows still not current that a hosted-sensitive acknowledgement names, decided in Go by BoundedFailureClassForInstance. BackfillCollectorInstanceProjections runs the sweep as the owner role from bootstrap-data-plane and returns ErrCollectorInstanceProjectionBackfillSuppressed when a row is still suppressed. NewProjectedTerminalFailureAckStore reads only the projection
// columns and refuses an enabled live row that is not current. See
// terminal-failure-acknowledgement.md (#11715, #11666).
//
// The Gen-1 supports backfill, its readiness gate and its old-writer
// dirty-fence drain retired in #12921: migration 358 write-stops finding
// facts in fact_records, so the impact writer's maintainer is the only way a
// support comes to exist, and readers serve
// supply_chain_impact_finding_supports unconditionally. The marker table
// stays for the live online fills (known_exploited #12366, owner-scope v2),
// whose shared marker statements live in impact_supports_fill_marker.go. The
// retired key-presence fill marker no longer gates the keyed or oversize
// full-sweep TOP-1 path (#11691 dropped key_presence guards;
// known_exploited_fill_v1 is the sole TOP-1 gate).
//
// SupplyChainImpactOwnerScopeFill (#11943 Stage 2A) backfills owner_scope_id on
// pre-Stage-1 supports under marker supply_chain_impact_owner_scope_fill_v1 at
// contract_version=1, walking
// partial index 412 in 500-row conflict-domain-locked chunks with atomic cursor
// advance, WAL/lag/index-build pacing, and 20k-sliced IS DISTINCT FROM verify
// (keeping unanchored vuln-intel:// rows empty). SupplyChainImpactAssetDirtyTriggerConsumer
// drains supply_chain_impact_asset_dirty_triggers via multi-worker FOR UPDATE
// SKIP LOCKED claim leases, durable fact_work_items reopen/enqueue handoff, and
// lease-fenced CAS delete/release/backoff where dirty_version owns retries and
// separates requeued bumps from lease_lost takeovers.
//
// SupplyChainImpactWinnersStore.ResweepWinnersUnlessCurrent runs the guarded
// winners full as a bounded sweep (#11119): a start transaction, short batch
// transactions over an identifier-edged cursor persisted in the
// supply_chain_impact_winners_full_sweep row (migration 371), and one final
// transaction, the only one that stamps the watermark and the contract. Each
// step runs under a 55 s deadline. Every call slow-starts the copies budget at
// WinnersFullSweepMinCopies, and a batch that aborts on statement_timeout or
// that deadline retries the same cursor at half the budget; at the floor the
// abort is the call's error. A killed batch rolls back alone, and the next
// call on any instance resumes at the cursor. No maintainer route reaches the
// single-transaction full (ResweepWinners keeps it): a closed supports gate
// writes nothing, ResweepWinnersUnlessNewer runs the sweep with the
// supports_ready reason, and ResweepWinnersKeyed starts the sweep past the keyed cap or #11442 scanned-volume escape (oversize single-identifier batches rank via TOP-1 index-only scan + winner-only point lookup once the known_exploited fill marker completes) and continues a running one. The start records the scope marks it
// sees, and the final transaction drains the ones whose version still
// matches. A start runs only in a transaction whose own staging collapse was
// not budget-truncated; otherwise that collapse commits as a prefold step
// (#11836). A keyed tick expands its admitted scope pairs oldest first from
// the supports plain identifier columns up to ChunkMaxScopeRows supports rows;
// the pairs it defers stay queued with the watermark under them. The pre-524 fact_records.domain_family backfill loop and backfill/domain/family subpackage are retired (#12922); ApplyBootstrap keeps its pre-515 deferral probe on FactRecordsDomainFamilyBackfillMarker so migrations 515, 516, 517, 517b defer without receipts while residual NULL rows remain, while 524 is never deferred and /readyz never falls back to 514 for it. Migration 523b (#12940) lets a pure NULL -> family UPDATE pass the three fact_records stop-write trigger functions (358, 092, 513) and skip the 338 supports and 139 package-manifest dirty marks; every other write still raises or marks as shipped. Migration 531 (#12920, post-soak) drops the whole cutover scaffolding the deleted partitionbackfill subpackage drove (delta and backfill side tables, the delta-capture function, the shadow and rollback objects, and both staging schemas) behind a fail-closed partitioned guard, and migration 530 prunes container_image_identity_current_supports to the reducer_derived leaf via domain_family; a populated pre-524 database can therefore no longer converge with a post-531 binary and must complete its 524 cutover on a pre-531 build first. ListScopeCodeImportFileFacts (#12994, #13008) projects scope-local file payloads in SQL via single-detoast LATERAL + pre-LATERAL first-page LIMIT and (domain_family = 'code' OR domain_family IS NULL) pruning with O(N) tail-keys PK hydration. ListScopeContainerImageContentEntityFacts (#12993) loads scope-local git content_entity rows carrying container_images metadata via WITH candidates AS MATERIALIZED anchored on fact_records_identity_epoch_scope_gen_idx (migration 418). ListScopeWorkloadCandidateFacts and ListScopeOverlayEnvironmentFileFacts (workload_candidate_precondition.go, #13003) apply single-detoast lateral jsonb_to_record projection and pagination to workload-candidate and overlay-environment file reads. QueueObserverStore reads drive from outstandingActiveFactWorkItemsCTE and activeWorkSummaryQuery gates its grouped scope-state LATERAL probe via activeWorkSummaryScopeStateCTEs so idle scopes skip scope_generations probes (#11233).
package postgres

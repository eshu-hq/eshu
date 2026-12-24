# Scope

## Purpose

`scope` defines the durable identity for source-local scopes and the lifecycle
of their generations. Every fact, work item, and graph projection in Eshu is
anchored to an `IngestionScope` and a `ScopeGeneration`. Without these types,
the pipeline cannot determine which source produced an observation or whether
it belongs to the current authoritative snapshot.

## Ownership boundary

Owns scope identity enums (`ScopeKind`, `CollectorKind`, `TriggerKind`), the
generation lifecycle enum (`GenerationStatus`) and its transition table, and
the `IngestionScope` and `ScopeGeneration` value types with their validation
and transition methods. Postgres rows for scopes and generations live in
`internal/storage/postgres` and use these types as their in-memory shape.

## Generation lifecycle

```mermaid
stateDiagram-v2
  [*] --> pending
  pending --> active : MarkActive
  pending --> failed : MarkFailed
  active --> superseded : MarkSuperseded
  active --> completed : MarkCompleted
  active --> failed : MarkFailed
  superseded --> [*]
  completed --> [*]
  failed --> [*]
```

`GenerationStatusSuperseded`, `GenerationStatusCompleted`, and
`GenerationStatusFailed` are terminal. `GenerationStatus.IsTerminal` reports
this. `TransitionTo` enforces the table; forbidden transitions return an error.

## Exported surface

**Enums**

- `ScopeKind` — `KindRepository`, `KindAccount`, `KindRegion`, `KindCluster`,
  `KindStateSnapshot`, `KindEventTrigger`, `KindDocumentationSource`,
  `KindContainerRegistryRepository`, `KindPackageRegistry`,
  `KindVulnerabilityIntelligence`, `KindSBOMAttestation`,
  `KindSecurityAlert`, `KindPagerDutyAccount`, `KindJiraSite`,
  `KindScannerWorker`
- `CollectorKind` — `CollectorGit`, `CollectorAWS`, `CollectorTerraformState`,
  `CollectorWebhook`, `CollectorDocumentation`, `CollectorOCIRegistry`,
  `CollectorPackageRegistry`, `CollectorVulnerabilityIntelligence`,
  `CollectorSBOMAttestation`, `CollectorSecurityAlert`, `CollectorCICDRun`,
  `CollectorPagerDuty`, `CollectorJira`, `CollectorScannerWorker`,
  `CollectorSemanticExtraction`, `CollectorKubernetesLive`,
  `CollectorVaultLive`, `CollectorPrometheusMimir`, `CollectorTempo`,
  `CollectorGrafana`, `CollectorLoki`, `CollectorCloudflare`
- `AllCollectorKinds()` — every `CollectorKind` in a stable, deterministic order;
  the single source of truth for tooling that enumerates the full collector
  fleet (readiness reports, promotion proofs, fleet hygiene)
- `TriggerKind` — `TriggerKindSnapshot`
- `GenerationStatus` — `GenerationStatusPending`, `GenerationStatusActive`,
  `GenerationStatusSuperseded`, `GenerationStatusCompleted`,
  `GenerationStatusFailed`; methods: `Validate`, `IsTerminal`

**Scope ID vocabulary**

- `GitRepositoryScopePrefix` — the scope id prefix the git collector writes
  for repository scopes; the single source every builder and reader names
  (#7879). `recovery.GitRepositoryScopePrefix` and (through it)
  `querycontract.GitRepositoryScopePrefix` alias it.

**Types**

- `IngestionScope` — source-local scope identity: `ScopeID`, `SourceSystem`,
  `ScopeKind`, `ParentScopeID`, `CollectorKind`, `PartitionKey`,
  `ActiveGenerationID`, `PreviousGenerationExists`, `Metadata`. Methods:
  `Validate`, `HasPriorGeneration`, `MetadataCopy`.
- `ScopeGeneration` — one observed snapshot: `GenerationID`, `ScopeID`,
  `ObservedAt`, `IngestedAt`, `Status`, `TriggerKind`, `FreshnessHint`,
  `SourceCommitSHA`, `IsDelta`, `DeltaBaselineCommitSHA` (the #7319 fence
  commit), `DeltaUnionBaseCommitSHA` (the #8780 union-base commit a cumulative
  delta was diffed from; `Validate` rejects it on a full), `ReconcileReason`
  (the forced reconcile reason; never blanks the hint, #7978), and
  `DefaultBranchChanged` (#7678, always stored), `PreparseIdentity` (the
  snapshot's pre-parse identity, #7978 follow-up), and `PreparseIdentityDropped`
  (a runtime-only `*atomic.Bool` the git fact stream sets when it dropped a file
  it could not read; the store then keeps the identity off and marks the row
  `stream_dropped`; never persisted), and `SecurityAlertTargetSet` (the
  repositories a security-alert generation collected, #8838; persisted in the
  generation payload). Methods: `Validate`, `ValidateForScope`, `IsTerminal`, `CanTransitionTo`,
  `TransitionTo`, `MarkActive`, `MarkCompleted`, `MarkSuperseded`, `MarkFailed`.
- `SecurityAlertTargetSet` — the sorted, deduplicated slug set
  (`NewSecurityAlertTargetSet`, `Slugs`, `JSON`, `Hash`, `IsZero`), held as
  canonical JSON so `ScopeGeneration` stays comparable. The zero value records
  no set; a set built from no slugs is a recorded empty set.
  `SecurityAlertTargetSetPayloadKey` and `SecurityAlertTargetSetHashPayloadKey`
  name its payload keys for the ingestion store and the query read.
- `CollectorKind` constants and `AllCollectorKinds` live in `collector_kind.go`.
- `FullReconcileState` — the reconciliation sweep's view of one scope's full
  (non-delta) generations: the newest activated full generation
  (`HasProjectedFull`, `LastProjectedFullAt`) and the newest full generation of
  any status (`HasLatestFull`, `LatestFullAt`, `LatestFullStatus`,
  `LatestFullProjected`). `internal/storage/postgres` fills it and the git
  collector's sweep decides on it (#7288); it carries no behavior. While the
  newest activated full is still active, a reconcile re-projection request
  (#7978) counts as its `LastProjectedFullAt`. `LastProjectedFullCommitSHA` and
  the `Active*` fields let a delta sync reuse it as its baseline (#8780).
- `DeltaSyncBaseline` — what a git delta sync diffs from (#8780): the active
  generation's commit and delta flag, and the newest activated full's commit
  (the union base).
- `NewTerraformStateSnapshotScope` — builds a stable `state_snapshot` scope from
  backend kind and locator hash. The embedded locator hash is version-agnostic
  by design and MUST stay aligned with `terraformstate.ScopeLocatorHash`; the
  drift resolver compares the two byte-for-byte (issue #203).
- `NewTerraformStateSnapshotGeneration` — builds the pending generation for one
  Terraform state serial and lineage.

See `doc.go` for the full godoc contract.

## Dependencies

Standard library only (`fmt`, `strings`, `time`).

## Telemetry

This package emits no metrics, spans, or logs.

## Gotchas / invariants

- `PreviousGenerationExists` is the reliable gate for "skip cleanup after a
  failed first attempt." `ActiveGenerationID` is not — a scope whose first
  generation failed never gets an active generation ID, yet still has a prior
  generation row.
- `ScopeGeneration.IngestedAt` must not precede `ObservedAt`. `Validate`
  rejects this ordering.
- `ScopeGeneration.DeltaUnionBaseGenerationID` is projection-time only and
  never persisted (`json:"-"`). The projector sets it from the fact load that
  built a delta's #7797 union, just before `Project`, and the fact boundary
  accepts that base's rows (#8779). `ValidateForScope` rejects it on a
  non-delta generation or when it names the generation itself.
  `DeltaUnionChained` rides the same path for the `build_projection` log only
  (#8780) and is never persisted.
- `TransitionTo` validates the generation before checking the transition table.
  A generation with blank identifiers or a zero timestamp returns an error from
  `Validate` before the transition check runs.
- `MetadataCopy` returns nil for empty maps. Callers that need a non-nil empty
  map must allocate their own after the copy.
- `IngestionScope.Validate` rejects blank `PartitionKey`. Every scope must have
  a non-blank partition key even when the collector does not use partitioning.
- `ParentScopeID` must differ from `ScopeID` when set. Self-referential parent
  pointers are rejected by `Validate`.
- Terraform state scope identity stays stable across serials. The scope is
  keyed by backend kind and locator hash; serial and lineage belong to the
  `ScopeGeneration`.
- Scanner-worker scope identity is a bounded analyzer target. It must not carry
  raw repository paths, image names, registry URLs, or other private locators in
  operator-facing retry or dead-letter payloads; use safe locator hashes for
  those diagnostics.
- Semantic-extraction collector identity marks optional model-assisted
  provenance. It must not be treated as a deterministic collector for graph
  promotion, and it must not carry provider keys or raw prompt payloads in
  scope IDs, partition keys, metadata, logs, metrics, or status.
- Jira site scope identity is the provider site target boundary. Issue keys,
  summaries, user identities, and remote-link URLs belong in source facts, not
  in scope IDs, partition keys, or metric labels.

## Related docs

- `docs/public/architecture.md` — scope and generation identity in the pipeline
- `docs/public/deployment/service-runtimes.md` — ingester and projector runtime
  lanes

## SDK alias ownership

Symbols in this package alias `github.com/eshu-hq/eshu-sdk/runtimecontract/scope` for core callers
(eshu-sdk#143 AC3); behavior is owned by the SDK package with zero
behavior change.

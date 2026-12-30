# Facts

## Purpose

`facts` defines the durable Go representations that Eshu writes before graph
projection. An `Envelope` carries one parsed observation from a collector or
parser through the queue, into the projector, and on to the reducer. A `Ref`
identifies the source-local record that produced the fact. These types are the
contract between collection, queueing, projection, and reducer-owned
materialization.

## Where this fits

```mermaid
flowchart LR
    Sources["collectors, parsers, and docs tooling"]
    Envelope["facts.Envelope + facts.Ref"]
    Helpers["fact-kind registries, schema versions, StableID"]
    Store["Postgres fact store and work queues"]
    Projector["source-local projector"]
    Reducer["reducer materialization"]
    Truth["graph/content read surfaces"]

    Sources -->|"source evidence payloads"| Envelope
    Helpers -->|"stable IDs and accepted schemas"| Envelope
    Envelope --> Store
    Store --> Projector
    Store --> Reducer
    Projector --> Truth
    Reducer --> Truth
```

The package defines durable evidence shapes. Projectors and reducers decide how
that evidence becomes graph, content, or query truth.

## Ownership boundary

Owns the durable fact value types and the stable-ID function. Per the ownership
table in `docs/public/reference/source-layout.md`: `go/internal/facts/` — durable fact models and queue
contracts.

This package does not own queue row logic (`internal/queue`), scope identity
(`internal/scope`), graph writes, or Postgres persistence. Those packages
consume these types as their input or storage shape.

## Exported surface

- `Envelope` — the interchange unit that travels from collector to projector.
  Fields: `FactID`, `ScopeID`, `GenerationID`, `FactKind`, `StableFactKey`,
  `SchemaVersion`, `CollectorKind`, `FencingToken`, `SourceConfidence`,
  `ObservedAt`, `Payload`, `IsTombstone`, `SourceRef`.
- `Ref` — the source-local provenance record embedded in `Envelope.SourceRef`.
  Fields: `SourceSystem`, `ScopeID`, `GenerationID`, `FactKey`, `SourceURI`,
  `SourceRecordID`.
- `Envelope.ScopeGenerationKey()` — returns the durable `scopeID:generationID`
  boundary string used by callers to group envelopes by scope generation.
- `Ref.ScopeGenerationKey()` — same boundary string on the ref side.
- `Envelope.Clone()` — deep-copies the envelope including nested `Payload` maps
  and slices; safe to pass to replay pipelines that must not share mutable
  state.
- `DeltaScope`, `ParseDeltaScope`, `OverlayDeltaBase`, and `OverlayDeltaChain`
  — delta repository-scope parsing and deterministic fact overlay.
  `DeltaScope.DeltaIncremental` records whether the delta repository fact
  carries `delta_incremental: true` (incremental `activeCommit..newRef` delta
  vs. legacy cumulative delta). `OverlayDeltaChain` folds a chronological delta
  chain `[D1, ..., Dk]` over a base full generation `F`, fails closed if any
  link lacks a `delta_generation` repository fact, and shallow-clones the final
  delta repository fact on multi-link chains to attach synthesized net
  `delta_relative_paths` and `delta_deleted_relative_paths` without mutating
  caller payloads.
- `RepositoryCatalogOmittedPayloadKeys()` and `ProjectRepositoryCatalogPayload`
  — the repository payload keys (`imports_map`, `git_refs`, and the two delta
  path arrays) the cross-scope repository catalog read leaves out, and the
  in-memory twin of that SQL projection for fakes and differentials.
- `StableID(factType, identity)` — deterministic SHA-256 hex ID derived from
  `factType` and the normalized `identity` map; used to assign a stable fact
  key that survives re-ingestion of the same source record. The
  implementation moved to `internal/facts/encode` so a nested
  family can derive its own ids without importing this package; `StableID`
  forwards to it and the ids are byte-identical, pinned by
  `encode.TestStableIDPinsDerivationBytes`.
- `SubmodulePinStableID(parentRepoID, submodulePath)` — canonical durable fact
  identity key for `submodule.pin` facts, shared by collector emission and
  Ifá/replay verification without coupling core tests to collector packages.
- `CoreFactKinds()` and `IsCoreFactKind(kind)` — the generated aggregate
  registry of core-owned fact kinds used by optional component validation to
  reject extension namespace collisions.
- `DomainFamily`, the eight `DomainFamily*` constants (`code`,
  `documentation`, `cloud_infra`, `identity_secrets`, `kubernetes_runtime`,
  `supply_chain`, `operations`, `reducer_derived`),
  `ErrUnknownFactDomainFamily`, `DomainFamilyForFactKind(kind)`, and
  `AllFactKindDomainFamilies()` — the fail-closed, immutable partition-family
  contract for `fact_records`. Maps 100% of `FactKindRegistry()`,
  extracted `collector-aws-cloud.*` satellite kinds, and documented legacy
  kinds with zero default fallback; blank and unknown kinds return
  `ErrUnknownFactDomainFamily`. The Go trim is ASCII-only (`strings.Trim`
  with `" \t\n\r\f\v"`), matching SQL migration `506`'s
  `btrim(kind, E' \t\n\r\f\v')`, so wider Unicode spaces fail closed on both
  sides; `AllFactKindDomainFamilies` returns an isolated copy of the closed
  map for dynamic parity checks and writer binding.
- `FactKindRegistry()`, `FactKindRegistryEntryFor(kind)`, and
  `ValidateFactKindRegistry(entries)` — the generated fact-kind contract that
  records schema version, lifecycle owner, reducer domain, projection hook,
  admission hook, read surface, truth profile, optional semantic policy gate,
  and no-provider posture for each core fact kind. Registry v1.1 adds three
  optional per-kind fields: `PayloadSchema` (repo-relative path to a checked-in
  JSON Schema artifact under `sdk/go/factschema/schema/`), `DeprecatedIn`, and
  `RemovedIn` (semver deprecation markers). They stay blank on entries that
  have not adopted a typed schema or a deprecation plan. `AdmissionExempt`
  marks a legacy family (the git `file`/`repository` kinds) registered for its
  `PayloadSchema` and core-name reservation but deliberately kept out of
  schema-version admission: an exempt kind carries no schema version and
  classifies as `CompatibilityUnknownKind` exactly as an unregistered kind,
  so registering it does not change how its envelopes are admitted or
  projected. See
  [Fact Schema Versioning](../../../docs/public/reference/fact-schema-versioning.md).
- Documentation fact payloads — source-neutral payload structs and stable-ID
  helpers for documentation sources, documents, sections, links, entity
  mentions, non-authoritative claim candidates, owner references, ACL
  summaries, and evidence references. These now live in
  [`internal/facts/docs`](docs/README.md) as `docs.SourcePayload` and
  friends; the transitional `compat_docs.go` surface was retired
  batch 3 once the last caller moved.
- Semantic evidence payloads — provenance-rich documentation observations and
  code hints emitted by optional semantic extraction. These facts carry source,
  chunk, provider-profile, prompt-version, redaction, policy, confidence,
  freshness, and admission/corroboration state; they are not canonical graph
  truth by themselves.
- Semantic validation helpers — `ValidateSemanticDocumentationObservationPayload`
  and `ValidateSemanticCodeHintPayload` reject missing replay provenance and
  direct model-to-canonical promotion states before a caller persists semantic
  output.
- Fact-family registries — each source family exposes `<Family>FactKinds()` and
  `<Family>SchemaVersion(kind)` helpers. Use them instead of copying literals
  when constructing envelopes or validating component ownership. A nested
  family's pair is declared in its own package and re-exported here by the
  matching `compat_*.go`.
- Supply-chain impact snapshots (`impact_snapshot.go`, `impact_snapshot_fold.go`)
  — the envelope-bearing views the Postgres storage layer produces and the
  supply-chain reducer consumes, so storage constructs them without importing
  an upper package and the reducer names them without a storage import. The
  reducer keeps its historic spellings as type aliases over these names.
  - `AuthorizedStaticSupplyChainImpactLoad`,
    `AuthorizedStaticSupplyChainImpactExpansion` — one static expansion run
    over an authority-filtered snapshot. `Complete` is false when any core
    evidence branch was bounded before a full static set; a nil
    `publicAdvisories` selects the full legacy expansion while a non-nil
    slice selects the static-only snapshot the engaged path merges with
    receipt-backed advisories.
  - `AuthorizedScanImpactEvidence`, `AuthorizedSupplyChainImpactLoad` — one
    loader-authorized target snapshot and the assembled static plus
    target-local load under one protected authority snapshot.
    `ProtectionEngaged` reports whether role policy is installed.
  - `ManifestDependencyView`, `ManifestDependencyGeneration`,
    `ManifestDependencyReader` — one marker pass's generation views and the
    reader the Postgres fan-out store implements.
  - `FileFoldAdder`, `FoldAdd` — the parser-file reachability fold's mutation
    seam; `FoldAdd` fails closed when the snapshot does not implement it.
  - `PayloadBudgetSpent` — the active-load payload budget check; zero is
    unlimited and the crossing page is kept.
- Central schema-version registry — `SchemaVersion(kind)`,
  `SupportedSchemaVersions()`, `ClassifySchemaVersion(kind, candidate)`, and
  `ValidateSchemaVersion(kind, candidate)` dispatch over every per-family schema
  version so reducers, projectors, component activation, and API/MCP/CLI
  diagnostics classify a collector's fact version identically. `Compatibility`
  is `supported`, `unsupported_major`, `unsupported_minor`, or `unknown_kind`;
  unsupported majors are rejected with no silent fallback.
  `IsCanonicalSchemaVersion(version)` is the shared "is this a well-formed
  MAJOR.MINOR.PATCH string" predicate the classifier and the fact-kind registry
  generator both use to reject malformed versions and lifecycle markers. See
  [Fact Schema Versioning](../../../docs/public/reference/fact-schema-versioning.md).

The fact-kind contract source of truth is the typed
`contract.Declare(contract.Family{...})` declaration beside each family's
fact definitions, plus `contract.Bind` declarations beside
reducer implementations. `go/cmd/fact-kind-registry` discovers them
statically and emits `specs/fact-kind-registry.v1.yaml`, the
`specs/generated/fact-kind-registry-contracts.d/` shards and catalog pages,
[`fact_kind_registry.generated.go`](fact_kind_registry.generated.go), and
[`FACT_KIND_REGISTRIES.md`](FACT_KIND_REGISTRIES.md). Public operator-facing
descriptions live in
`docs/public/reference/fact-envelope-reference.md`. See `doc.go` for the full
godoc contract.

## Nested fact families

Issue nested four family groups into their own packages so this
directory drops back under the 40-non-test-`.go`-file cap the `dirgate`
linter enforces (45 before, 27 after). Each nested package owns its family's
contract, including its private-data boundary; read its `doc.go` and
`README.md` rather than this one for the detail.

| Package | Owns |
| --- | --- |
| [`cloud/`](cloud/README.md) | AWS, Azure, GCP, Kubernetes live-cluster, and Terraform state evidence, plus the derived EC2 instance, RDS instance, S3 bucket, and S3 external-principal-grant posture facts |
| [`code/`](code/README.md) | Parser-emitted code-intelligence evidence: dataflow scan markers and per-function records, function taint sources and summaries, resolved intraprocedural and interprocedural taint findings |
| [`docs/`](docs/README.md) | The documentation fact family: sources, documents, sections, links, entity mentions, claim candidates, findings, evidence packets, and the bounded source-ACL vocabulary |
| [`supply/chain/`](supply/chain/README.md) | OCI registry, language package registry, SBOM and attestation, vulnerability intelligence, and vulnerability suppression evidence |
| [`encode/`](encode/README.md) | Shared payload substrate: `StableID` and the pointer/JSON-shape helpers a family's encoders use |
| [`contract/`](contract/README.md) | Dependency-neutral fact-family contract model: the `Family`/`Kind`/`Producer`/`Binding` declarations the registry generator discovers statically |
| [`identity/`](identity/README.md) | The secrets/IAM posture fact family: IAM principals, trust and permission policy statements, Vault and Kubernetes identity evidence, and coverage warnings |
| [`incident/`](incident/README.md) | The incident family: incident-context and incident-routing (PagerDuty/alert-route) source evidence |
| [`semantic/`](semantic/README.md) | Semantic evidence: LLM-assisted documentation observations and code hints |

The `docs/` package is named `docs`, not `documentation`, because `go/build`
excludes every `.go` file in a package named `documentation`; see
`docs/doc.go`. `supply/chain/` is nested rather than glued as `supplychain`
per `docs/internal/naming.md` rule 3, matching `eshu-api`'s `internal/query/supply/chain`.

Those moves kept a transitional compatibility surface in this package
(`compat_cloud.go`, `compat_supply_chain.go`, `compat_code.go`,
`compat_cloud_posture.go`, `compat_docs.go`): every entry was an alias or
a thin forwarder, so a caller that spelled a moved name `facts.X` got the
same type and the same value it did before. moved every
caller onto the nested packages and deleted each emptied entry, so no
compat surface remains — every caller spells moved names `cloud.X`,
`docs.X`, and so on directly. nested the `incident_*.go`
group into `incident/`, the semantic group into `semantic/`, and the
`secrets_iam.go` group into a flat `identity/` package. Nesting
`security_alert.go` and the remaining single-file families is still
open; the cap is already satisfied without them.

## Dependencies

- `internal/facts/cloud`, `internal/facts/code`, `internal/facts/docs`,
  `internal/facts/supply/chain` — the nested fact families.
- `internal/facts/identity`, `internal/facts/incident`,
  `internal/facts/semantic` — the nested fact families.
  This package imports them to build `schemaVersionFamilies`, so the
  dependency runs root → family and never the other way.
- `internal/facts/encode` — `StableID` and the payload pointer/JSON-shape
  helpers shared with the nested families.
- `internal/facts/envelope` (`package factenvelope`) — SDK/internal envelope
  conversion adapter. Unlike the nested fact families above, `envelope/`
  imports root `internal/facts` (the reverse direction, recorded under the
  `cf9956f504` carve-out `from:@children,!self/envelope self` in
  `specs/agents-invariant-audit/imports-2.tsv`) and root never imports it.

Nothing else, except that the supply-impact snapshot declarations
(`impact_snapshot.go`) also name `internal/contract/model/supply` (snapshot
witness and budget shapes) and `internal/contract/fact/load` (the generic
loader seam). Neither contract package imports `internal/facts`, so the
dependency still runs one way. `internal/facts` and everything under it
otherwise depend only on the Go standard library,
`internal/semantic/policy`, and the `sdk/go/factschema` contracts module.

## Telemetry

This package emits no metrics, spans, or logs. Telemetry around fact loading
and processing lives in `internal/projector` and `internal/storage/postgres`.

## Gotchas / invariants

- `OverlayDeltaBase` drops a base row under a delta's touched path only for
  the file-attributable kinds (`deltaUnionFileKinds`): file, content,
  content_entity, parsed_file_data, and the thirteen
  observability kinds the git collector emits per file. Those key on the
  generation id, so stable-key overlay alone kept a changed file's base rows
  beside the delta's. A new per-file kind with a generation-scoped key must
  join the set.

- `Envelope` fields and their types are frozen on-disk contracts. New fields
  must be additive; removing or renaming a field breaks stored rows. The
  `doc.go` contract states this explicitly.
- `CollectorKind` and `SourceConfidence` are part of the durable collector
  contract. `CollectorKind` says which collector family emitted the fact.
  `SourceConfidence` says how Eshu learned it: direct observation, external
  report, inference, or derived materialization. New collector code should set
  both fields explicitly instead of relying on storage defaults.
- `Envelope.Payload` is a `map[string]any`. Callers must not mutate the map
  after passing the envelope to a downstream stage. Use `Clone` when branching
  or replaying.
- Documentation claim candidates are evidence about what documentation says.
  They are not operational truth and must not override source-code, deployment,
  runtime, or graph truth.
- Semantic documentation observations and code hints follow the same evidence
  rule. They are optional semantic output with replay provenance; reducers and
  query surfaces must not promote model output into service, deployment,
  runtime, vulnerability, or infrastructure truth without deterministic
  corroboration.
- Documentation ACL and owner fields are source-reported context. They help
  explain provenance and visibility, but they do not become authorization
  policy inside the facts package.
- `DocumentationACLSummary.SourceACLState` is an optional, bounded source-ACL
  observation using the `allowed|denied|partial|missing|stale` vocabulary shared
  with `semanticpolicy` (see the `SourceACLState*` constants). It is additive and
  backward-compatible: collectors set it only when they observe a real
  access-posture signal at the origin and omit it entirely otherwise — absence
  means "no ACL claim". A denied, partial, missing, or stale observation is never
  upgraded to allowed, and the field carries no raw principals, identities, or
  private URLs. Choosing a conservative default for unobserved sources is a
  disclosure decision reserved for security review and the reducer/query
  surfaces, not the facts package.
- The optional `ACLSummary` on the derived documentation evidence payloads
  (`DocumentationEntityMentionPayload`, `DocumentationClaimCandidatePayload`, and
  `SemanticDocumentationObservationPayload`) carries the same bounded posture
  propagated verbatim from the source/document the evidence was extracted from
  (`BoundedSourceACLState`). A mention, claim, or observation inherits its
  document's observed `source_acl_state` so the docs-evidence projection and
  readbacks carry the posture end-to-end. It is omitted when the document
  asserted no bounded ACL claim. This is factual propagation of an observed
  posture, never a disclosure or enforcement decision.
- Documentation section payloads can carry source-native body content for
  downstream diff generation. Callers must treat that content as sensitive
  source data: persist it only through the fact store and never add it to logs,
  metrics, or stable-ID identity maps.
- `StableID` panics if `json.Marshal` fails on the identity map. Callers must
  not pass identity maps containing non-serializable values.
- `IsTombstone` is set by the collector to signal deletion. Projectors and
  reducers must check this flag before writing graph nodes.

## Related docs

- `docs/public/architecture.md` — pipeline and ownership table
- `docs/public/deployment/service-runtimes.md` — ingester and projector runtime
  lanes

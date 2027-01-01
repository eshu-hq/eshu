# Relationships

## Purpose

`relationships` extracts IaC and provider relationship evidence from fact
envelopes and resolves it into typed cross-repository relationships before
reducer admission. It covers Terraform, Terraform provider schemas, Terragrunt,
CloudFormation (structured `TemplateURL` and cross-stack `Fn::ImportValue`),
Helm, Kustomize, Argo CD, Flux, Crossplane packages, GitHub Actions, Jenkins,
Ansible (structured buckets preferred, raw YAML fallback until parser emits
them), Packer, Dockerfile, Docker Compose, and supported GCP cloud signals.

The package describes evidence rather than inventing deployment truth:
extractors emit `EvidenceFact` values, and `Resolve` promotes them to
`ResolvedRelationship` only when confidence meets the threshold and no
rejection assertion exists. Ambiguous signals stay ambiguous until admitted.

## Where this fits in the pipeline

```mermaid
flowchart LR
  A["Postgres fact store\nfacts.Envelope slice"] --> B["DiscoverEvidence\n(evidence.go)"]
  B --> C["EvidenceFact slice"]
  C --> D["Resolve\n(resolver.go)"]
  D --> E["ResolvedRelationship slice"]
  E --> F["Reducer\nrelationship_evidence_facts\nresolved_relationships"]
```

`DiscoverEvidence` and `Resolve` are called from `internal/reducer` during the
relationship evidence domain pass, not from the projector.

## Internal flow

```mermaid
flowchart TB
  A["DiscoverEvidence\nenvelopes + catalog"] --> B["buildEvidenceIndexes\ncontent + structured coverage + CFN exports"]
  B --> C["discoverFromEnvelopeWithIndex\nper envelope"]
  C --> GCP["discoverGCPCloudRelationshipEvidence\nsupported cloud relationships"]
  C --> D{"artifact_type\nor path"}
  D -- terraform/hcl --> E["discoverTerraformEvidence\n+ discoverTerraformSchemaEvidence"]
  D -- "kustomize / argocd / helm" --> F["structured parsed_file_data preferred\n(raw YAML skipped when covered; Helm home/sources & templated AppSets retained)"]
  D -- cloudformation --> K["structured parsed_file_data only\n(cloudformation_*)"]
  D -- ansible --> AN["structured preferred\n(raw YAML fallback until parser emits role buckets)"]
  D -- github_actions --> I["discoverGitHubActionsEvidence"]
  D -- jenkins --> J["discoverJenkinsEvidence"]
  D -- dockerfile --> L["discoverDockerfileEvidence"]
  D -- docker_compose --> M["discoverDockerComposeEvidence"]
  GCP & E & F & K & AN & I & J & L & M --> N["matchCatalog\nCatalogEntry.Aliases"]
  N --> O["EvidenceFact slice"]
  O --> P["Resolve\nbuildCandidates → groupAssertions → filter"]
  P --> Q["[]Candidate\n[]ResolvedRelationship"]
```

## Lifecycle / workflow

`DiscoverEvidence` receives `facts.Envelope` and `CatalogEntry` slices.
`buildEvidenceIndexes` builds `contentIndex` (templated Argo CD ApplicationSets),
`structuredFileCoverage` (suppressing covered raw YAML on sibling `content` facts),
and batch-scoped `cloudFormationExportIndex` (cross-repo `Fn::ImportValue` via
multi-repo backfill; single-repo streaming logs `no_exporter`). CloudFormation is
structured-only (`eshu-parser v0.4.0`). Kustomize and Argo CD suppress raw YAML
when covered by structured `file` facts (preserving templated ApplicationSets).
Helm suppresses raw `Chart.yaml` `dependencies` when `helm_charts` is present,
retaining raw `home`/`sources` until `eshu-parser` emits them (`v0.4.0` emits
`name`, `dependencies`, `dependency_repositories` only). Ansible prefers
structured `ansible_*` buckets and retains raw `yaml.NewDecoder` fallback until
`eshu-parser` emits them (`v0.4.0` emits `variables`/`iac_runtime_evidence`
only). See `doc.go` and `docs/internal/design/iac-fact-schema-cutover-contract.md`.
Catalog-based extractors use `matchCatalog` with boundary-aware matching and
deduplication through `seen`.

Helm and Kustomize `DEPLOYS_FROM` legs use the stricter scoped matcher in
`helm_kustomize_precision.go` (backed by the shared scoped-path helpers in
`catalog_matcher.go`) on both raw and structured
paths. Discovery is skipped under a `tests`, `test`, `testdata`, `fixtures`,
`__fixtures__`, `examples`, `example`, or `templates` directory segment
(`charts/` stays allowed). `Chart.yaml` never contributes its own `name`,
and `home` or `sources` must be URL-shaped. URL and path candidates need a
full segment match; bare names need one unique catalog owner and length at
least 4, and generic tokens never match. Helm values `image.repository`
must contain `/` (registry or org scoped); bare placeholders emit nothing.
Explicit `./` and `/` Kustomize refs are dropped, while `../` and remote
refs stay.

Terraform module sources (`terraform_source_match.go`) drop same-repo `./` paths, reject unresolved `${...}`/`{{...}}`/bare `$IDENT` placeholders (`hasUnresolvedTerraformPlaceholder`), and strip `//subdir` plus `?ref=`/`#fragment` before qualified git suffix matching. Across git, private-registry, and local-path matching, bare single-token aliases require length at least 4, a non-generic token (`genericScopedAliasTokens` plus `genericTerraformLocalDirTokens` such as `s3`, `iam`, `bucket`, `modules`, `local-modules`, `terraform`, `s3-bucket`, `iam-role`), and exactly one catalog owner (provider monorepo aliases `terraform-modules-<provider>` / `terraform-module-<provider>` stay allowed on private registry sources). Local-path matches fail closed when ambiguous or duplicate-owned: multi-level escapes (`../../...` above the repo root) are rejected, exact one-level sibling-repo escapes (`../<sibling>/...` from a known file path) accept only the leading sibling segment, and repo-internal or helper-derived paths accept only the final segment.

Crossplane package evidence (`crossplane_package_evidence.go`)
runs before the artifact-type switch, because a package manifest can share a
file with any other YAML family and the switch stops at its first match. It
decodes raw YAML documents only for `.yaml`/`.yml` files that mention
`pkg.crossplane.io/`. A `pkg.crossplane.io` Configuration, Provider, or
Function `spec.package` becomes `CROSSPLANE_PACKAGE_INSTALL` (`DEPLOYS_FROM`),
and each `meta.pkg.crossplane.io` `spec.dependsOn` entry becomes
`CROSSPLANE_PACKAGE_DEPENDENCY` (`DEPENDS_ON`). The OCI reference loses its
scheme, tag, and digest. Its first segment is a registry host only when it
holds `.` or `:` or is `localhost`. An owner-qualified path then matches only
a repository whose owner/name slug (a one-slash alias or the remote URL's last
two segments) equals the path's last two segments. A single-segment path, or
any ECR path, matches only an exact repository name. It never uses
`matchCatalog`. Exactly one other repository emits evidence; zero matches,
2+ matches, and a same-repository match emit nothing and are tallied in
`DiscoveryStats.CrossplanePackageResolution`. The exact slug/name index is
built once per matcher on first use.

Terraform remote-state evidence (`terraform_evidence.go`, issue
) is not emitted by `DiscoverEvidence`: a discovery pass sees only the
envelopes it was handed and evaluates no variables, so it could call a key
uniquely owned when an unloaded repository also owns it. Instead
`ExtractTerraformRemoteStateReads` turns a file's `terraform_remote_state`
`terraform_data_sources` rows (backend `s3`, literal `remote_state_locator.key`)
into reads stamped with the reader's scope and generation, and
`ResolveTerraformRemoteStateEvidence` resolves them through
`tfstatebackend.MatchStateKeyOwners` against owners from the canonical
active-only backend adapter (`storage/postgres/tfstate`), which evaluates
variable defaults and locals. A match becomes `TERRAFORM_REMOTE_STATE`
(`READS_CONFIG_FROM`) sourced at the reader, with `resolution_mode`
`exact_locator` or `unique_key_fallback`; ambiguous and unowned reads emit
nothing and are tallied. With a repository scope, a read is in play when its
reader is scoped (forward) or a scoped repository owns its key (reverse). The
deferred backfill passes (`storage/postgres/backfill`) call it after activation.

GCP cloud relationship evidence is routed before the file/content guard because
`gcp_cloud_relationship` facts are cloud facts, not repository files. The
extractor emits `EvidenceKindGCPCloudRelationship` only for supported provider
relationships whose source and target full resource names each match exactly
one distinct repository in the catalog. Partial, unsupported, ambiguous,
one-sided, or self matches emit no evidence. `gcp_image_reference`,
`gcp_iam_policy_observation`, `gcp_dns_record`, and collection-warning facts
remain owned by their image-identity, secrets/IAM, DNS, or audit paths.

Argo CD Application evidence accepts the legacy singular `source_repo` field and
the positional `source_repos`, `source_paths`, `source_roots`, and
`source_revisions` fields emitted by the YAML parser. Each matched source
repository produces its own `EvidenceKindArgoCDAppSource` fact without shifting
path, root, or revision details across source indexes. The ApplicationSet
extractor keeps discovery sources separate from template deploy sources. If a
template source is the repo its generator reads config from, it emits
`EvidenceKindArgoCDApplicationSetTemplateSource` (control to deployed repo).

Schema-driven Terraform extraction (`discoverTerraformSchemaEvidence`) resolves
each resource through `eshu-sdk/terraformschema` (`exact`/`union_fallback` per
pinned major) and picks a literal identity key (`0.78`) or resource name (`0.55`).
Raw `.tf`/`.tofu`/`.tf.json`/`.tofu.json` content is read by `tfconfig`.

`Resolve` groups `EvidenceFact` values into `Candidate` buckets by
`(SourceEntityID, TargetEntityID, RelationshipType)`, applies rejection and
explicit assertion overrides from `Assertion` values, filters by
`confidenceThreshold` (default `DefaultConfidenceThreshold` = 0.75), and
returns both the candidate list and the promoted `ResolvedRelationship` slice.
Candidate `evidence_preview` keeps five content-ordered facts for most types, while `USES_MODULE` keeps up to 64 deterministically sorted distinct `source_ref` entries so downstream `resolved_repo_id` enrichment sees 6th+ `//subdir` sources.
Inferred candidate confidence starts with the strongest evidence fact, then
adds bounded corroboration from distinct facts in the same bucket. A single
fact stays at its per-fact confidence; corroborating facts are combined with a
missing-probability model and capped to a diminishing share of the remaining
distance to certainty so repeated hints do not fabricate `1.0` confidence.
Explicit `assert` decisions still override inferred confidence to `1.0`, while
`reject` decisions still suppress inferred output.

### Confidence registry (per-extractor priors)

The Bayesian corroboration math above is principled, but it is only as good as
its inputs: the per-fact confidence each extractor emits. Those priors used to
be float literals scattered across every `*_evidence.go` file with no central
provenance, no documented rationale, and no test guarding their relative
ordering. They now live in one documented registry,
`DefaultConfidenceRegistry` in `confidence.go`, keyed by `EvidenceKind`. Each
entry records the value, a `ConfidenceTier`, and a rationale describing what the
value scores and why it earns that strength.

Tiers make the strength ordering explicit and testable:

| Tier | Floor | Meaning |
| --- | --- | --- |
| `TierDirectBinding` | 0.95 | explicit identity binding to one repository (app_repo, github URL, module source, Argo CD source) |
| `TierStrongReference` | 0.90 | named or path reference one step from a direct binding (app_name, Helm chart, checkout repo, IAM subject) |
| `TierReference` | 0.86 | structured reference with a concrete but weaker deployment link (Compose image, Kustomize image, action dependency) |
| `TierWeakReference` | 0.80 | value- or convention-matched reference needing corroboration (Helm values, Compose depends_on, GCP endpoint) |
| `TierProvenanceOnly` | 0.00 | reserved for low-trust CI/controller provenance below the resolution threshold |

`confidence_test.go` pins the invariants: every `EvidenceKind` has an entry,
every value is in `[0,1]`, tier floors are strictly monotonic, and each value
sits at or above its declared tier floor. A hand edit that crosses a tier
boundary or a new `EvidenceKind` added without an entry now fails the build.

The registry is immutable after construction. To recalibrate from a golden set
or apply an operator override, build a derived registry with
`DefaultConfidenceRegistry.WithOverrides(...)`; overrides are validated to be in
`[0,1]` and never mutate the shared default. The Terraform runtime-service and
schema-driven families, whose `EvidenceKind` strings are computed at runtime,
expose their priors through named accessors
(`TerraformRuntimeServiceConfidence`, `TerraformIdentityKeyConfidence`,
`TerraformResourceNameFallbackWeight`).

Full statistical calibration (golden-set precision/recall per evidence kind to
re-derive the absolute numbers) remains future work; this registry is the
structural prerequisite for it, since the numbers now live in one auditable,
overridable place instead of scattered literals.

## Exported surface

- `DiscoverEvidence(envelopes, catalog)` — scan envelopes for IaC evidence;
  returns a deduplicated `[]EvidenceFact` (`evidence.go:18`). Discards the
  `DiscoveryStats` tally `DiscoverEvidenceWithStats` returns.
- `DiscoverEvidenceWithStats(envelopes, catalog)` — same scan as
  `DiscoverEvidence`, plus a `DiscoveryStats` tally for outcomes an extractor
  intentionally does not turn into an `EvidenceFact` (today: the Flux url
  resolution counters, the ApplicationSet template-source outcomes, one per
  distinct fact, and the Crossplane package resolution counters). A new seam,
  so every existing caller stays untouched; only the Postgres ingestion commit
  path calls it, to emit `eshu_dp_flux_cross_repo_url_resolution_total`,
  `eshu_dp_argocd_applicationset_template_source_total`, and
  `eshu_dp_crossplane_package_resolution_total` (`evidence.go`)
- `Resolve(evidenceFacts, assertions, confidenceThreshold)` — group evidence
  into `[]Candidate`, apply `Assertion` overrides, filter by confidence, and
  return both slices (`resolver.go:62`)
- `DedupeEvidenceFacts(facts)` — collapse exact-duplicate `EvidenceFact`
  values while preserving discovery order (`resolver.go:16`)
- `ResolveGCPRelationshipRepoLinks(envelopes, catalog)` — resolve each supported
  `gcp_cloud_relationship` fact to its source/target `RepoID` pair using the same
  source-match-then-target-match ordering as evidence discovery; lets the
  scope-bounded per-commit backfill learn which already-onboarded
  source repos a new-target GCP edge needs in its catalog (`gcp_evidence.go`)
- `CatalogPayloadAnchors(catalog)` — derive the lowercase payload-substring anchors (one token per
  alias other than the fleet-wide `repository`: the last of a slash alias, else the longest; the last
  `RemoteURL` token; the `<provider>` of `terraform-modules?-*` aliases) that a content-scoped SQL fact load must test to stay a
  superset of what discovery can match. `CatalogNonRepoIDPayloadAnchors` is the deferred
  form without repo_id aliases. `UnconditionalPayloadMarkers` returns the ArgoCD and Flux terms, which
  follow what a bucket holds, never its key name. `CatalogReferenceTokensFromJSON(payloadJSON)`
  streams decoded JSON tokens (`json.Decoder`) and extracts the sorted, deduplicated lowercase
  alphanumeric/hyphen tokens (`catalogMatchTokens`, capped at `MaxCatalogReferenceTokenBytes` = 256
  bytes so PostgreSQL GIN rejects no oversized blob) that
  `relationship_reference_candidate_keys.reference_tokens` indexes for keyed anchor-scoped fact
  loads (`reference_tokens && $1::text[]`) without `fact_records` trigram scans (`catalog_matcher.go`,
  issue)
- `ResolveArgoCDGeneratorConfigRepos(envelopes, catalog)` — resolve the config
  repositories, the control repository included, that the ArgoCD
  ApplicationSets in `envelopes` target with a git file generator, using the same
  generator-repoURL matching rules as `discoverArgoCDDocumentEvidence`
  (`argocd_evidence.go`); lets the
  two-phase fact load pull in those config files so the edges
  synthesized from their template params are kept (`argocd_generator_config.go`)
- `ResolvedRelationshipID(generationID, r)` — durable Postgres identity as a
  pure function of the unique-index identity, no ordinal input
- `TerraformSchemaStats` — per-pass schema resolution, load-failure, and raw
  parse-error tallies on `DiscoveryStats.TerraformSchema` (`terraform_schema.go`)
- `PackerParseErrorStats` — tallies malformed Packer templates on
  `DiscoveryStats.PackerParseErrors` (`packer_evidence.go`)
- `DefaultConfidenceThreshold` — 0.75; minimum confidence to promote an
  inferred candidate to a resolved relationship (`resolver.go:12`)
- `DefaultConfidenceRegistry` — the documented per-`EvidenceKind` confidence
  registry; extractors read their priors from it. `Lookup`, `ConfidenceFor`, and
  `WithOverrides` are the access and calibration surface (`confidence.go`)
- `ConfidenceTier` and the `Tier*` constants — documented strength bands with
  monotonic floors that pin the confidence ordering invariant (`confidence.go`)

### Core types

- `EvidenceFact` — one raw observed signal: `EvidenceKind`, `RelationshipType`,
  `SourceRepoID`, `TargetRepoID`, `Confidence`, `Rationale`, `Details`
  (`evidence_canonical.go`). `EvidenceFact.Canonical()` projects it into the unified
  `truth.Evidence` record, lifting the file path / line / hash /
  commit out of `Details` into a typed byte-level `truth.Citation` while
  preserving confidence and rationale (`evidence_canonical.go`).
- `EvidenceKind` — string enum of evidence origins: `EvidenceKindTerraformAppRepo`,
  `EvidenceKindTerraformModuleSource`, `EvidenceKindHelmChart`,
  `EvidenceKindArgoCDAppSource`, `EvidenceKindGitHubActionsReusableWorkflow`,
  `EvidenceKindJenkinsSharedLibrary`, `EvidenceKindAnsibleRoleReference`,
  `EvidenceKindGCPCloudRelationship`, and 20+ others (`evidence_canonical.go`)
- `RelationshipType` — string enum of edge semantics: `RelDeploysFrom`,
  `RelUsesModule`, `RelProvisionsDependencyFor`, `RelDiscoversConfigIn`,
  `RelReadsConfigFrom`, `RelRunsOn`, `RelDependsOn` (`evidence_canonical.go`)
- `Candidate` — aggregated machine-generated relationship with combined
  `Confidence`, `EvidenceCount`, and merged `Details` (`evidence_canonical.go`).
  Also carries `SourceRevision` and `FirstPartyRefVersion` — typed
  accessors for two specific per-evidence-fact `Details` values,
  aggregated across the candidate's facts by `aggregateCandidate` using a
  deterministic highest-confidence-wins winner rule (`evidence_edge_fields.go`),
  not read from the generic `Details` map. A third candidate field,
  `DestinationNamespace`, was scoped and then deliberately removed before
  merge: its only producer attaches the value to a `RelRunsOn` fact, never
  to a fact of a repo-relationship type, so it would never populate — see
  the `Candidate` doc comment and.
- `ResolvedRelationship` — canonical relationship emitted after resolution;
  carries `ResolutionSource` (`inferred` or `assertion`) (`evidence_canonical.go`).
  Mirrors `Candidate`'s `SourceRevision`/`FirstPartyRefVersion` fields,
  copied through by `candidateToResolved`; assertion-sourced relationships
  never populate them.
- `Assertion` — explicit human or control-plane override with `Decision`
  `"assert"` or `"reject"` (`evidence_canonical.go`)
- `CatalogEntry` — maps one `RepoID` to its `Aliases` slice used by
  `matchCatalog`, plus a normalized `RemoteURL` used ONLY by
  `discoverStructuredFluxEvidence`'s strict cross-repo url equality
  resolution, never the fuzzy alias matcher (`evidence.go:11` C2)
- `Generation` — lifecycle record for one resolution run (`evidence_canonical.go`)

## Dependencies

- `internal/facts` — `facts.Envelope`; the durable fact model this package
  reads. The envelope's `Payload` map carries `artifact_type`, `relative_path`,
  `content`, `repo_id`, `parsed_file_data`, and provider-specific GCP
  relationship fields.
- `github.com/eshu-hq/eshu-sdk/terraformschema` — `Default`, `LoadFromDir`,
  and `Registry.Resolve` (`terraform_schema.go`); `tfconfig` — hcl/v2 reads.
- `github.com/eshu-hq/eshu-sdk/parsercontract/terraform/resource` —
  `ClassifyResourceService` and `ClassifyResourceCategory`
  (`terraform_schema.go`).

Reducer admission lives in `internal/reducer`. This package supplies evidence
and resolved relationships; it never writes to the graph or queue directly.

## Telemetry

No custom metrics or spans. A schema registry that fails to load logs one
`slog.Error`; malformed raw Terraform files and Packer templates emit `slog.Warn`.
Both tally in `DiscoveryStats` (`TerraformSchema`, `PackerParseErrors`); ingestion
does not export those two tallies as metrics yet.

### Typed gcp_cloud_relationship decode (issue, W2d)

`gcp_evidence.go` reads the `gcp_cloud_relationship` payload through the Contract
System v1 typed seam (`factschema.DecodeGCPCloudRelationship`) instead of raw
`payloadString` map lookups. The `decodeGCPCloudRelationship` helper decodes the
envelope into the typed `gcpv1.Relationship` struct and returns `(struct, false)`
on any classified `*factschema.DecodeError` — a missing required identity field
(`source_full_resource_name`, `target_full_resource_name`, `relationship_type`) or
an unsupported schema major. The three call sites
(`discoverGCPCloudRelationshipEvidence`, `ResolveGCPRelationshipRepoLinks`,
`hasSupportedGCPRelationshipFact`) produce **no evidence** on a decode error rather
than substituting a zero-value/empty-string identity, mirroring the reducer's
`decodeGCPCloudRelationship` contract
(`go/internal/reducer/facts/schema/factschema_decode.go`) while honoring this package's own
"produce no evidence rather than a speculative match" invariant (it holds no queue
or graph handle and cannot itself dead-letter; the authoritative `input_invalid`
dead-letter is emitted later when the reducer decodes the same fact).

Accuracy the typed decode buys: a payload with an unsupported schema major, or one
missing a required identity field, now yields **no** speculative evidence instead
of the pre-conversion raw read's empty-string identity match. A version-less
envelope (empty `SchemaVersion`, or the persist-layer `0.0.0` sentinel) is
normalized to the family's `1.0.0` before decode, matching the reducer's
`factschemaEnvelope` normalization and the raw read's prior version-agnostic
behavior on the corpus, so version-less facts still decode.

| Variant | Path | ns/op | B/op | allocs/op |
| --- | --- | --- | --- | --- |
| RealisticAttributes (~11-key emitter Attributes) | raw (OLD) | 1,348,000 | 811,608 | 13,238 |
| RealisticAttributes | typed (NEW) | 1,690,000 | 1,027,619 | 15,038 |
| WorstCaseWideAttributes (35-key) | raw (OLD) | 1,349,000 | 811,608 | 13,238 |
| WorstCaseWideAttributes | typed (NEW) | 2,285,000 | 1,731,633 | 15,838 |

The realistic figure is the representative one: **+25% time, +1.7 µs per fact**.
`WorstCaseWideAttributes` is a synthetic stress bound — it pads the payload's
`Attributes` map to 35 keys, whereas real `gcp_cloud_relationship` payloads carry
thin named-edge identity fields plus a small (~11-key) control-plane `Attributes`
map, so the +69% worst-case does not reflect production shape. The raw-read path is
flat across both variants because it never materializes `Attributes`; the typed
decode grows with `Attributes` width because `decodeMapInto` rebuilds the
`Attributes` remainder map for every fact even though this named-field-only caller
never reads it (tracked for a decode variant in).

This per-op cost is accepted for this PR as aggregate-negligible: `gcp_cloud_relationship`
is a low-cardinality kind, emitted per observed cloud-resource edge and bounded by
cloud infrastructure (zero for non-GCP repos). It appears about 85 times in the
20-repo golden snapshot and about 124 times in the single GCP cassette — thousands
corpus-wide at most, not the per-file/per-function millions the code family
carries — so the added wall-clock is on the order of milliseconds against the
~15-minute git-collector E2E baseline. The golden-corpus gate stays byte-identical:
the corpus carries only `1.0.0` gcp relationship facts, and the only behavior change
(rejecting an unsupported major) touches no corpus fact.

### Deferred backfill self-repo_id scope

`CatalogRepoIDValues` returns each catalog entry's full lowercase repo_id value
to drive the `$2` arm of the deferred-backfill self-exclusion query in
`internal/storage/postgres`. The defeat it fixes: every Git content/file payload
carries its own `repo_id` field, and `CatalogPayloadAnchors` over the full
catalog emits each repo's repo_id token, so the old deferred load self-matched
every fact and stayed corpus-wide despite the `LIKE ANY` predicate. The deferred
query now compares raw full repo_id values with exact self-value exclusion before
literal substring matching, so a fact matches only when it references ANOTHER
repo's repo_id verbatim. This avoids the old blind-replace overlap bug where a
source repo_id that prefixes a target repo_id could corrupt the target before
matching.

## Operational notes

- If relationship evidence is sparse for a repository, check that its
  `CatalogEntry.Aliases` includes the names actually referenced in IaC files
  (repo short name, org/repo form, and any known aliases). `matchCatalog`
  intentionally rejects alias matches embedded inside larger hyphenated slugs;
  add the full target slug as an alias when that longer value is legitimate.
- The schema registry loads once per process. A set `ESHU_TERRAFORM_SCHEMA_DIR`
  that is missing or corrupt fails closed: no schema evidence, never the
  embedded bundles. Provider pins are read from the same file only. Found
  `Resolve` results are memoized per load and shared, so treat them read-only.
- ArgoCD ApplicationSet template evaluation (`argocd_template_params.go`)
  requires that generator config files exist in the same envelope batch passed
  to `DiscoverEvidence`. Template parameters not present in the content index
  will leave the template unresolved and no evidence will be emitted for those
  dynamic sources.
- GCP cloud relationship evidence depends on catalog aliases for both endpoint
  full resource names. If only the target name matches, or if either endpoint
  matches more than one repository, discovery intentionally emits no evidence.
- Confidence thresholds in `Resolve` are applied to bounded aggregate
  confidence. A single high-confidence signal is still sufficient to promote a
  candidate, and corroborating lower-tier facts can lift a candidate only within
  the cap described above. Exact duplicates should be removed before resolving
  so they do not inflate `EvidenceCount` or confidence.

## Extension points

- **New IaC/CI formats belong in `eshu-parser`** — `boundary_guard_test.go`
  freezes the exact allowlist of all non-test `.go` files and raw `yaml.v3` /
  `hcl/v2` imports in this package. Add format parsing in `eshu-parser` and
  consume structured `parsed_file_data` / `iac.*` facts per
  `docs/internal/design/iac-fact-schema-cutover-contract.md`.
- **Add a new relationship type** — add a `RelationshipType` constant to
  `evidence_canonical.go` and document admission semantics if the reducer needs
  a new domain for this edge kind.
- **Add a new Terraform provider or major** — add the bundle in `eshu-sdk`
  (`terraformschema`) and bump its pin in `go/go.mod`.

## Gotchas / invariants

- Extractors must be deterministic over the same input bytes. Repeated runs
  over the same snapshot must produce the same `EvidenceFact` set (`doc.go`).
- `Resolve` groups every evidence fact it receives and deduplicates only the
  resolved output. Call `DedupeEvidenceFacts` or rely on extractor `seen` maps
  before resolving when identical facts can repeat; keep distinct corroborating
  facts so `EvidenceCount` remains truthful.
- `Assertion.Decision` must be exactly `"assert"` or `"reject"`. Values that
  do not match either string are silently ignored by `groupAssertions`.
- Terraform registry sources (three-part `namespace/provider/type` form) are
  explicitly excluded from module-source evidence because they reference a
  public registry module, not a repository alias.
- Terragrunt helper function calls such as `get_repo_root()` and
  `path_relative_to_include()` are stripped by
  `normalizeTerraformEvidencePathExpression` before alias matching. Paths that
  contain unsupported helper expressions produce no evidence.

## Related docs

- `docs/public/architecture.md` — ownership table and pipeline overview
- `docs/public/reference/local-testing.md` — verification gates
- `docs/internal/design/iac-fact-schema-cutover-contract.md` — canonical `iac.*` schema and parser retirement gates
- `go/internal/relationships/tfconfig/README.md` — Terraform/OpenTofu HCL reads
- `go/internal/contract/iac/reachability/README.md` — complement: reachability analysis

## Byte-level evidence citation

Relationship `EvidenceFact` extraction now captures the real byte window
(`start_line`/`end_line`/`byte_offset`/`content_hash`) at discovery time instead
of carrying only the file path, and the reducer propagates that citation onto the
graph `EvidenceArtifact` so relationship evidence carries a true byte-level
citation end to end (extraction → graph). Extractors that genuinely lack byte
information degrade safely — no citation window is fabricated (the canonical
`truth.Citation` byte fields are populated only when a real, non-zero window is
present).

## GitHub Actions @ref pin signal

`parseGitHubRefParts` (`first_party_refs.go`) delegates to the leaf package
`go/internal/contract/actions/ref`'s `Parse` -- the single ref-splitting implementation
shared by this package and the query-side read model (moved to `eshu-api`), so
reducer/graph-projection and query/read-model paths cannot silently diverge on
GitHub Actions `uses:` ref splits. It is behavior-preserving: every existing
evidence `Details` key (`first_party_ref_path`, `first_party_ref_version`,
`action_ref_name`, `workflow_ref_name`, ...) is unchanged.

The reducer (`go/internal/reducer/workload/cross/repo/evidence_artifacts.go`) reads
those `Details` keys and projects `ref_value`/`ref_pinned` onto the graph
`EvidenceArtifact` node, scoped strictly to `GITHUB_ACTIONS_*` evidence kinds
-- `first_party_ref_version` is also populated by unrelated evidence families
(Terraform, Ansible, Chef, ...) via `withFirstPartyRefDetails`, so the kind
gate prevents mislabeling those as a GitHub Actions pin signal. `ref_pinned`
is `true` only for a full-length (40- or 64-hex) commit SHA, per
`ghactionsref.Pinned`; see
`docs/public/reference/relationship-mapping-evidence.md` for the full
contract and why branch vs. tag is deliberately not classified.

## Shared repository-catalog derivation

`RepositoryCatalogEntry` (`catalog_matcher.go`) is the single source of truth for
deriving a repository `CatalogEntry` (RepoID, matching aliases, and a
normalized `RemoteURL`) from a decoded repository fact payload. The logic
moved here verbatim from the Postgres ingestion path
(`go/internal/storage/postgres/backfill/catalog.go`), which now
delegates to it, so Ifá's offline derived catalog computes a
generation's committed repository identity identically to the streaming commit
path. The raw-payload-usage exemption for these pre-typed reads moved with the
code (`go/tools/internal/payloadusage/rawpayload.go`); no read changed. A key read here must also be listed in `RepositoryCatalogPayloadKeys`, or the Postgres loader will not select it.

`RemoteURL` is `repositoryidentity.NormalizeRemoteURL(payload["remote_url"])`,
captured alongside `Aliases` but never folded into it — it feeds only
`discoverStructuredFluxEvidence`'s strict cross-repo url equality resolution.
The shared catalog cache's reload-trigger comparison
(`go/internal/storage/postgres/ingestion/catalog_cache.go`'s
`catalogEntriesEqual`) checks `RemoteURL` in addition to `Aliases`, so a
repository's remote URL changing (a mirror migration) merges a fresh entry
into the cache instead of leaving Flux resolution pinned to a stale URL.

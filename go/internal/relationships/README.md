# Relationships

## Purpose

`relationships` extracts IaC and provider relationship evidence from fact
envelopes and resolves that evidence into typed cross-repository relationships
before reducer admission. It covers Terraform, Terraform provider schemas,
Terragrunt, Helm, Kustomize, Argo CD, Flux (cross-repo GitRepository url
resolution), Crossplane packages (package installs and dependsOn entries),
GitHub Actions, Jenkins, Ansible (playbooks, roles, vars, and
inventories), Packer (`.pkr.hcl` and `.pkr.json` base AMI and Ansible playbook
links), Dockerfile, Docker Compose, and
supported GCP cloud relationship signals.

The package describes evidence rather than inventing deployment truth.
Extractors emit `EvidenceFact` values; the `Resolve` function promotes them to
`ResolvedRelationship` values only when confidence meets the threshold and no
rejection assertion exists. Ambiguous signals stay ambiguous until a stronger
contract — such as an explicit `Assertion` — admits them.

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
  A["DiscoverEvidence\nenvelopes + catalog"] --> B["buildEvidenceContentIndex\nrepo→files map"]
  B --> C["discoverFromEnvelopeWithIndex\nper envelope"]
  C --> GCP["discoverGCPCloudRelationshipEvidence\nsupported cloud relationships"]
  C --> D{"artifact_type\nor path"}
  D -- terraform/hcl --> E["discoverTerraformEvidence\n+ discoverTerraformSchemaEvidence"]
  D -- "helm (Chart.yaml)" --> F["discoverHelmEvidence\n(Chart.yaml fields; values: structured-only)"]
  D -- kustomize --> G["discoverKustomizeEvidence\n(named fields only)"]
  D -- argocd --> H["discoverArgoCDEvidence"]
  D -- github_actions --> I["discoverGitHubActionsEvidence"]
  D -- jenkins --> J["discoverJenkinsEvidence"]
  D -- ansible --> K["discoverAnsibleEvidence"]
  D -- dockerfile --> L["discoverDockerfileEvidence"]
  D -- docker_compose --> M["discoverDockerComposeEvidence"]
  GCP & E & F & G & H & I & J & K & L & M --> N["matchCatalog\nCatalogEntry.Aliases"]
  N --> O["EvidenceFact slice"]
  O --> P["Resolve\nbuildCandidates → groupAssertions → filter"]
  P --> Q["[]Candidate\n[]ResolvedRelationship"]
```

## Lifecycle / workflow

`DiscoverEvidence` receives a slice of `facts.Envelope` values and a
`CatalogEntry` slice that maps repository IDs to known aliases. It calls
`buildEvidenceContentIndex` to build a `map[repoID][]file` index used by
template-driven ArgoCD extractors. It then routes each envelope to one or more
extractors based on `artifact_type` and file path heuristics. Every extractor
calls `matchCatalog`, which uses a per-`DiscoverEvidence` alias index to match
candidate strings against `CatalogEntry.Aliases`. Matching is case-insensitive
and boundary-aware: exact aliases, URL path segments, image path segments before
tag delimiters, and known config-file suffixes match; short aliases do not match
inside larger hyphenated repository slugs. The private Terraform registry
provider alias rule is preserved. A per-call `seen` map deduplicates facts
within a single pass.

Helm and Kustomize `DEPLOYS_FROM` legs use the stricter scoped matcher in
`helm_kustomize_precision.go` (issue #12708) on both raw and structured
paths. Discovery is skipped under a `tests`, `test`, `testdata`, `fixtures`,
`__fixtures__`, `examples`, `example`, or `templates` directory segment
(`charts/` stays allowed). `Chart.yaml` never contributes its own `name`,
and `home` or `sources` must be URL-shaped. URL and path candidates need a
full segment match; bare names need one unique catalog owner and length at
least 4, and generic tokens never match. Helm values `image.repository`
must contain `/` (registry or org scoped); bare placeholders emit nothing.
Explicit `./` and `/` Kustomize refs are dropped, while `../` and remote
refs stay.

Crossplane package evidence (`crossplane_package_evidence.go`, issue #12641)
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

Terraform remote-state evidence (`terraform_remote_state_evidence.go`, issue
#12701) is not emitted by `DiscoverEvidence`. A discovery pass sees only the
envelopes it was handed and evaluates no variables, so it could call a key
uniquely owned when another, unloaded repository also owns it. Instead:

- `ExtractTerraformRemoteStateReads` turns one file's
  `terraform_data_sources` rows with `data_type == "terraform_remote_state"`,
  backend `s3`, and a literal `remote_state_locator.key` into reads.
- `ResolveTerraformRemoteStateEvidence` resolves them through
  `tfstatebackend.MatchStateKeyOwners` against a `TerraformRemoteStateIndex`
  whose owners come from the canonical active-only backend adapter
  (`storage/postgres/tfstate`), which evaluates variable defaults and locals.
  Exact literal bucket and key first, then the one non-self repository that
  owns the key when either bucket is not an exact literal. Two literal buckets
  that disagree never match.
- A match becomes `TERRAFORM_REMOTE_STATE` (`READS_CONFIG_FROM`), sourced at
  the reader, with `resolution_mode` `exact_locator` or `unique_key_fallback`
  in Details. Ambiguous and unowned reads emit nothing and are tallied.
- With a repository scope, a read is in play when its reader is scoped
  (forward) or a scoped repository owns its key (reverse). The tallies are
  split the same way.

The deferred relationship backfill passes call it after activation, so both
ingestion orders converge (`storage/postgres/backfill`).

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

Schema-driven Terraform extraction (`discoverTerraformSchemaEvidence`) uses
`RegisterSchemaDrivenTerraformExtractors` to bootstrap extractors from
packaged provider schemas at first call. Each schema-derived extractor runs
`InferIdentityKeys` on the resource attributes to pick a stable candidate name
key, then calls `matchCatalog` with confidence derived from whether a known
identity key was found (`0.78`) or only the resource block name was available
(`0.55`).

`Resolve` groups `EvidenceFact` values into `Candidate` buckets by
`(SourceEntityID, TargetEntityID, RelationshipType)`, applies rejection and
explicit assertion overrides from `Assertion` values, filters by
`confidenceThreshold` (default `DefaultConfidenceThreshold` = 0.75), and
returns both the candidate list and the promoted `ResolvedRelationship` slice.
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
ordering (issue #3490). They now live in one documented registry,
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
  `eshu_dp_crossplane_package_resolution_total` (`evidence.go`, #5483, #7767,
  #12641)
- `Resolve(evidenceFacts, assertions, confidenceThreshold)` — group evidence
  into `[]Candidate`, apply `Assertion` overrides, filter by confidence, and
  return both slices (`resolver.go:62`)
- `DedupeEvidenceFacts(facts)` — collapse exact-duplicate `EvidenceFact`
  values while preserving discovery order (`resolver.go:16`)
- `ResolveGCPRelationshipRepoLinks(envelopes, catalog)` — resolve each supported
  `gcp_cloud_relationship` fact to its source/target `RepoID` pair using the same
  source-match-then-target-match ordering as evidence discovery; lets the
  scope-bounded per-commit backfill (issue #3500) learn which already-onboarded
  source repos a new-target GCP edge needs in its catalog (`gcp_evidence.go`)
- `CatalogPayloadAnchors(catalog)` — derive the lowercase payload-substring anchors (one token per
  alias other than the fleet-wide `repository`: the last of a slash alias, else the longest; the last
  `RemoteURL` token; the `<provider>` of `terraform-modules?-*` aliases) that a content-scoped SQL fact load must test to stay a
  superset of what discovery can match (issue #3570). `CatalogNonRepoIDPayloadAnchors` is the deferred
  form without repo_id aliases. `UnconditionalPayloadMarkers` returns the ArgoCD and Flux terms, which
  follow what a bucket holds, never its key name. `CatalogReferenceTokensFromJSON(payloadJSON)`
  streams decoded JSON tokens (`json.Decoder`) and extracts the sorted, deduplicated lowercase
  alphanumeric/hyphen tokens (`catalogMatchTokens`, capped at `MaxCatalogReferenceTokenBytes` = 256
  bytes so PostgreSQL GIN rejects no oversized blob) that
  `relationship_reference_candidate_keys.reference_tokens` indexes for keyed anchor-scoped fact
  loads (`reference_tokens && $1::text[]`) without `fact_records` trigram scans (`catalog_anchor.go`,
  issue #12533)
- `ResolveArgoCDGeneratorConfigRepos(envelopes, catalog)` — resolve the config
  repositories, the control repository included (#7778), that the ArgoCD
  ApplicationSets in `envelopes` target with a git file generator, using the same
  generator-repoURL matching rules as `discoverArgoCDDocumentEvidence`; lets the
  two-phase fact load (issue #3570) pull in those config files so the edges
  synthesized from their template params are kept (`argocd_generator_config.go`)
- `ResolvedRelationshipID(generationID, r)` — durable Postgres identity as a
  pure function of the unique-index identity, no ordinal input (#8299)
- `RegisterSchemaDrivenTerraformExtractors(schemaDir)` — bootstrap schema-
  driven Terraform resource extractors from a provider schema directory;
  returns a `map[string]int` summarizing registered resource types per
  provider (`terraform_schema.go:49`)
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
  (`models.go:109`). `EvidenceFact.Canonical()` projects it into the unified
  `truth.Evidence` record (issue #3489), lifting the file path / line / hash /
  commit out of `Details` into a typed byte-level `truth.Citation` while
  preserving confidence and rationale (`evidence_canonical.go`).
- `EvidenceKind` — string enum of evidence origins: `EvidenceKindTerraformAppRepo`,
  `EvidenceKindTerraformModuleSource`, `EvidenceKindHelmChart`,
  `EvidenceKindArgoCDAppSource`, `EvidenceKindGitHubActionsReusableWorkflow`,
  `EvidenceKindJenkinsSharedLibrary`, `EvidenceKindAnsibleRoleReference`,
  `EvidenceKindGCPCloudRelationship`, and 20+ others (`models.go:13`)
- `RelationshipType` — string enum of edge semantics: `RelDeploysFrom`,
  `RelUsesModule`, `RelProvisionsDependencyFor`, `RelDiscoversConfigIn`,
  `RelReadsConfigFrom`, `RelRunsOn`, `RelDependsOn` (`models.go:79`)
- `Candidate` — aggregated machine-generated relationship with combined
  `Confidence`, `EvidenceCount`, and merged `Details` (`models.go:162`).
  Also carries `SourceRevision` and `FirstPartyRefVersion` — typed
  accessors for two specific per-evidence-fact `Details` values (#5441),
  aggregated across the candidate's facts by `aggregateCandidate` using a
  deterministic highest-confidence-wins winner rule (`evidence_edge_fields.go`),
  not read from the generic `Details` map. A third candidate field,
  `DestinationNamespace`, was scoped and then deliberately removed before
  merge: its only producer attaches the value to a `RelRunsOn` fact, never
  to a fact of a repo-relationship type, so it would never populate — see
  the `Candidate` doc comment and (#5441).
- `ResolvedRelationship` — canonical relationship emitted after resolution;
  carries `ResolutionSource` (`inferred` or `assertion`) (`models.go:199`).
  Mirrors `Candidate`'s `SourceRevision`/`FirstPartyRefVersion` fields,
  copied through by `candidateToResolved`; assertion-sourced relationships
  never populate them.
- `Assertion` — explicit human or control-plane override with `Decision`
  `"assert"` or `"reject"` (`models.go:122`)
- `CatalogEntry` — maps one `RepoID` to its `Aliases` slice used by
  `matchCatalog`, plus a normalized `RemoteURL` used ONLY by
  `discoverStructuredFluxEvidence`'s strict cross-repo url equality
  resolution, never the fuzzy alias matcher (`evidence.go:11`, issue #5483 C2)
- `Generation` — lifecycle record for one resolution run (`models.go:171`)

## Dependencies

- `internal/facts` — `facts.Envelope`; the durable fact model this package
  reads. The envelope's `Payload` map carries `artifact_type`, `relative_path`,
  `content`, `repo_id`, `parsed_file_data`, and provider-specific GCP
  relationship fields.
- `internal/terraformschema` — `terraformschema.LoadProviderSchema`,
  `terraformschema.InferIdentityKeys`, `terraformschema.ClassifyResourceCategory`;
  consumed by `RegisterSchemaDrivenTerraformExtractors` and the Terraform
  schema extractor path in `terraform_schema.go`.

Reducer admission lives in `internal/reducer`. This package supplies evidence
and resolved relationships; it never writes to the graph or queue directly.

## Telemetry

This package does not emit its own metrics, spans, or structured logs.
Extraction outcomes are surfaced by the reducer when admitted and by
`internal/storage/postgres` when persisted as evidence rows.

### Typed gcp_cloud_relationship decode (issue #4797, W2d)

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
(`go/internal/reducer/schemadecode/factschema_decode.go`) while honoring this package's own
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
never reads it (tracked for a decode variant in issue #4865).

This per-op cost is accepted for this PR as aggregate-negligible: `gcp_cloud_relationship`
is a low-cardinality kind, emitted per observed cloud-resource edge and bounded by
cloud infrastructure (zero for non-GCP repos). It appears about 85 times in the
20-repo golden snapshot and about 124 times in the single GCP cassette — thousands
corpus-wide at most, not the per-file/per-function millions the code family
carries — so the added wall-clock is on the order of milliseconds against the
~15-minute git-collector E2E baseline. The golden-corpus gate stays byte-identical:
the corpus carries only `1.0.0` gcp relationship facts, and the only behavior change
(rejecting an unsupported major) touches no corpus fact.

### Deferred backfill self-repo_id scope (issue #3659)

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
- `RegisterSchemaDrivenTerraformExtractors` is called lazily on first
  `discoverTerraformSchemaEvidence` call. If the schema directory is missing
  or empty, schema-driven extraction silently produces no evidence. Call the
  function explicitly during process startup to surface schema loading errors
  early.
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

- **Add a new extractor** — add a new `discover*Evidence` function following
  the existing pattern, wire it into `discoverFromEnvelopeWithIndex` in
  `evidence.go`, add a corresponding `EvidenceKind` constant to `models.go`,
  and add a test file. The extractor must call `matchCatalog` and respect the
  `seen` deduplication map.
- **Add a new relationship type** — add a `RelationshipType` constant to
  `models.go` and use it in the appropriate extractor. Document the admission
  semantics if the reducer needs a new domain for this edge kind.
- **Add a new Terraform resource extractor** — add a provider schema `.json.gz`
  to `internal/terraformschema/schemas/` and regenerate or call
  `RegisterSchemaDrivenTerraformExtractors` with the updated directory.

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
- `go/internal/terraformschema/README.md` — provider schema loader details
- `go/internal/iacreachability/README.md` — complement: reachability analysis

## Byte-level evidence citation (#3636)

Relationship `EvidenceFact` extraction now captures the real byte window
(`start_line`/`end_line`/`byte_offset`/`content_hash`) at discovery time instead
of carrying only the file path, and the reducer propagates that citation onto the
graph `EvidenceArtifact` so relationship evidence carries a true byte-level
citation end to end (extraction → graph). Extractors that genuinely lack byte
information degrade safely — no citation window is fabricated (the canonical
`truth.Citation` byte fields are populated only when a real, non-zero window is
present).

## GitHub Actions @ref pin signal (#5372)

`parseGitHubRefParts` (`first_party_refs.go`) delegates to the new leaf
package `go/internal/ghactionsref`'s `Parse` -- the single ref-splitting
implementation this package and `go/internal/query` both depend on, so the
reducer/graph-projection path and the query/read-model path cannot silently
diverge on how a GitHub Actions `uses:` ref splits. The delegation is
behavior-preserving: every existing evidence `Details` key this package
populates (`first_party_ref_path`, `first_party_ref_version`,
`action_ref_name`, `workflow_ref_name`, ...) is unchanged.

The reducer (`go/internal/reducer/crossrepo/cross_repo_evidence_artifacts.go`) reads
those `Details` keys and projects `ref_value`/`ref_pinned` onto the graph
`EvidenceArtifact` node, scoped strictly to `GITHUB_ACTIONS_*` evidence kinds
-- `first_party_ref_version` is also populated by unrelated evidence families
(Terraform, Ansible, Chef, ...) via `withFirstPartyRefDetails`, so the kind
gate prevents mislabeling those as a GitHub Actions pin signal. `ref_pinned`
is `true` only for a full-length (40- or 64-hex) commit SHA, per
`ghactionsref.Pinned`; see
`docs/public/reference/relationship-mapping-evidence.md` for the full
contract and why branch vs. tag is deliberately not classified.

## Shared repository-catalog derivation (#4394)

`RepositoryCatalogEntry` (`catalog.go`) is the single source of truth for
deriving a repository `CatalogEntry` (RepoID, matching aliases, and a
normalized `RemoteURL`) from a decoded repository fact payload. The logic
moved here verbatim from the Postgres ingestion path
(`go/internal/storage/postgres/backfill/catalog.go`), which now
delegates to it, so Ifá's offline derived catalog (#4394) computes a
generation's committed repository identity identically to the streaming commit
path. The raw-payload-usage exemption for these pre-typed reads moved with the
code (`go/internal/payloadusage/rawpayload.go`); no read changed. A key read here must also be listed in `RepositoryCatalogPayloadKeys` (#8082), or the Postgres loader will not select it.

`RemoteURL` (issue #5483 C2) is `repositoryidentity.NormalizeRemoteURL(payload["remote_url"])`,
captured alongside `Aliases` but never folded into it — it feeds only
`discoverStructuredFluxEvidence`'s strict cross-repo url equality resolution.
The shared catalog cache's reload-trigger comparison
(`go/internal/storage/postgres/ingestion_catalog_cache.go`'s
`catalogEntriesEqual`) checks `RemoteURL` in addition to `Aliases`, so a
repository's remote URL changing (a mirror migration) merges a fresh entry
into the cache instead of leaving Flux resolution pinned to a stale URL.

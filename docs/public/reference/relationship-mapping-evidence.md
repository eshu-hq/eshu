# Relationship Evidence And Resolution

This page documents the current evidence and resolver contract owned by
`go/internal/relationships`.

## Ownership Contract

`go/internal/relationships` owns evidence models, extraction, candidate
grouping, assertion handling, confidence filtering, and resolved relationship
output. Reducer-owned cross-repo resolution loads facts, catalog aliases, and
assertions, calls relationship discovery and resolution, and persists the rows.

`DiscoverEvidence` and `Resolve` do not write graph edges directly. They feed
reducer-owned persistence and materialization.

## Resolver Contract

```mermaid
flowchart LR
  A["facts.Envelope slice"] --> B["DiscoverEvidence"]
  B --> C["EvidenceFact slice"]
  C --> D["DedupeEvidenceFacts"]
  D --> E["Resolve"]
  F["Assertion slice"] --> E
  E --> G["Candidate slice"]
  E --> H["ResolvedRelationship slice"]
```

`Resolve` groups evidence by:

```text
(source_entity_or_repo, target_entity_or_repo, relationship_type)
```

For each group, it keeps the maximum confidence, counts evidence rows, merges a
preview of evidence details, applies rejection/assertion overrides, filters
below `DefaultConfidenceThreshold` (`0.75`), then deduplicates and sorts the
resolved output.

## Confidence Semantics

Correlation relationships expose `confidence`, `resolution_source`,
`evidence_type`, `evidence_kinds`, and `confidence_basis` on repository
context, relationship overview, and relationship evidence drilldown reads.
`confidence_basis` is the comparison field for correlation edges:

| `confidence_basis` | Meaning |
| --- | --- |
| `evidence_constant` | A single evidence fact drove the score. The number is the extractor family's confidence weight, named by `evidence_type` or `evidence_kinds`. |
| `evidence_aggregate` | Multiple evidence facts were combined by the resolver's bounded corroboration formula. The score is derived from extractor weights and support count. |
| `assertion_override` | A control-plane assertion supplied the relationship. The score is a deliberate `1.0` override, not parser certainty. |

Code `CALLS` and `REFERENCES` edges use `resolution_method` instead. That
method names how the callee was resolved and determines the code-edge
confidence tier. Consumers may compare numeric confidence across code and
correlation edges only after checking the basis/method field; a `0.99` asserted
correlation edge and a `0.99` exact code edge do not mean the same provenance.
The answer-level truth envelope remains separate from per-edge confidence.

Accuracy rule: the resolver does not globally suppress generic
`DEPENDS_ON` just because a typed edge also exists for the same pair. If both
types are emitted and both pass assertion/confidence rules, both can become
resolved relationships. Query and story surfaces should prefer the more
specific typed meaning when explaining the result, but they must not pretend the
resolver discarded a generic edge unless the code actually did.

## Assertions

Assertions are explicit control-plane or human overrides:

| Decision | Effect |
| --- | --- |
| `reject` | Removes the exact source, target, and relationship type from resolved output. |
| `assert` | Adds or overrides the exact source, target, and relationship type with confidence `1.0` and `resolution_source=assertion`. |

Any other decision string is ignored by `groupAssertions`.

## Evidence Families

Current extraction families:

| Family | Evidence examples | Common relationship types |
| --- | --- | --- |
| Terraform | `app_repo`, `app_name`, GitHub repository fields, IAM/SSM permissions, config paths, module sources, provider-schema resource identity | `PROVISIONS_DEPENDENCY_FOR`, `READS_CONFIG_FROM`, `USES_MODULE`, `RUNS_ON` |
| Terraform remote state | a `data "terraform_remote_state"` read (`TERRAFORM_REMOTE_STATE`) resolved by exact literal `(backend, bucket, key)`, or by the single other repository whose S3 backend declares the same literal `key` when a bucket is not literal; unresolved, ambiguous, self-owned, and bucket-mismatch reads emit nothing | `READS_CONFIG_FROM` |
| Terragrunt | dependency `config_path`, helper/local config asset paths, module sources | `DISCOVERS_CONFIG_IN`, `USES_MODULE`, `PROVISIONS_DEPENDENCY_FOR` |
| Helm | chart metadata and values references | `DEPLOYS_FROM` |
| Kustomize | `resources`, `components`, and `bases` references, Helm chart refs, image refs | `DEPLOYS_FROM` |
| Argo CD | Application sources, ApplicationSet discovery, deploy sources and template sources (a template source that is the generator's own config repository), destination platform hints | `DEPLOYS_FROM`, `DISCOVERS_CONFIG_IN`, `RUNS_ON` |
| Flux (cross-repo) | a `FluxGitRepository`'s `spec.url`, resolved by STRICT `repositoryidentity.NormalizeRemoteURL` equality against the target repository's catalog `RemoteURL` -- never the fuzzy alias/token matcher (issue #5483 C2) | `DEPLOYS_FROM` |
| Crossplane packages | a `pkg.crossplane.io` Configuration/Provider/Function `spec.package` (`CROSSPLANE_PACKAGE_INSTALL`) and a `meta.pkg.crossplane.io` `spec.dependsOn` entry (`CROSSPLANE_PACKAGE_DEPENDENCY`), resolved by exact owner/name `repo_slug` (or remote URL) equality, or exact repository name for a single-segment or ECR path; zero, ambiguous, or same-repo matches emit nothing (issue #12641) | `DEPLOYS_FROM`, `DEPENDS_ON` |
| In-tree package manifests | first-party manifest dependencies in `package.json` (`NPM_MANIFEST_DEPENDENCY`), `pom.xml` (`MAVEN_MANIFEST_DEPENDENCY`, excluding `<dependencyManagement>`), `composer.json` (`COMPOSER_MANIFEST_DEPENDENCY`), and `pyproject.toml` (`PYPI_MANIFEST_DEPENDENCY`) resolved against an active in-tree package owner index via `projection/manifest-dependencies`; ambiguous, self, and external matches emit nothing (issue #12707) | `DEPENDS_ON` |
| GitHub Actions | reusable workflows, checkout repositories, repo-bearing workflow inputs, action repositories, local reusable workflows | `DEPLOYS_FROM`, `DEPENDS_ON` |
| Jenkins / Groovy | shared-library refs and explicit GitHub repository URLs in controller automation | `DEPENDS_ON` and read-side controller context |
| Ansible | playbook role references, role `include_role`/`import_role` and `meta/main.yml` dependencies, explicit git-sourced role refs in vars/inventories, and automation entrypoints | `DEPENDS_ON` and read-side controller context |
| Packer | `.pkr.hcl` and legacy `.pkr.json`/builder templates: Ansible provisioner `playbook_file`/`role_paths` (`PACKER_ANSIBLE_PLAYBOOK`) and `source_ami`/`source_ami_filter` base AMI refs (`PACKER_BASE_AMI`) | `DEPENDS_ON` |
| Dockerfile | source labels | `DEPLOYS_FROM` |
| Docker Compose | build contexts, image refs, explicit `depends_on` services | `DEPLOYS_FROM`, `DEPENDS_ON` |
| GCP cloud relationships | supported `gcp_cloud_relationship` facts whose source and target full resource names each match one distinct catalog repository | `DEPENDS_ON` |

`EvidenceKind` constants live in `models.go` and are persisted. Renaming them
requires a storage compatibility plan.

GitHub Actions evidence details additionally carry `first_party_ref_version`/
`action_ref_name`/`workflow_ref_name` sub-fields (the ref, tag, or SHA from
`owner/repo@ref`) computed in `go/internal/relationships/github_actions_evidence.go`
via the shared `go/internal/ghactionsref` package's `Parse`. These are
marshaled into the `Details` JSON persisted by `relationship_evidence_batch.go`
and, as of issue #5372, are also projected onto the deployment-evidence
artifact surface (graph `EvidenceArtifact` node properties and the equivalent
Postgres read-model row) as two normalized fields:

- `ref_value` (string): the raw `@ref` value (a branch name, a tag, or a
  commit SHA). Omitted entirely when the workflow declares no ref at all --
  a local `./` reusable workflow, a Docker action (`docker://...`), or an
  action step whose `uses:` has no `@` segment. `ref_value` is never
  defaulted or fabricated for these cases.
- `ref_pinned` (bool): present only when `ref_value` is present. `true` if
  and only if `ref_value` is a full-length commit SHA -- 40 hexadecimal
  characters (the SHA-1 object id GitHub uses today) or 64 hexadecimal
  characters (reserved for a future SHA-256 object id). Every other ref,
  including an abbreviated/short SHA, is `false`.

There is deliberately no `ref_kind` classification distinguishing a branch
from a tag. Both are just ref strings inside the workflow file -- resolving
which one a name actually refers to requires calling GitHub, which this
static extraction does not do -- and a tag is mutable regardless of which one
it is. Full-commit-SHA immutability is the only property of a ref string that
is statically provable without contacting GitHub, so it is the only claim
`ref_pinned` makes. This mirrors GitHub's own hardening guidance: "Pinning an
action to a full-length commit SHA is currently the only way to use an action
as an immutable release," while "specifying a tag ... can be moved or deleted
if a bad actor gains access to the repository storing the action" (GitHub,
[Secure use reference](https://docs.github.com/en/actions/reference/security/secure-use),
verified current as of this change).

`ref_value`/`ref_pinned` are scoped strictly to `GITHUB_ACTIONS_*` evidence
kinds -- `first_party_ref_version` is also populated by unrelated evidence
families (Terraform module versions, Ansible role refs, Chef cookbook
versions, and others via the shared `withFirstPartyRefDetails` helper), and
attaching a GitHub Actions pin-safety label to one of those would be
fabrication. The raw ref was already reaching the graph unstructured, inside
`matched_value` (`catalog_matcher.go`), before this change; the two new
fields make it structured and consistent instead of stripping it, since a
consistent strip is not honestly achievable without redacting
`matched_value` too.

The repository workflow-artifact rollup (`repository_workflow_artifacts.go`)
separately surfaces `unpinned_action_refs`: the raw `owner/repo@ref` string
for each action step whose ref is not a full-length commit SHA, using the
same `ghactionsref.Pinned` classifier. This list draws from the same
action-repository detection the rollup uses elsewhere, which excludes
`actions/checkout` specifically (only `actions/checkout`, not all `actions/*`
actions) because that step is modeled through its own checkout-repository
signal, not as a plain action dependency. A mutable `actions/checkout@<tag>`
therefore does not appear in `unpinned_action_refs`; the list is not an
exhaustive audit of every unpinned `uses:` in the file.

A `with: ref:` value passed to `actions/checkout` (checking out a specific
ref of the TARGET repository, distinct from the `uses:` ref pinning the
action/workflow ITSELF) is not captured by either signal today. This is a
known non-signal, tracked as future scope, not a partial implementation to
rely on.

**Slug-detector consolidation (issue #5526).** The owner/repo (or in-repo
path) slug detectors behind the `DEPLOYS_FROM`/`DEPENDS_ON` targets above --
remote reusable-workflow repo, third-party action repo, and local
reusable-workflow path -- used to be reimplemented once per package
(`go/internal/relationships/github_actions_evidence.go` and
`go/internal/query/entity/content/fallback/content_github_actions.go` /
`repository_workflow_artifacts.go` each carried their own `@`-index parsing).
They now delegate to `go/internal/ghactionsref`'s `ReusableWorkflowRepo`,
`ActionRepo`, and `LocalReusableWorkflowPath`, the same package that already
supplied `Parse` and `Pinned` for the `ref_value`/`ref_pinned` fields
documented above. This is a behavior-preserving refactor -- differential
tests assert byte-identical slug output between the pre-#5526 per-package
implementations and the shared `ghactionsref` functions -- so no extraction
family, canonical relationship type, resolver behavior, or graph/query truth
in this document changed. See `go/internal/ghactionsref/README.md` for the
package's ownership boundary and the one preserved quirk
(`ActionRepo`'s non-stripped trailing `@ref` for a two-segment
`owner/repo@ref` value).

### Declared-Revision Edge Properties

The `source_revision` and `first_party_ref_version` `Details` fields
described above are, as of issue #5441, also persisted directly as
properties on the resolved graph edge itself -- not only carried through
`Details` to the evidence-artifact surface -- for the five canonical
cross-repository relationship types: `DEPLOYS_FROM`,
`DISCOVERS_CONFIG_IN`, `PROVISIONS_DEPENDENCY_FOR`, `USES_MODULE`, and
`READS_CONFIG_FROM`. This lets a query answer "which git revision, or which
first-party module/workflow version, is this deployment/dependency edge
declared against" directly from the edge, without a second read through the
evidence-details layer this page documents.

See [Edge Source-Tool Provenance](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/edge-source-tool-provenance.md) for the
full edge-property contract: absent-value semantics on the pinned NornicDB
backend, the resolver's cross-fact winner rule when evidence disagrees, and
why a third candidate property (`destination_namespace`) was scoped,
implemented, and then deliberately removed before merge rather than shipped
as a property with no evidence producer on any of the five edge types.

## Matching Rules

Relationship extraction uses the catalog passed into `DiscoverEvidence`.
Catalog entries map repository IDs to known aliases. Extractors call
`matchCatalog`, which compares candidate strings against aliases with
case-insensitive substring matching.

Operational consequences:

- missing aliases cause sparse relationship evidence
- overly broad aliases can create unrelated candidates
- source files in nested Git checkouts must be indexed as independent
  repositories before cross-repo evidence can resolve truthfully
- GCP provider relationships require unique catalog matches for both endpoint
  full resource names; one-sided, ambiguous, self, partial, or unsupported
  matches produce no relationship evidence

## GCP Cloud Relationships

`gcp_cloud_relationship` facts are provider-resource evidence. They are not
repository files, so `DiscoverEvidence` routes them before the normal
file/content guard. The extractor emits `GCP_CLOUD_RELATIONSHIP` only when the
provider reports `support_state=supported`, the source full resource name
matches exactly one catalog repository, and the target full resource name
matches exactly one different catalog repository. The resulting relationship is
`DEPENDS_ON` with confidence above the default resolver threshold, preserving
the provider relationship type in evidence details for review.
Account- or region-scoped cloud collector commits do not persist this evidence
directly; deferred relationship backfill re-anchors admitted GCP relationship
evidence to the inferred source repository generation.

The extractor decodes each `gcp_cloud_relationship` payload through the Contract
System v1 typed seam (`factschema.DecodeGCPCloudRelationship`) rather than reading
raw payload keys. A payload missing a required identity field
(`source_full_resource_name`, `target_full_resource_name`, `relationship_type`) or
carrying an unsupported schema major now yields no relationship evidence instead of
a speculative empty-string match; the authoritative `input_invalid` dead letter is
still emitted when the reducer decodes the same fact for its own domain. A
version-less envelope (empty schema version, or the persist-layer `0.0.0` sentinel)
is normalized to the family's major-1 schema version before decode, so existing
persisted facts continue to resolve unchanged. The `GCPCloudRelationshipFactKind`
and `GCPCloudRelationshipSchemaVersion` constants the extractor matches are owned
by `go/internal/facts/cloud`.

The cross-repo resolver does not consume raw `gcp_iam_policy_observation`,
`gcp_dns_record`, `gcp_collection_warning`, or `gcp_image_reference` facts.
Those families remain owned by secrets/IAM, DNS/audit, warning, and
container-image identity contracts unless a future design admits them here.

## Terraform And Terragrunt

Provider-schema support is runtime-owned by Go:

- schema loading and identity-key inference live under
  `go/internal/terraformschema`
- schema-driven extraction lives under `go/internal/relationships`
- packaged provider schemas live under
  `go/internal/terraformschema/schemas/*.json.gz`

Generic public registry module references such as `terraform-aws-modules/eks/aws`
do not create repo-bearing `USES_MODULE` edges. Private host-backed refs can
create repo-bearing module evidence when they resolve to a known local module
repository alias.

Terragrunt helper expressions are normalized only when they can be proven as
repo-local or repo-bearing paths. Unsupported helper expressions produce no
evidence rather than a guessed edge.

## Runtime Families

Terraform-managed runtime summaries stay provider-neutral at extraction time.
Portable module metadata such as `deployment_name`, `repo_name`,
`create_deploy`, `cluster_name`, `zone_id`, and `deploy_entry_point` should be
preserved first. Runtime-family interpretation belongs in shared runtime-family
logic and reducer/query layers, not in one-off parser rules.

ECS and EKS are current examples. Add new runtime families through the shared
registry before adding provider-specific story text.

### Module Resolution For Evidence Schemas

Relationship evidence emission, including the `runtime_declaration.version`
family, resolves fact schemas through the standalone `eshu-sdk` modules
(`collector v0.1.0-rc.3`, `factschema v0.1.0-rc.5`, pinned in `go.mod`, hashes in `go.sum`)
instead of the retired in-tree SDK paths (#8851). Evidence bytes,
relationship types, and the families above are unchanged by the module move.

### Kustomize paths that stay inside the repository

Kustomize repositories are often laid out so a sibling directory IS another
repository's config, checked out alongside. So `../payments-service/base` can
genuinely name the `payments-service` repository, while `./base` names nothing
outside this one. Eshu's calibration corpus scores the first as a strong
reference. Filtering every same-repo-shaped path out before the matcher would
remove that strong reference, so the extractor does not do that.

Two narrow classes are dropped before matching. The first is a manifest file
inside the overlay's own repository, such as `s3.yaml`, `./install.yaml`, or
`overlays/report.yaml`. It has a `.yaml`, `.yml`, or `.json` suffix, no `..`
segment, no URL scheme, `:`, `@`, or `?`, and, when the path has more than one
segment, a first segment without a dot. The catalog matcher strips a trailing
`.yaml`, so without this rule `s3.yaml` would match a repository named `s3`
(issue #12696). A `..` path such as `../payments-service/deployment.yaml` and
a host-style remote such as `github.com/org/repo/deploy.yaml` are unaffected.

The second class is an explicit same-repo reference: a `./` entry that does
not escape with `..` after cleaning, or an absolute `/` entry (issue #12708).
Parent refs such as `../payments-service/base` and remote refs such as
`github.com/acme/deployable-source//k8s?ref=v1.4.0` are kept.

Kustomize evidence comes only from `resources`, `components`, `bases`,
`helmCharts`, and `images`. Inline patches, generators, and annotations are
never offered to the matcher, so an IAM policy action like `s3:GetObject` in a
patch cannot create a `DEPLOYS_FROM` edge (issue #12696).

Helm and Kustomize `DEPLOYS_FROM` matching is also scoped (issue #12708).
Discovery is skipped when any directory segment is `tests`, `test`,
`testdata`, `fixtures`, `__fixtures__`, `examples`, `example`, or `templates`;
`charts/` is not banned. `Chart.yaml` never contributes its own `name`, and
`home` or `sources` must be URL-shaped. URL and path candidates must match a
full path segment after scheme, tag, digest, query, and fragment are removed.
Bare names must have one unique catalog owner and length at least 4, and
generic tokens such as `s3`, `install`, and `report` never match on these legs.

The local/remote split still matters for a different reason: it decides which
entries can support an `EXTENDS_BASE` edge between overlays. A remote target in
any form kustomize accepts is not a base — a full URL, the `git@host:org/repo`
shorthand, a `git::`-prefixed target, and the scheme-less
`github.com/org/repo//path?ref=v1` all name another repository. A directory
named for a version, like `v1.2/base`, does not, despite the dot.

## Mixed-Source Repositories

A repository can contain several evidence families at once:

- Argo CD Applications and ApplicationSets
- Kustomize overlays
- Helm values (structured `image.repository` references only; raw scalar scanning is disabled to prevent false positives) and Helm chart references (URL-shaped `Chart.yaml` `home` and `sources`, plus dependency `name` and `repository` only; the chart's own `name` and free-text fields such as `description` and `keywords` are never matched)
- Terraform or Terragrunt modules
- Dockerfiles or Docker Compose files
- GitHub Actions workflows
- Jenkins or Ansible automation

Do not downcast a mixed repository to a single family if the indexed content
proves multiple families are present. The resolver can emit multiple typed
relationships for the same repository, and the read side can summarize multiple
families without changing canonical truth.

## In-Tree Package Manifest Dependencies

First-party manifest dependencies resolve directly to repository-to-repository
`DEPENDS_ON` edges without requiring an external package-registry collector
(issue #12707). Four `EvidenceKind` constants are registered in
`go/internal/relationships/models.go` and calibrated in
`go/internal/relationships/confidence.go` at `TierReference` (`0.88`) with
positive, negative, and ambiguous fixtures in
`confidence_calibration_corpus_test.go`:

| `EvidenceKind` | Manifest file | Canonical `source_tool` | Coordinate normalization and exclusions |
| --- | --- | --- | --- |
| `NPM_MANIFEST_DEPENDENCY` | `package.json` | `npm` | Trimmed lowercase package name; supports `npm:<target>@<range>` alias specs across `dependencies`, `devDependencies`, `optionalDependencies`, and `peerDependencies`. |
| `MAVEN_MANIFEST_DEPENDENCY` | `pom.xml` | `maven` | Trimmed lowercase `groupId:artifactId` with `<parent><groupId>` fallback and local `<properties>` resolution (unresolved `${...}` fails closed). `<dependencyManagement>` rows (`section` equal to `dependencyManagement` or prefixed with `dependencyManagement:`, i.e., version pins and BOM imports) are excluded and never emit `DEPENDS_ON` edges. |
| `COMPOSER_MANIFEST_DEPENDENCY` | `composer.json` | `composer` | Lowercase `vendor/name` validated by `composer.ValidPackageName` across `require` and `require-dev`; platform constraints (`php`, `ext-*`) match no owner. |
| `PYPI_MANIFEST_DEPENDENCY` | `pyproject.toml` | `pip` | PEP 503 normalized name (`[project].name` with `[tool.poetry].name` fallback; lowercase ASCII with `[-_.]+` collapsed to `-`). |

Projection and truth rules (`go/internal/reducer/manifestdep`, invoked by
`CodeImportRepoEdgeHandler` in the `code_import_repo_edge` reducer pass):

- **Owner index**: active in-tree manifests are loaded from `content_files`
  joined to active `scope_generations`
  (`go/internal/storage/postgres/code/producers/in_tree_manifests.go`).
  Manifests under `node_modules*`, `vendor/`, or fixture directories (`test`,
  `tests`, `fixtures`, `testdata`, `examples`) are excluded from both ownership
  and consumption.
- **Projection lane and provenance**: unique in-tree matches emit deduplicated
  `DEPENDS_ON` upsert intents onto the shared `repo_dependency` lane with
  `evidence_source = "projection/manifest-dependencies"`, `confidence = 0.88`,
  `evidence_kinds`, `evidence_type`, and canonical `source_tool`.
- **Fail-closed filtering**: lockfile rows (`lockfile: true`), central version
  declarations (`central_version_declaration: true`), `source_ambiguous: true`
  rows, multi-repository ownership collisions for the same
  `(ecosystem, normalized_package_name)`, self-dependencies
  (`consumer == owner`), and unknown/external packages emit zero edges.
- **Retraction**: `BuildRepoEdgeRefreshIntents` emits a retract-only intent
  under `evidence_source = "projection/manifest-dependencies"` for any consumer
  repository that produces zero manifest-dependency upserts in the current
  generation, retracting stale manifest edges without disturbing edges owned by
  `resolver/cross-repo`, `projection/code-imports`, or
  `projection/package-consumption`.

## Retraction And Empty Generations

An active relationship generation is authoritative even when it has no resolved
relationships. If a later generation for a repository scope has no evidence, or
if all current evidence is rejected or below the resolver confidence threshold,
the reducer must publish a repo-dependency retraction intent for the affected
source repository and activate the empty generation. Query surfaces should then
read no resolved rows for that scope, and the repo-dependency projection runner
must retract graph edges for the source repository before writing any surviving
current edges.

## Evidence Quality Rules

Every evidence fact should carry:

- stable `evidence_kind`
- chosen `relationship_type`
- confidence score
- plain-language rationale
- file path, graph source, or source details
- extractor/family-specific detail that lets a reviewer explain the edge

If a reviewer cannot understand why the edge exists from persisted evidence,
the extractor is too opaque. Resolver ordering uses
`slices.Sorted(maps.Keys(...))` over candidate groups so resolved edges stay
deterministic across runs.

# Relationship Evidence, Resolution, Deployable Units, and Runtime Stories

This page documents relationship evidence extraction, resolution, deployable-unit correlation, confidence calibration, tag taxonomy seams, observability, and runtime stories owned by `go/internal/relationships` and downstream Go reducers/query layers.

## Ownership and Resolver Contract

`go/internal/relationships` owns evidence models, extraction, candidate grouping, assertion handling, confidence filtering, and resolved relationship output. `DiscoverEvidence` and `Resolve` do not write graph edges directly; reducer-owned cross-repo resolution loads facts, catalog aliases, and assertions, resolves relationships, and persists the rows.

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

`Resolve` groups evidence by `(source_entity_or_repo, target_entity_or_repo, relationship_type)`, keeps maximum confidence, counts evidence rows, merges detail previews, applies assertions, filters below `DefaultConfidenceThreshold` (`0.75`), and deduplicates/sorts output.

### Confidence Semantics and Assertions

Correlation relationships expose `confidence`, `resolution_source`, `evidence_type`, `evidence_kinds`, and `confidence_basis`:

| `confidence_basis` | Meaning |
| --- | --- |
| `evidence_constant` | Single evidence fact; score is the extractor family's weight. |
| `evidence_aggregate` | Multiple facts combined by the bounded corroboration formula. |
| `assertion_override` | Control-plane assertion override (`confidence = 1.0`, `resolution_source = assertion`), not parser certainty. |

Code `CALLS`/`REFERENCES` edges use `resolution_method` instead; never compare numeric confidence across code and correlation edges without checking basis/method. The answer-level truth envelope stays separate. The resolver does not globally suppress generic `DEPENDS_ON` when a typed edge also passes for the same pair. Assertions support `reject` (removes the exact triple) and `assert` (adds/overrides at `1.0`); any other decision string is ignored by `groupAssertions`.

## Evidence Families

`EvidenceKind` constants live in `models.go` and are persisted; renaming them requires a storage compatibility plan.

| Family | Evidence examples | Common relationship types |
| --- | --- | --- |
| Terraform | `app_repo`, `app_name`, GitHub repo fields, IAM/SSM permissions, config paths, module sources, provider-schema identity | `PROVISIONS_DEPENDENCY_FOR`, `READS_CONFIG_FROM`, `USES_MODULE`, `RUNS_ON` |
| Terraform remote state | `data "terraform_remote_state"` (`TERRAFORM_REMOTE_STATE`) by exact literal `(backend, bucket, key)`, `*.tfvars`/Terragrunt input evaluation, or context-disambiguated S3 `key` across active state scopes (including indexed `[*]` addresses); unresolved/conflicting/ambiguous/self emit nothing | `READS_CONFIG_FROM`, `READS_REMOTE_STATE` |
| Terragrunt | Dependency `config_path`, repo-local/repo-bearing helper paths, module sources (unsupported helpers emit nothing) | `DISCOVERS_CONFIG_IN`, `USES_MODULE`, `PROVISIONS_DEPENDENCY_FOR` |
| CloudFormation / SAM | Structured `cloudformation_resources` `TemplateURL` (`CLOUDFORMATION_TEMPLATE_URL`) and `cloudformation_cross_stack_imports`/`exports` (`CLOUDFORMATION_CROSS_STACK_IMPORT`, `source_tool = "aws"`); unresolved, ambiguous, or self-referential targets emit nothing | `DEPLOYS_FROM`, `READS_CONFIG_FROM` |
| Helm | Structured `image.repository` values; URL-shaped `Chart.yaml` `home`/`sources` and dependency `name`/`repository` (never chart's own `name`, `description`, or `keywords`) | `DEPLOYS_FROM` |
| Kustomize | `resources`, `components`, `bases`, `helmCharts`, `images` only (inline patches/generators/annotations excluded) | `DEPLOYS_FROM` |
| Argo CD | Application sources, ApplicationSet discovery, deploy/template sources, destination platform hints | `DEPLOYS_FROM`, `DISCOVERS_CONFIG_IN`, `RUNS_ON` |
| Flux (cross-repo) | `FluxGitRepository` `spec.url` via strict `repositoryidentity.NormalizeRemoteURL` equality (never fuzzy matcher) | `DEPLOYS_FROM` |
| Crossplane packages | `pkg.crossplane.io` `spec.package` (`CROSSPLANE_PACKAGE_INSTALL`) and `meta.pkg.crossplane.io` `spec.dependsOn` (`CROSSPLANE_PACKAGE_DEPENDENCY`) by exact `repo_slug`/remote URL or single-segment/ECR repo name | `DEPLOYS_FROM`, `DEPENDS_ON` |
| In-tree package manifests | `package.json` (`NPM_MANIFEST_DEPENDENCY`), `pom.xml` (`MAVEN_MANIFEST_DEPENDENCY`), `composer.json` (`COMPOSER_MANIFEST_DEPENDENCY`), `pyproject.toml` (`PYPI_MANIFEST_DEPENDENCY`) | `DEPENDS_ON` |
| GitHub Actions | Reusable workflows, checkout repos, repo-bearing inputs, action repos, local reusable workflows (delegated to `go/internal/contract/actions/ref`) | `DEPLOYS_FROM`, `DEPENDS_ON` |
| Jenkins / Groovy, Ansible | Shared-library refs, GitHub URLs, playbook/role refs, inventories, automation entrypoints | `DEPENDS_ON` and read-side controller context |
| Packer | `.pkr.hcl`/`.pkr.json`: Ansible provisioner `playbook_file`/`role_paths` (`PACKER_ANSIBLE_PLAYBOOK`), `source_ami`/`source_ami_filter` (`PACKER_BASE_AMI`) | `DEPENDS_ON` |
| Dockerfile / Docker Compose | Source labels, build contexts, image refs, explicit `depends_on` services | `DEPLOYS_FROM`, `DEPENDS_ON` |
| GCP cloud relationships | Supported `gcp_cloud_relationship` facts decoded via `factschema.DecodeGCPCloudRelationship` where both endpoints uniquely match distinct catalog repos | `DEPENDS_ON` |

### Key Extraction and Matching Rules

- **Catalog matching:** Extractors use `matchCatalog` (case-insensitive substring match against repository aliases). Missing aliases yield sparse evidence; overly broad aliases create false candidates; nested Git checkouts must be indexed as independent repos.
- **GitHub Actions pin metadata:** Strictly for `GITHUB_ACTIONS_*` evidence, `ref_value` (raw `@ref`, omitted when no `@`) and `ref_pinned` (`true` iff 40-hex or 64-hex full commit SHA; no `ref_kind` guessing) project onto `EvidenceArtifact` nodes and Postgres rows. The workflow rollup exposes `unpinned_action_refs` (excluding `actions/checkout`; `with: ref:` is a known non-signal).
- **Declared-revision edge properties:** `source_revision` and `first_party_ref_version` also persist directly on resolved `DEPLOYS_FROM`, `DISCOVERS_CONFIG_IN`, `PROVISIONS_DEPENDENCY_FOR`, `USES_MODULE`, and `READS_CONFIG_FROM` edges (Edge Source-Tool Provenance).
- **GCP cloud relationships:** Routed before file guards; deferred relationship backfill re-anchors admitted evidence to the inferred source repo generation. Raw `gcp_iam_policy_observation`, `gcp_dns_record`, `gcp_collection_warning`, and `gcp_image_reference` facts are excluded. Missing required identity fields or unsupported schema majors emit no evidence (version-less/`0.0.0` normalizes to major 1).
- **Terraform provider schemas:** Bundles and the `(provider source, major, type)` resolver come from the pinned `github.com/eshu-hq/eshu-sdk/terraformschema` module, and static resource category and service classification resolves via `github.com/eshu-hq/eshu-sdk/parsercontract/terraform/resource`. `go/internal/relationships` uses the embedded bundles unless `ESHU_TERRAFORM_SCHEMA_DIR` is set; an override that does not load logs one `ERROR` and disables schema-driven Terraform evidence instead of falling back. Packer relationship evidence consumes `parsed_file_data.packer_metadata` emitted by the parser (with no core HCL re-parse fallback; malformed legacy `.json` Packer templates still increment `DiscoveryStats.PackerParseErrors.JSON` with `slog.Warn`). Public registry refs like `terraform-aws-modules/eks/aws` do not create repo-bearing `USES_MODULE` edges; private host-backed refs do when matching a catalog alias. Runtime summaries stay provider-neutral (ECS/EKS via shared registry). Evidence schemas resolve via standalone `eshu-sdk` modules (`collector`, `factschema`, `parsercontract`).
- **Terraform module source scoping:** Same-repo relative or absolute paths (`./`, `/`) and unresolved template interpolations (`${...}`, `{{...}}`, and bare `$IDENT` — `hasUnresolvedTerraformPlaceholder`) do not emit cross-repo `USES_MODULE` edges. Git module URLs strip `?ref=` / `#fragment` and post-scheme `//subdir` before qualified suffix matching (preserving raw `source_ref` for `first_party_ref_version`) while failing closed on bare short/generic aliases, ambiguous single-token aliases, conflicting qualified org slugs, or duplicate qualified git / private-registry aliases (uniquely-owned winner required, counted before self-exclusion). Private-registry matches likewise reject bare short/generic or conflicting-org aliases before checking uniqueness while keeping provider monorepo aliases (`terraform-modules-<provider>`, `terraform-module-<provider>`). Local and parent-relative `../` module and Terragrunt paths require scoped precision (length >= 4, unique owner, excluding generic tokens such as `s3`, `iam`, `bucket`, `default`, `module`, `modules`, `local-modules`, `terraform`, `s3-bucket`, `iam-role`), failing closed on multi-level escapes (`../../...` above the repo root) and ambiguous multi-repo matches; exact one-level sibling-repo escapes (`../<sibling>/...` from a known file path) accept only the leading sibling segment, while repo-internal and helper-derived paths accept only the final segment. Resolved `USES_MODULE` `evidence_preview` retains up to 64 deterministically sorted distinct `source_ref` entries so downstream `resolved_repo_id` enrichment covers 6th+ `//subdir` sources. Catalog projection (`reducer/terraform/catalog`) skips fixture directories (`examples`, `example`, `testdata`, `fixtures`, `__fixtures__`), strips URL userinfo (`user:token@`) from scheme-bearing git URLs before placeholder checks and from persisted `source`, rejects unresolved interpolation source paths/hosts/subdirs and include-dependent Terragrunt helpers (`${get_parent_terragrunt_dir()}`, `${path_relative_to_include()}`), normalizes calling-file helpers (`${path.module}`, `${get_terragrunt_dir()}`) to `./...` and repo-root helpers (`${get_repo_root()}`, `${path.root}`) to repo-root form (`modules/vpc`), and strips only interpolated query params (`?ref=` / `?version=`) while keeping clean params (e.g. `depth=1`). `Writer.ReplaceScopeGeneration` purges stale rows, skips rows matching `${`, `{{`, or bare `$IDENT` with a structured `slog.WarnContext` (`dropped_count`, `scope_id`, `generation_id`), and catalog reads (`storage/postgres/terraform/catalog`) filter only on `d.normalized_source NOT LIKE '%${%' AND d.normalized_source NOT LIKE '%{{%'` while projecting sanitized `source` (falling back to `d.normalized_source` if the pre-query segment still carries `${` or `{{`, e.g. pre-reprojection URL userinfo) and `raw_version` so pre-reprojection `?ref=${...}` and credential-bearing URL consumers stay visible without leaking raw tokens.
- **Terraform backend stack-directory scoping:** `CommitAnchor.BackendRelativePath` (`go/internal/relationships/tfstatebackend/resolver.go`, populated from `DiscoveryCandidate.ConfigRelativePath`) carries the repo-relative config file that declared the winning backend when every winning-commit row agrees on one non-empty path. Drift evidence (`extractExternalModuleCallsForStack`) and Neo4j `MATCHES_STATE` external-module resolution (`PlanExternalModuleMatchResolution`, outermost module name only) scope module declarations to that backend's stack directory plus local callees reachable from it, so sibling environment stacks in a monorepo (for example `environments/dev`, `environments/qa`, `environments/prod`) never create false `ambiguous_terraform_module_call` findings or lend declarations across stacks. A `.tf` backend with no declaration in its own stack stays unmatched; only a Terragrunt `.hcl` backend whose stack directory declares nothing falls back repo-wide. Conflicting declarations inside the stack directory itself still fail closed as ambiguous.
- **Kustomize and Helm scoping:** Same-repo manifest filenames (`s3.yaml`, `./install.yaml`, `overlays/report.yaml` without `..`/URL) and non-escaping `./` or `/` entries are dropped before matching (while `../other/base` and remote URLs are kept; remote targets never create `EXTENDS_BASE`). Discovery skips `tests`, `test`, `testdata`, `fixtures`, `__fixtures__`, `examples`, `example`, and `templates` (`charts/` allowed). Bare names require a unique owner, length >= 4, and exclude generic tokens (`s3`, `install`, `report`).
- **Structured `parsed_file_data` cutover & parser boundary guard:** `DiscoverEvidence` prefers structured `file` facts and suppresses redundant raw YAML fallback per `(repo, path)` for Kustomize, Argo CD (an ApplicationSet with generator repos and a `{{ ... }}` template in its content, including one that mixes literal and templated sources, keeps raw rendering; a pure-literal one is suppressed), Helm `dependencies`, and Ansible (once structured role/playbook buckets are present). CloudFormation is structured-only, and its fail-closed outcomes (no exporter, several exporters, false condition) are tallied in `DiscoveryStats.CloudFormationCrossStack` and logged per batch; Ansible raw `yaml.NewDecoder` and Helm `Chart.yaml` `home`/`sources` fallbacks remain active only until `eshu-parser` emits those buckets. `boundary_guard_test.go` freezes the non-test file set and raw YAML/`hcl/v2` imports in `go/internal/relationships/`.
- **Mixed-source repos & retraction:** Never downcast a multi-family repository to one family; emit all proven typed relationships. An active generation with zero surviving relationships is authoritative: the reducer publishes a repo-dependency retraction intent so stale edges are retracted before writing surviving ones. Every evidence fact carries `evidence_kind`, `relationship_type`, `confidence`, rationale, file/graph source, and family-specific detail.

### In-Tree Package Manifest Dependencies

First-party manifest dependencies resolve directly to `DEPENDS_ON` edges (`TierReference` `0.88`, `evidence_source = "projection/manifest-dependencies"`) via `go/internal/reducer/packages/manifest` during `code_import_repo_edge`:

| `EvidenceKind` | Manifest | `source_tool` | Normalization and exclusions |
| --- | --- | --- | --- |
| `NPM_MANIFEST_DEPENDENCY` | `package.json` | `npm` | Lowercase name; supports `npm:<target>@<range>` across `dependencies`, `devDependencies`, `optionalDependencies`, `peerDependencies`. |
| `MAVEN_MANIFEST_DEPENDENCY` | `pom.xml` | `maven` | Lowercase `groupId:artifactId` with `<parent><groupId>` and local `<properties>` (unresolved `${...}` fails closed); `<dependencyManagement>` excluded. |
| `COMPOSER_MANIFEST_DEPENDENCY` | `composer.json` | `composer` | Lowercase `vendor/name` across `require` and `require-dev`; `php`/`ext-*` excluded. |
| `PYPI_MANIFEST_DEPENDENCY` | `pyproject.toml` | `pip` | PEP 503 normalized `[project].name` / `[tool.poetry].name`. |

Manifests under `node_modules*`, `vendor/`, or test/fixture/example dirs are excluded. Lockfiles, central version declarations, `source_ambiguous` rows, multi-repo ownership collisions, self-dependencies, and external packages emit zero edges. When a generation has zero manifest upserts, `BuildRepoEdgeRefreshIntents` retracts stale `projection/manifest-dependencies` edges without disturbing other evidence sources.

## Deployable-Unit Correlation Contract

Deployable-unit correlation is reducer-owned graph truth (`DomainDeployableUnitCorrelation`): `repository/file facts -> workload candidate extraction -> resolved deployment overlay -> rule evaluation -> admitted/dropped decision -> canonical graph edge -> API/MCP/console readback`, publishing `deployable_unit_correlation`. Admitted candidates with a resolved deployment repo write `(:Repository)-[:CORRELATES_DEPLOYABLE_UNIT]->(:Repository)` via `evidence_source = "reducer/deployable-unit-correlation"`; rejected, ambiguous, weak, stale, or endpoint-less candidates retract that evidence source and write no edge. Empty candidate sets are a no-op (never create placeholder nodes or synthetic environments).

| Admission state | Meaning | Graph effect |
| --- | --- | --- |
| `admitted` | Explicit evidence identifies one deployable unit for one canonical repo/workload scope. | Writes `CORRELATES_DEPLOYABLE_UNIT` after endpoint readiness passes. |
| `dropped_weak` | Evidence below rule pack admission threshold. | No edge; diagnostics only. |
| `dropped_ambiguous` | Multiple plausible unit keys, repos, environments, or deployment sources. | No edge; preserves ambiguity reason. |
| `dropped_unresolved` | Referenced repo/workload/instance/platform/deployment source missing in active generation. | No edge; retries only if required readiness phase is building. |
| `dropped_stale` | Stale or superseded generation. | No edge. |
| `deferred_not_ready` | Required endpoint materialization phase not yet committed. | Retryable reducer error; no edge yet. |

- **Endpoints & edge fields:** Match already-committed `Repository`, `Workload`, `WorkloadInstance`, `Platform`, or `CloudResource` nodes only (never create endpoints as a side effect). Required fields: `scope_id`, `generation_id`, source repo ID, deployment repo ID (when part of proof), workload/instance ID (when present), admission state, confidence, method/rule pack, bounded reason, evidence source, observed source generation, correlation key (never credentials, private addresses, tokens, secrets, or raw provider payloads).
- **Drop invariants & read surface:** Drop on repo/namespace/folder/Dockerfile name only; multi-service deployment repo without an exact tie-breaker; CI/CD build-only proof; out-of-scope/unscanned repo; non-retryable missing endpoints; stale candidates; or duplicate rows disagreeing on unit key/environment/platform/source repo. Expose as `exact` only after graph truth exists; otherwise return missing/building/stale/ambiguous/unsupported with provenance (`confidence`, method, reason, evidence source, freshness, next status call). Implementation gate: prove across 7 layers (fixture intent, reducer truth, direct graph truth, API/MCP parity, performance no-regression, concurrency/idempotency, 3 AM observability) via `go test ./internal/reducer ./internal/storage/cypher ./internal/query ./internal/mcp -count=1`, `scripts/verify/performance-evidence.sh`, and `scripts/verify/package-docs.sh`.

## Correlation Confidence Calibration

Per-signal confidence priors live in two overridable registries (`WithOverrides(...)`) guarded against hand-tuning drift by an independent synthetic golden set: `DefaultConfidenceRegistry` (`go/internal/relationships/confidence.go`, tested by `confidence_calibration_test.go` + `confidence_calibration_corpus_test.go`) and `DefaultWorkloadSignalConfidence` (`go/internal/reducer/workload/signal_confidence.go`, tested by `workload_signal_calibration_test.go`).

- Every registered `EvidenceKind` and `WorkloadSignalKind` requires >=2 positive and >=1 negative golden cases (`TestGoldenSetCoverage`, `TestWorkloadGoldenSetCoverage`) with **fixed** `GoldenConfidence` literals (positive = clean-match prior; negative = positive × 0.88; ambiguous = positive × 0.80, requiring corroboration); `TestBadOverrideFailsCalibrationGate` and `TestWorkloadBadOverrideFailsCalibrationGate` prove non-vacuity.
- `TestPerKindCalibrationMatchesRegistry` and `TestWorkloadPerKindCalibrationMatchesRegistry` hold each prior within **±0.05** of its fixed golden positive mean alongside a deterministic 0.01-step F1 sweep (lowest threshold wins ties).
- `DefaultConfidenceThreshold = 0.75` sits below the lowest registered prior (`GCPCloudRelationship = 0.82`); `runtime_confirmed = 0.95`. Tier-ordering invariants (`TestConfidenceTierMonotonicity`, `TestConfidenceRegistryEntriesRespectTierFloors`, `TestWorkloadSignalTierFloorsMonotonic`, `TestWorkloadSignalRuntimeSignalsOutrankCISignals`) are enforced independently. Run: `cd go && go test ./internal/relationships ./internal/reducer -run 'Calibrat|GoldenSet|Ambiguous|Sweep|Golden' -v -count=1`.

## Tag Taxonomy Seam

Tags are source evidence until reducer correlation admits stronger truth (`go/internal/reducer/cloud/tags`). Today the package provides the seam — `Normalizer`, `ObservationBatch`/`ObservedResource`/`NormalizedResource`/`NormalizationResult`, `DefaultRuntimeContract` (`normalizer` component, `cloud_resource_uid` keyspace), and `PublishNormalizationResult` (publishing `(cloud_resource_uid, canonical_nodes_committed)` via `readiness.PhasePublisher`) — without a concrete alias pack, override schema, tag-distribution fact family, or `/admin/status` `tag_taxonomy` block. Raw tag keys/values stay source evidence, normalized tags stay derived with provenance, `Name` tags/resource names cannot admit workload/owner/service/environment truth alone, missing scans are coverage gaps (not negative evidence), and raw tag values never enter metric labels.

## Runtime Topology, Graph Readiness, and Stories

Runtime topology uses reducer/materializer edges (`Repository -[:DEFINES]-> Workload`, `WorkloadInstance -[:INSTANCE_OF]-> Workload`, `WorkloadInstance -[:RUNS_ON]-> Platform`, `Repository -[:PROVISIONS_PLATFORM]-> Platform`, `WorkloadInstance -[:DEPLOYMENT_SOURCE]-> Repository`). Always count platforms through `Repository -> Workload <- WorkloadInstance -> Platform`, never a direct `Repository -[:RUNS_ON]-> Platform` shortcut.

Shared edge domains gate on durable Postgres phase rows in `graph_projection_phase_state` ([Service Workflows](../architecture.md#service-workflows-and-operator-checkpoints), [Shared-Write Operations](telemetry/metrics-reducer-storage.md#shared-write-operations)): `code_calls` requires `canonical_nodes_committed`; `sql_relationships` and `inheritance_edges` require `semantic_nodes_committed`.

Repository and service responses are story-first (`story`, `deployment_overview`, then drill-downs). `deployment_overview` (`deployment_artifacts`, `delivery_paths`, `delivery_workflows`, `delivery_family_paths`, `delivery_family_story`, `topology_story`, `direct_story`, `shared_config_paths`, `workloads`, `platforms`, `infrastructure_families`) summarizes existing truth without creating canonical edges; `shared_config_paths`, `consumer_repositories`, and controller-driven automation (Jenkins/Groovy + Ansible) are read-side context only unless canonical evidence exists. `POST /api/v0/impact/trace-deployment-chain` preserves exact endpoints (`topology_edges[]` for `DEFINES`/`INSTANCE_OF`, `instances[].platforms[].topology_edges[]` for direct `RUNS_ON`, separate `provisioned_platforms[]` for `PROVISIONS_DEPENDENCY_FOR`/`PROVISIONS_PLATFORM`), reports four independent completeness families (`runtime_topology_limits`, `deployment_source_limits`, `cloud_resource_limits`, `k8s_resource_limits`; missing/contradictory metadata is `completeness unverified`), emits canonical `cloud_resources` from materialized `USES` edges only (`READS_CONFIG_FROM` stays in bounded `uncorrelated_cloud_resources`), scopes controllers via `controller_overview.entity_limits`, and includes only `image_refs` attached to surviving Kubernetes rows.

## Observability and Debugging

Relationship mapping uses Go reducer/materialization spans, metrics, and JSON logs (not legacy `relationships.*` logs):

- **Metrics:** `eshu_dp_queue_depth`, `eshu_dp_queue_oldest_age_seconds`, `eshu_dp_reducer_run_duration_seconds`, `eshu_dp_canonical_write_duration_seconds`.
- **Spans:** `reducer.cross_repo_resolution`, `reducer.sql_relationship_materialization`, `reducer.inheritance_materialization`, `canonical.write`, plus nested `postgres.exec`/`postgres.query`/`neo4j.execute`.
- **Log fields:** `message`, `pipeline_phase`, `domain`, `scope_id`, `generation_id`, `failure_class`, `trace_id`, `span_id` (`event_name` optional). Watch `cross-repo relationship resolution started/completed`, `sql relationship materialization started/completed`, `inheritance materialization started/completed`, `canonical atomic/sequential write completed`, and `neo4j transient error, retrying`.

Debugging: (1) missing edge -> verify evidence family in fixtures, check reducer queue/latency, inspect `reducer.cross_repo_resolution` and nested DB/graph spans, correlate `scope_id`/`generation_id`/`failure_class`; (2) slow write -> check `eshu_dp_canonical_write_duration_seconds`, `canonical.write`, and nested `neo4j.execute`; (3) query disagrees with reducer truth -> confirm canonical storage truth first and treat mismatches as `eshu-api` shaping gaps. Resolver ordering uses `slices.Sorted(maps.Keys(...))` over candidate groups so resolved edges stay deterministic across runs. Prove changes across extractor (`go/internal/relationships`), reducer/materialization (`go/internal/reducer`, `storage/postgres`, `storage/cypher`), and query/story (`eshu-api`) with positive, negative, and ambiguous repo families.

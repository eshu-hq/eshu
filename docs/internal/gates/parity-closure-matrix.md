# Parity Closure Matrix

This page records the current code-backed truth of the Go platform.

A row is only marked `Closed` when the behavior is implemented in Go and backed
by direct code inspection plus targeted tests or validation in the current
codebase.

Use this page to answer:

- what is already closed in Go
- what is only partially closed
- which bounded gaps prevent a stronger support claim

## Status Legend

| Status | Meaning |
| --- | --- |
| `Closed` | Implemented in Go and directly validated from code plus focused tests |
| `Partial` | Implemented in part, or documented broadly but not fully re-audited end to end |
| `Open` | Still needs targeted implementation or full proof before claiming parity |

## Current Matrix

| Area | Status | Current truth | Primary evidence | Bounded gap |
| --- | --- | --- | --- | --- |
| Long-running runtimes | `Closed` | API, MCP, ingester, reducer, and bootstrap runtime shapes are implemented in Go (`eshu-api` and `eshu-mcp` moved to satellite repos; headless `core-api`, `ingester`, `reducer`, and `bootstrap-index` stay in-tree) | `go/cmd/core-api`, `go/cmd/ingester`, `go/cmd/reducer`, `go/cmd/bootstrap-index`, `eshu-api`, `eshu-mcp`; runtime docs and local testing runbook | Keep deployment docs aligned as runtime wiring evolves |
| Shared runtime admin contract | `Closed` | `/healthz`, `/readyz`, `/admin/status`, and optional `/metrics` are mounted through shared Go runtime packages | `go/internal/runtime/*`, `go/internal/status/*`, `docs/public/reference/health-readiness.md` | Continue using the shared contract for new services instead of bespoke probes |
| Structured Go telemetry | `Closed` | Go runtimes emit JSON logs plus OTEL metrics/traces through shared telemetry packages | `go/internal/runtime/observability.go`, `go/internal/telemetry` references in docs and tests | Keep field names stable for operator tooling |
| Terraform provider-schema packaging | `Closed` | Provider schemas are packaged in-repo and loaded from `go/internal/terraformschema/schemas/*.json.gz` | `go/internal/terraformschema/*`, provider docs under `docs/public/guides/terraform-provider-schemas.md` | Broader provider coverage can expand later without changing runtime ownership |
| Projector canonical readiness publication | `Closed` | Projector publishes `canonical_nodes_committed` after canonical node writes succeed | `go/internal/projector/runtime/projection.go`, `go/internal/projector/runtime/projection_test.go::TestRuntimeProjectPublishesCanonicalNodesCommittedAfterCanonicalWrite` | No remaining focused gap; broader end-to-end corpus proof still strengthens the claim |
| Reducer semantic readiness publication | `Closed` | Semantic-entity materialization publishes `semantic_nodes_committed` after semantic node writes succeed | `go/internal/reducer/code/semantic/materialization.go`, `go/internal/reducer/code/semantic/materialization_test.go::TestSemanticEntityMaterializationPublishesSemanticNodesCommitted` | No remaining focused gap; broader end-to-end corpus proof still strengthens the claim |
| Durable phase-state storage | `Closed` | Bounded graph-readiness state is stored in Postgres `graph_projection_phase_state` and included in bootstrap schema order | `go/internal/storage/postgres/graph_projection_phase_state.go`, `go/internal/storage/postgres/graph_projection_phase_state_test.go`, `go/internal/storage/postgres/migrations/012_graph_projection_phase_state.sql`, `go/internal/storage/postgres/schema_test.go` | No remaining focused gap |
| Shared edge readiness gating | `Closed` | Shared edge domains wait on semantic readiness before writing when they require semantic node presence | `go/internal/reducer/intents/shared/worker/readiness.go`, `go/internal/reducer/intents/shared/worker/process.go`, `go/internal/reducer/code/call/projection/runner.go`, related tests | End-to-end fixture proof across larger corpora |
| Code calls / SQL / inheritance edge domains | `Closed` | These domains are explicitly gated by semantic readiness in reducer flow | `domainRequiresSemanticNodeReadiness` and related tests in `go/internal/reducer` | Keep docs aligned if more domains join the gating set |
| Relationship verb contract | `Closed` | Public docs define the canonical resolver-owned verb set, and Go tests now pin that vocabulary exactly while keeping runtime topology edges on the read side where documented | `docs/public/reference/relationship-mapping.md`, `go/internal/relationships/models_test.go`, `eshu-api` go/internal/query/repository_context_relationship_overview_test.go | Keep broader family audits aligned, but the verb-contract boundary itself is now proven |
| GitHub Actions relationship evidence | `Partial` | Go already extracts reusable-workflow refs, repo-local workflow refs, checkout targets, workflow-input repositories, action repositories, workflow delivery-command families, and workflow artifact summaries; the remaining gap is broader mixed-repo and deployment-trace closure, not missing extraction | `go/internal/relationships/github_actions_evidence.go`, `eshu-api` go/internal/query/entity/content/fallback/content_github_actions.go, go/internal/query/repository_workflow_artifacts.go, go/internal/query/repository_deployment_overview_workflow_delivery_test.go, `go/internal/reducer/crossrepo/cross_repo_evidence_type.go` | Expand acceptance proof across real multi-repo workflow estates and close any remaining trace/story integration gaps |
| Jenkins / Ansible controller-driven evidence | `Partial` | Go already extracts Jenkins shared-library and GitHub-repository evidence, Ansible role references, and repository controller artifacts with fixture-backed query coverage; the remaining gap is full controller-driven deployment-story closure across larger corpora | `go/internal/relationships/jenkins_evidence.go`, `go/internal/relationships/ansible_evidence.go`, `go/internal/relationships/ansible_jenkins_fixture_test.go`, `eshu-api` go/internal/query/repository_controller_artifacts.go, go/internal/query/repository_controller_artifacts_test.go, `go/internal/reducer/crossrepo/cross_repo_evidence_type.go` | Broaden controller-driven delivery proof against real Jenkins/Ansible repos and tighten end-to-end story parity |
| Docker / Compose relationship evidence | `Partial` | Go already extracts Docker Compose build/image/depends_on evidence, Dockerfile source-label evidence, runtime artifacts, and query-story surfaces; the remaining gap is broader Dockerfile relationship richness and mixed-repo corpus proof | `go/internal/relationships/docker_compose_evidence.go`, `go/internal/relationships/dockerfile_evidence.go`, `eshu-api` go/internal/query/repository_runtime_artifacts_dockerfile.go, go/internal/query/repository_docker_compose_depends_on_test.go, go/internal/query/relationship_platform_workflow_fixture_test.go | Expand Dockerfile evidence beyond source-label-only cases and add mixed deployment corpus validation |
| Terraform / Terragrunt helper-path relationship coverage | `Partial` | Go already parses Terraform/Terragrunt HCL, emits module-source and helper/config-path evidence, and surfaces those paths on query/read flows; the remaining gap is consistent helper normalization, opaque `read_terragrunt_config()`, transitive mixed-layout closure, and instance-level expansion | `go/internal/parser/hcl_language.go`, `go/internal/parser/hcl/helpers.go`, `go/internal/parser/hcl/expression_helpers.go`, `go/internal/relationships/evidence.go`, `go/internal/relationships/terragrunt_helper_evidence.go`, `eshu-api` go/internal/query/content_relationships_terraform.go, go/internal/query/repository_config_artifacts_hcl.go | Tighten helper normalization for `terraform.source` and `dependency.config_path`, then add mixed-layout regression fixtures and broader corpus proof |
| Public docs truth for runtime/readiness flow | `Closed` | Public docs now describe projector/reducer phase readiness as implemented in Go instead of implying hidden coupling | this page plus `service-runtimes.md`, `architecture.md`, `relationship-mapping.md`, `telemetry/index.md` | Keep docs current as code changes land |
| Repo-wide docs truth for every language and feature page | `Partial` | Major public runtime/docs cleanup is already landed, but the full `docs/public` tree is still being audited against code | current public docs plus targeted scans | Unaudited public claims remain partial until checked against handlers, commands, tests, and package docs |

## Open Closure Areas

| Area | Status | Current truth | Bounded gap |
| --- | --- | --- | --- |
| Terraform / Terragrunt helper normalization | `Partial` | Module-source, dependency, and helper-built relationship edges already exist in Go | Helper normalization is pattern-driven and transitive mixed-layout closure is shallow |
| Controller / workflow relationship parity | `Partial` | GitHub Actions, Jenkins, Ansible, Dockerfile, and Compose evidence pipelines exist in Go | Generic content-relationship builder coverage and mixed-corpus story proof are not fully closed |
| Partial language families | `Open` | JavaScript, PHP, Java, Rust, SQL, CloudFormation, JSON, Crossplane, Helm, and Kubernetes have documented support boundaries | Each family remains partial until direct parser/query evidence proves the stronger claim |
| Public docs family cleanup | `Open` | Runtime and telemetry cleanup has landed | Some public CLI, API, MCP, and runtime claims still need code-backed audit |
| Closure-table maintenance | `Open` | This matrix is grounded by targeted audits | Status rows must stay aligned as implementation evidence changes |

## Audited Language Families

| Family | Status | Current truth | Primary evidence | Bounded gap |
| --- | --- | --- | --- | --- |
| Go | `Closed` | The documented Go parser surface is supported end to end; only bounded parser nuances remain on the page. | `docs/public/languages/go.md`, `go/internal/parser/engine_test.go`, `go/internal/parser/golang/go_embedded_sql_test.go`, `go/internal/query/*go*` | Keep the small limitation note honest, but this is not a parity blocker. |
| Python | `Closed` | The documented Python surface is supported end to end on the Go path, including graph-backed query promotion and story surfaces. | `docs/public/languages/python.md`, `go/internal/parser/python/engine_python_semantics_test.go`, `eshu-api` go/internal/query/python_semantics_promotion_test.go | Keep broader corpus validation moving, but no page-level parser/query gap remains. |
| TypeScript | `Closed` | The documented TypeScript surface is supported end to end, including graph-backed metadata and semantic bundles. | `docs/public/languages/typescript.md`, `go/internal/parser/javascript/engine_typescript_advanced_semantics_test.go`, `eshu-api` go/internal/query/typescript_graph_metadata_test.go | Whole-program inference remains outside this documented claim. |
| Kotlin | `Closed` | The documented Kotlin receiver, chaining, and constructor surfaces are supported end to end. | `docs/public/languages/kotlin.md`, `go/internal/parser/kotlin/engine_kotlin_*`, `eshu-api` go/internal/query/code_relationships_graph_kotlin_* | Broader whole-program inference remains outside this documented claim. |
| Kustomize | `Closed` | The documented Kustomize overlay, patch, and typed deploy-source surfaces are supported end to end. | `docs/public/languages/kustomize.md`, `go/internal/parser/yaml/engine_yaml_semantics_kustomize_test.go`, `eshu-api` go/internal/query/content_relationships_kustomize_* | `components`/`configurations` and inline patch bodies remain bounded non-goals. |
| ArgoCD | `Closed` | The documented ArgoCD application, ApplicationSet, fallback, and deployment-trace surfaces are supported end to end. | `docs/public/languages/argocd.md`, `go/internal/parser/yaml/engine_yaml_semantics_test.go`, `eshu-api` go/internal/query/content_relationships_argocd_*, go/internal/query/impact/trace_deployment_argocd_test.go | Helm/plugin-specific generator details and `ignoreDifferences`/custom health checks remain bounded non-goals. |
| JavaScript | `Partial` | The documented JavaScript surface is supported, but some runtime-dependent behavior remains bounded. | `docs/public/languages/javascript.md`, `go/internal/parser/javascript/engine_semantics_test.go`, `eshu-api` go/internal/query/language_query_graph_first_test.go | Computed expressions and dynamic `require()` targets stay intentionally bounded. |
| PHP | `Partial` | The documented PHP surface is supported, but fully dynamic dispatch remains bounded. | `docs/public/languages/php.md`, `go/internal/parser/php/php_language_parent_static_test.go`, `eshu-api` go/internal/query/codequery/relationships/graph_kotlin_php_test.go | Reflection-heavy call sites and arbitrary alias flow remain outside this documented claim. |
| Java | `Partial` | The documented Java surface is supported, but generic and lambda modeling is still bounded. | `docs/public/languages/java.md`, `go/internal/parser/engine_managed_oo_test.go`, `eshu-api` go/internal/query/language_query_metadata_test.go | Generic bounds/wildcards, anonymous inner classes, and lambdas remain incomplete. |
| Rust | `Partial` | The documented Rust surface is supported, but lifetime-aware graph semantics remain bounded. | `docs/public/languages/rust.md`, `go/internal/parser/engine_systems_test.go`, `eshu-api` go/internal/query/codequery/relationships/rust_graph_test.go | Macros and lifetime-aware inference remain outside this documented claim. |
| SQL | `Partial` | The documented SQL/dbt surface is supported, but compiled lineage still has bounded gaps. | `docs/public/languages/sql.md`, `go/internal/parser/sql_*`, `go/internal/parser/dbtsql/lineage_parity_test.go` | Unresolved refs, opaque templated expressions, complex macros, and derived expressions remain bounded. |
| Terraform | `Partial` | The documented Terraform surface is supported, but cross-file semantic resolution remains bounded. | `docs/public/languages/terraform.md`, `go/internal/parser/hcl/hcl_terraform_test.go`, `eshu-api` go/internal/query/repository_config_artifacts_* | `count`/`for_each`, dynamic blocks, and cross-file `var`/`module` references remain partially modeled. |
| Terragrunt | `Partial` | The documented Terragrunt surface is supported, but helper-built HCL remains bounded. | `docs/public/languages/terragrunt.md`, `go/internal/parser/hcl/hcl_terragrunt_test.go`, `eshu-api` go/internal/query/content_relationships_terraform_test.go | `read_terragrunt_config()` stays opaque and locals keep helper calls as raw text. |
| CloudFormation | `Partial` | The documented CloudFormation surface is supported, but intrinsic-function resolution remains bounded. | `docs/public/languages/cloudformation.md`, `go/internal/parser/cloudformation/parser_test.go`, `eshu-api` go/internal/query/entity_content_cloudformation_fallback_test.go | `!Ref`, `!Sub`, and `!GetAtt` stay stringly typed. |
| Crossplane | `Partial` | The documented Crossplane surface is supported, but composition transforms remain bounded. | `docs/public/languages/crossplane.md`, `go/internal/parser/yaml/engine_yaml_semantics_test.go` | Patch transforms, validation schema detail, and composition functions stay outside this documented claim. |
| Helm | `Partial` | The documented Helm surface is supported, but hooks and weight modeling remain bounded. | `docs/public/languages/helm.md`, `go/internal/parser/yaml/engine_yaml_semantics_kustomize_test.go` | No query/content fallback surface yet and hook metadata remains unstructured. |
| Kubernetes | `Partial` | The documented Kubernetes surface is supported, but selector and CRD modeling remain bounded. | `docs/public/languages/kubernetes.md`, `go/internal/parser/engine_infra_test.go`, `eshu-api` go/internal/query/content_relationships_k8s_test.go` | Container images are not separate nodes and CRDs stay generic. |
| JSON Config | `Partial` | The documented JSON/dbt surface is supported, but generic JSON remains intentionally shallow. | `docs/public/languages/json.md`, `go/internal/parser/json/json_language_test.go`, `go/internal/parser/dbtsql/json_dbt_test.go` | Generic JSON is shallow and dbt lineage keeps bounded gaps for unresolved refs and macros. |

## What This Means Right Now

The bounded graph-readiness slice is closed:

- projector canonical publication
- semantic publication
- Postgres phase-state persistence
- reducer readiness gating
- tests, `go vet`, and `golangci-lint`

The open parity boundaries are concentrated in these code-bearing and
truth-bearing tracks:

- Terraform / Terragrunt extraction and helper-path parity
- controller and workflow evidence parity
- remaining partial language-family proof
- public docs truth sweep for runtime, CLI, and MCP surfaces
- keeping this closure matrix current as each slice lands

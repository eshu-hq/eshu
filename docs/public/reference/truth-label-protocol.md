# Truth Label Protocol and Deployment Truth Tiers

Truth labels are the wire-level authority contract for HTTP API, MCP, and CLI responses (`go/internal/runtime/apicontract/envelope.go`, `go/internal/contract/truth`). Deployment truth tiers classify the strongest class of deployment evidence available for a traced workload or finding (`go/internal/contract/truth/deployment_tiers.go`).

## Truth Levels and Canonical Envelope

Programmatic HTTP clients opt in with `Accept: application/eshu.envelope+json` to receive `{"data": {}, "truth": {}, "error": null}` (successful responses set `data` + `truth`, `error: null`; failures set `error` and usually `data: null`).

| Level | Meaning |
| --- | --- |
| `exact` | Authoritative graph truth or durable semantic truth. |
| `derived` | Deterministic result from indexed entities, content, or structured relational state. |
| `partial` | A budgeted read stopped at its work budget before proving completeness (ordered prefix, `truncated: true`, resume cursor — today: unscoped file-content search). |
| `fallback` | Exploratory result, useful but not authoritative. |

High-authority capabilities (transitive call graphs, call-chain paths, dead-code cleanup) must return `unsupported_capability` rather than silently downgrading to `fallback`. `authoritative` is not a wire field; infer authority from `level == "exact"` plus capability semantics.

### Truth Fields

| Field | Contract |
| --- | --- |
| `level`, `capability`, `profile` | Rollup truth level, conformance capability ID, and runtime profile (`local_lightweight`, `local_authoritative`, `local_full_stack`, `production`). |
| `basis` | `authoritative_graph`, `semantic_facts`, `content_index`, `hybrid`, `runtime_state`, or `no_backend_read` (always `level: fallback`; currently emitted only on empty-grant pages of `code/language-query`, `code/imports/investigate`, `repositories/by-language`, and `repositories/language-inventory` — not a universal marker for every no-read path). |
| `backend`, `reason` | Optional graph backend (`neo4j`, the only supported value) and human-readable explanation. |
| `freshness` | `{state, observed_at?, detail?, cause?, next_check?}` where `state` is `fresh`, `stale`, `building`, or `unavailable`. |
| `truncated` | Optional boolean set to `true` when the answer is a page of held rows and the rest can be read by paging (for example, MCP response-budget paging alongside `data.next_offset`); omitted on the wire when `false`. |
| `omissions` | Additive list of `{section, detail, total}` (`detail`: `"omitted"`, `"handles"`, or `"response_byte_budget"`; `total`: pre-cut count) set by `trace_deployment_chain`, workload/service context, `POST /api/v0/code/dead-code/cross-repo`, or MCP response-budget paging when a section is omitted, projected to handle rows, or cut to fit the response byte budget. Never read an absent key listed here as "none exist". |

### Freshness Causality (`Stale is not wrong`)

When an answer is not `fresh`, handlers holding proof may attach a closed `cause` and a bounded `next_check` (`go/internal/runtime/apicontract/freshness.go`) without guessing:

| Cause | Meaning |
| --- | --- |
| `pending_repo_generation` | A repository's graph generation has not completed. |
| `reducer_backlog` | Queued reducer projection has not drained. |
| `dead_lettered_domain` | A domain's projection failed and is parked for repair. |
| `missing_collector_completion` | Collector has not reported a completed run. |
| `content_coverage_unavailable` | Content coverage is not yet indexed for the scope. |
| `unsupported_profile` | Active profile cannot serve authoritative truth. |
| `retention_expired` | Requested history was pruned by a retention policy. |
| `pending_search_vector` | Outstanding search-vector build sweep still has pending scopes for semantic/hybrid search. |

Staleness is distinct from correctness (`level`/`basis`). Present stale answers with their `cause` and `next_check`; vary caches/ETags on request payload, `truth.level`, and `truth.freshness.state`.

### Error Codes and Authorization vs. Evidence Truth

Query error codes: `unsupported_capability`, `ambiguous`, `unauthenticated`, `invalid_argument`, `not_found`, `permission_denied`, `backend_timeout`, `backend_unavailable`, `index_building`, `scope_not_found`, `service_not_found`, `capability_degraded`, `overloaded`, `internal_error`, `documentation_read_model_unavailable`, `component_registry_unavailable`.

Keep three axes strictly separate:
- **Caller authorization:** `unauthenticated`, `permission_denied`, out-of-grant repo selectors -> `not_found` (no existence leak), empty-grant tokens -> bounded empty/zero shape.
- **Evidence truth:** `missing_evidence`, `stale`/`building`, `unsupported_capability`/`capability_degraded`. Never collapse into `permission_denied`, and never disguise `permission_denied` as clean empty evidence.
- **Source ACL state:** Origin-level permission-hidden/denied state; semantic extraction fails closed on any state other than `allowed`.

### Per-Item Truth, MCP, CLI, and Truth Layers

- **Per-item truth:** Top-level `truth.level` is the worst of item-level and response-level truth.
- **MCP:** Embeds canonical envelope as resource `eshu://tool-result/envelope` (`application/eshu.envelope+json`); text blocks are summaries only.
- **CLI:** `--json` emits the canonical envelope; human output appends `truth=... basis=... capability=...` when non-exact; unsupported capabilities exit non-zero naming current and required profiles.
- **Local dead code (`localgraph.find_dead_code`, `eshu local dead-code`):** emits `truth.profile = "local_lightweight"`, `truth.capability = "localgraph.find_dead_code"`, and omits `truth.backend` (outer metadata carries `"store": "sqlite"`). When the six-clause per-scope predicate holds: `truth.level = "exact"`, `truth.basis = "semantic_facts"`, `analysis.exactness_certified = true`, `analysis.observed_blockers = []`. When it fails: `truth.level = "derived"`, `truth.basis` is `"semantic_facts"`, `"hybrid"`, or `"content_index"`, `truth.reason = "scope has N exactness blocker(s): <sorted distinct kinds>"`, `analysis.exactness_certified = false`, and `analysis.observed_blockers` lists the closed 15-kind blockers sorted by `path`, `line`, `blocker_kind`, `detail`. Hosted core profiles (`local_authoritative`, `local_full_stack`, `production`) never emit `exact` for `code_quality.dead_code`.
- **Reducer layers (`go/internal/contract/truth`):** `source_declaration`, `applied_declaration`, `observed_resource`, `canonical_asset` (`canonical_asset` is reducer output, not an accepted `SourceLayers` input).

## Deployment Truth Tiers

Closed, strictly ordered vocabulary (`go/internal/contract/truth/deployment_tiers.go`, `ClassifyDeploymentTruthTier`). Never invent tier strings without updating the constant, classifier, and this contract.

| Tier | Wire string | `Rank()` | Qualifies | Does not qualify |
| --- | --- | ---: | --- | --- |
| Runtime Confirmed | `runtime_confirmed` | 4 | Exact `reducer_kubernetes_correlation` row (`RUNS_IMAGE`) matching declared image; cloud-observed running instance; or for `supply_chain_impact`, either a query-time `CloudResource` graph probe (`aws_resource` ECS task / image Lambda whose `running_image_digest` equals the finding's subject digest, gated by Postgres owner ledger active generation + scope grants and surfaced in `cloud_runtime_resource_refs`) or a query-time Kubernetes runtime probe (`RUNS_IMAGE` exact subject-digest edge from `KubernetesWorkload` to `ContainerImage`/`ContainerImageIndex`/`ContainerImageDescriptor`, verified against current authorized Kubernetes workload inventory and surfaced in `kubernetes_runtime_workload_refs`). Calibrated at `0.95`. | Config-materialized `WorkloadInstance` rows (`materialized_runtime_instances`), `DEPLOYMENT_SOURCE`/`DEPLOYS_FROM` edges, config environments. |
| Provenance CI/CD Declared | `provenance_ci_declared` | 3 | `exact`/`derived` CI/CD run correlation, deployment attestation, or deployment-linked OCI image identity. | Config-only instances/sources or live Kubernetes observations. |
| Declared Ref | `declared_ref` | 2 | Named ref deployed via `DEPLOYS_REF` edge (*constant defined; no producer wired yet — fail-closed*). | Live, CI/CD, or config-only evidence. |
| Config Only | `config_only` | 1 | Config-materialized `WorkloadInstance`, `DEPLOYMENT_SOURCE`/`DEPLOYS_FROM`, or config environments. | Live or CI/CD-declared evidence. |

### Consumer Surfaces, Known Gaps, and Legacy Mapping

| Surface | Field | Route | Notes / Known gaps |
| --- | --- | --- | --- |
| `trace_deployment_chain` | `deployment_fact_summary.deployment_truth_tier` | `POST /api/v0/impact/trace-deployment-chain` | Maps legacy `overall_confidence_reason`: `live_runtime_observation` -> `runtime_confirmed`; `materialized_runtime_instances`, `canonical_deployment_sources`, `config_only_evidence` -> `config_only`; `no_deployment_evidence` -> omitted. |
| `supply_chain_impact` | `findings[].deployment_truth_tier` | `GET /api/v0/supply-chain/impact/findings` | Differentiates `runtime_confirmed` (via owner-ledger-gated `CloudResource` probe or authorized exact-digest Kubernetes runtime probe), `provenance_ci_declared`, and `config_only` on the findings-list read. |
| Service story | `deployment_overview.deployment_truth_tier` | `GET /api/v0/services/{name}/story` | Computes `hasLiveEvidence` from matching live Kubernetes workload observations (or explicit live-evidence flags) and `hasDeploymentSources` from `deployment_sources`, `provisioning_source_chains`, `deployment_evidence`, and `ci_cd_evidence` deployments, classifying `runtime_confirmed` or `config_only` accordingly. |

### Version Resolution Reuse (`version_resolution_tier`)

`supply_chain_impact` findings also emit `version_resolution_tier` and `version_resolution_corroboration[]` (in `eshu-api`), reusing the exact same closed tier vocabulary to identify which tier backs the judged `subject_digest`/`image_ref`/`observed_version`:

- The reducer bakes `ci_declared_artifact_digest`/`ci_declared_image_ref` only on strong CI matches (digest or image-ref match, never weak repo+env matches). A contradicting CI digest (e.g., a moved tag) never wins `version_resolution_tier`; resolution falls through to the next eligible tier and records the CI claim in `version_resolution_corroboration` with closed `agreement` (`agrees`, `disagrees`, `not_comparable` for cross-axis digest-vs-version comparisons).
- `version_resolution_tier` can be weaker than `deployment_truth_tier` (when a CI hop carries no concrete artifact identity), or present (`config_only` from `observed_version`) when `deployment_truth_tier` is absent (e.g., static npm/PyPI dependency with no workload/image anchor).

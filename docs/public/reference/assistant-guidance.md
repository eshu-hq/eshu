# Assistant Guidance, Fast-Path Hooks, and Query Playbooks

`eshu assistant` writes project-scoped instructions telling AI assistants to prefer Eshu's bounded MCP/API tools for graph-backed questions and to respect Eshu truth labels, freshness, and missing evidence. This is separate from `eshu mcp setup`, which configures the MCP client to launch or reach the Eshu server. Eshu also ships deterministic, catalog-backed query playbooks and investigation workflows for bounded multi-tool orchestration.

## Guidance Install Contract (`assistant_ritual_install.v1`)

By default the assistant ritual is read-only project guidance:

- Writes only the supported platform files below, and only when the user explicitly runs `install`.
- Instructs assistants to ask Eshu first for graph-backed code, deployment, infrastructure, and documentation questions, falling back to raw-file search only when no Eshu tool fits.
- Never installs hooks, intercepts editor actions, mutates source files, changes Git state, starts daemons, or writes private endpoints, bearer tokens, local absolute paths, or owner ports into committed guidance.

### Commands and Target Files

| Command | Effect |
| --- | --- |
| `eshu assistant install [--verify]` | Write or refresh the managed guidance block; `--verify` adds safe local ritual diagnostics. |
| `eshu assistant status [--verify]` | Report whether each platform block is installed and current (plus local MCP tool visibility with `--verify`). |
| `eshu assistant uninstall` | Remove only the managed block; deletes a file only if it held nothing else. |
| `eshu assistant hook preflight` | Opt-in local Claude Code-style PreToolUse planner (does not install hooks or call live APIs). |

Flags: `--path <dir>` overrides the project root; `--platform <claude|codex|cursor>` restricts the target (unknown IDs fail closed without guessing). If a target file fails to read/write, the command stops and reports the error; earlier updated files stay updated and remaining files stay untouched.

| Platform | Committed file | Notes |
| --- | --- | --- |
| Claude Code | `CLAUDE.md` | MCP server setup stays in Claude MCP config (`eshu mcp setup`). |
| Codex | `AGENTS.md` | Guidance alone does not prove active Codex MCP visibility. |
| Cursor | `.cursor/rules/eshu.mdc` | Cursor MCP config remains separate. |

Guidance lives between `<!-- BEGIN ESHU GUIDANCE -->` and `<!-- END ESHU GUIDANCE -->`. Reinstall rewrites only inside those markers and is byte-identical on repeat runs. After changing a file, `install` prints `git add` hints so teammates and CI share the block.

### Endpoint Discovery, File Admission, and Tool Surfaces

Guidance references Eshu's discovery order rather than literal endpoints:
1. The MCP client entry written by `eshu mcp setup`.
2. Environment variable references (`ESHU_MCP_URL`, `ESHU_MCP_TOKEN`) — never raw values.
3. `eshu first-run`, `eshu hosted-setup`, or `eshu mcp setup --verify` to prove connectivity and auth.

Generated guidance instructs assistants to:
- Start from a narrow canonical scope (`repo_id`, service, environment, resource, file, or symbol) and honor `truncated`, `next_offset`, and `next_cursor`.
- Treat a missing file from `get_file_content`, `get_file_lines`, or `list_repository_files` as possibly not indexed: files are indexed when matching a parser-registry name/prefix/extension/doc format, `.gitmodules`, or `CODEOWNERS`. Dotfiles are not hidden (`.eslintrc.js` and `.github/workflows/ci.yml` are indexed; `.env` is not), while gitignored, `.eshuignore`, [default-pruned directory](../use/index-repositories.md#default-skips), ignored-extension, generated, or non-admitted symlink targets are omitted.
- Read `truth.level` (`exact`, `derived`, `partial`, `fallback`) and `truth.freshness.state` (`fresh`, `stale`, `building`, `unavailable`), stating missing evidence explicitly ([Truth Label Protocol](truth-label-protocol.md)).
- Name the question rather than a hard-coded tool so guidance works identically across `full`, `router`, and `core_router` MCP tool surfaces (`ESHU_MCP_TOOL_SURFACE` or `?surface=`; see [MCP Reference](mcp-reference.md#tool-surface)).

### First-Run Diagnostics

`eshu assistant status --verify` and `install --verify` verify local guidance currency, local MCP setup generation, and in-process read-only MCP tool visibility without writing MCP config, starting hooks, querying the graph, or printing secrets. Hosted endpoint and auth verification belong to `eshu mcp setup --verify`, `eshu first-run`, and `eshu hosted-setup`.

| Failure | Required behavior |
| --- | --- |
| Unsupported assistant | Report unsupported; never write a best-guess file. |
| Missing MCP server / token / endpoint | Leave guidance installed; report missing reference without printing secret values. |
| Stale or building index | Surface freshness state; do not answer as current truth. |
| Ambiguous or broad prompt | Request a narrower scope; prefer summary/count/handle tools first. |

## Fast-Path Hook Contract (`assistant_fast_path_hook.v1`)

Fast-path hooks are an optional, opt-in integration that surfaces bounded Eshu context before broad source exploration (Read, Grep, Glob, file search, symbol lookup). The shipped CLI surface is `eshu assistant hook preflight`, a local Claude Code-style PreToolUse planner that reads hook JSON from stdin and emits advisory `additionalContext` only when the input is narrow and safe. It never installs hooks, auto-enables hooks, queries MCP/API, caches data, or mutates source.

### Supported Host Boundary and CLI Preflight

| Host family | Boundary |
| --- | --- |
| Claude Code-style PreToolUse | Supported for opt-in local preflight planning without mutating tool requests. |
| Codex, Cursor, other MCP clients | Guidance-only until the host documents an equivalent bounded, read-only, timed hook point. |

```bash
eshu assistant hook preflight --host claude --enabled --json
```

When a safe advisory is available, stdout contains only Claude hook JSON with `hookSpecificOutput.hookEventName = "PreToolUse"` and an `additionalContext` string naming the bounded Eshu tool family, narrow scope, limit, timeout, truth profile, freshness state, and truncation state. It never sets `permissionDecision` or `updatedInput`. On disabled, unsupported, disallowed, broad, timed-out, denied, or malformed inputs, it fails open with exit code `0` and empty stdout.

### Triggers, Query Shape, Latency, and Safety Rules

- **Allowed triggers:** Source file read, text/symbol search, glob/file discovery, editor symbol lookup, and prompt-visible requests for blast radius, deployment chain, service story, or infrastructure ownership. Never runs on write, edit, format, delete, commit, push, shell, secret-management, provider, or deployment commands.
- **Bounded query shape:** Requires canonical scope, explicit `limit`, deterministic ordering, server-side timeout, and visible truth/freshness/truncation metadata. First call must be a cheap summary/count/handle/story-status read, never whole files or broad graph expansions.
- **Latency budget:** Default `200 ms` wall time for local hot-path preflight. On timeout, fail open (allow the original action and optionally report `eshu_hook_timeout`).
- **Cache and output:** Optional caches are process/user-local only with safe handle keys (never raw absolute paths, tokens, private endpoints, or provider IDs) and must preserve degraded freshness/truncation labels. Output is advisory context only and must never include tokens, private hostnames/paths/addresses, raw payloads, prompts, or large excerpts.
- **Safe failure codes:** `eshu_mcp_unavailable`, `eshu_hook_timeout`, `eshu_permission_denied` (without exposing scopes or private names).
- **Implementation gate for future live hooks:** Opt-in enablement + uninstall, failing tests for every failure mode, bounded MCP/API proof, p50/p95/max latency measurement against the 200 ms budget, publish-safety scan, and PR regression/observability evidence.

## Query Playbooks

Eshu's query playbooks and investigation workflows are deterministic, versioned, catalog-backed workflow planners. Neither executes tools, reads Postgres/Neo4j, calls providers, or exposes raw Cypher (`execute_cypher_query`, `execute_language_query`, `visualize_graph_query` are rejected by validation).

Implemented in `go/internal/query/playbook/{definition,validate,catalog}.go` (root aliases in `go/internal/query/query_playbook_alias.go`), each `QueryPlaybook` declares `id`, `name`, `version` (golden-test pinned), `prompt_family`, `required_inputs`, ordered `steps` (`tool`, bounded `params` via `from_input` or `const_int`/`const_string`/`const_bool`, `expected_truth` as `AnswerTruthClass`, `evidence_expected`, optional `drilldowns`), and `failure_modes` (`condition`, `meaning`, first-class `fallback`) to reach an [Answer Packet](answer-packets.md). `(QueryPlaybook).Resolve(inputs)` is pure: it rejects undeclared inputs, requires all `required` inputs, drops omitted optional inputs, and returns bounded `ResolvedCall`s plus failure modes. [Operator Digest](operator-digest.md) may reference catalog playbook IDs with bounded arguments derived from source answers.

### Playbook Catalog (`PlaybookCatalog()`)

| ID (`1.0.0`) | Prompt family | Ordered workflow |
| --- | --- | --- |
| `service_story_citation` | `service.story` | `get_service_story` -> `build_evidence_citation_packet` |
| `repository_code_topic_investigation` | `code.topic` | `investigate_code_topic` -> `get_code_relationship_story` |
| `documentation_truth_citation` | `documentation.truth` | `get_documentation_evidence_packet` -> `check_documentation_evidence_packet_freshness` |
| `incident_context_evidence_path` | `incident.context` | `get_incident_context` -> `get_service_story` |
| `supply_chain_impact_explanation` | `supply-chain.impact` | `explain_supply_chain_impact` -> `build_evidence_citation_packet` |
| `secrets_iam_trust_chain_posture` | `secrets-iam.posture` | `list_secrets_iam_identity_trust_chains` -> `count_secrets_iam_posture` |
| `incremental_freshness_readiness` | `freshness.readiness` | `get_generation_lifecycle` -> `get_semantic_capability_status` |
| `hosted_onboarding_governance_status` | `hosted.governance` | `get_index_status` -> `get_component_extension_diagnostics` |
| `change_surface_source_investigation` | `change.surface` | `find_change_surface` -> `get_relationship_evidence` |
| `query_to_service_context` | `query.service_context` | `search_semantic_context` (`rerank: true`) -> `get_service_story` -> `build_evidence_citation_packet` |
| `query_to_code_topic_context` | `query.code_topic_context` | `search_semantic_context` (`rerank: true`) -> `investigate_code_topic` -> `get_code_relationship_story` |
| `query_to_incident_context` | `query.incident_context` | `search_semantic_context` (`rerank: true`) -> `get_incident_context` -> `build_evidence_citation_packet` |
| `query_to_supply_chain_context` | `query.supply_chain_context` | `search_semantic_context` (`rerank: true`) -> `explain_supply_chain_impact` -> `build_evidence_citation_packet` |
| `demo_deployment_to_cloud_resource` | `demo.deployment_to_cloud_resource` | `list_kubernetes_correlations` (demo Q2) |
| `demo_dependency_cross_repo` | `demo.dependency_cross_repo` | `list_package_registry_correlations` (demo Q4) |
| `demo_observability_to_workload` | `demo.observability_to_workload` | `list_observability_coverage_correlations` (demo Q5) |

The `query_to_*` playbooks use reranked `search_semantic_context` strictly for read-only context discovery (never inferring graph truth) and declare failure modes for `semantic_unavailable`/`index_unready`, no hits, stale vectors, ambiguous targets, and truncation. The `demo_*` playbooks back [Your First Five Questions](../getting-started/first-five-questions.md) against `specs/demo-first-answers.v1.yaml`.

Playbook surfaces (reporting `query.playbooks` truth with `runtime_state` basis): HTTP `GET /api/v0/query-playbooks` (paged `limit=20`, `offset`, `truncated`, `next_offset`, `count`, `total`; compact default, `view=full` adds inputs/steps/failure modes), `POST /api/v0/query-playbooks/resolve` (`playbook_id` + `inputs`), MCP `list_query_playbooks` / `resolve_query_playbook`, and CLI `eshu playbooks list` (`view=full&limit=200`) / `eshu playbooks resolve`.

## Investigation Workflows

Guided investigation workflows choose the next bounded tool calls dynamically from caller-provided `missing_evidence` keys, moving calls with missing required anchors into `blocked_next_calls` rather than emitting unscoped calls. Scoped-token requests may list/resolve workflows (catalog data only; underlying evidence tools keep their scope policy). Both routes report `query.investigation_workflows` truth with `runtime_state` basis.

| ID | Output packet | Required evidence | Optional evidence |
| --- | --- | --- | --- |
| `guided_vulnerable_dependency` | `guided-vulnerable-dependency.v1` | `advisory`, `package`, `impact` | `scanner`, `sbom`, `image`, `workload`, `service`, `owner`, `freshness` |
| `guided_deployable_drift` | `guided-deployable-drift.v1` | `admission`, `deployment_config`, `runtime` | `service`, `freshness` |
| `guided_incident_context` | `guided-incident-context.v1` | `incident`, `service`, `changes` | `observability`, `runtime` |

- **`guided_vulnerable_dependency`:** Uses typed optional anchors (`cve_id`, `advisory_id`, `package_id`, `subject_digest`, `image_ref`, `repo_id`, `service_id`, `workload_id`, `owner_ref`) alongside `subject`; declares refusal/missing-evidence modes for absent scanner/SBOM support, stale generations, and permission-hidden reads.
- **`guided_deployable_drift`:** Requires `deployable_unit_id`, `scope_id`, `generation_id`; blocks `admission` until `repo_id` is supplied; runtime drift uses `scope_id` (+ optional `provider`, `account_id`, `project_id`, `subscription_id`).
- **`guided_incident_context`:** Starts from `incident_id`, `service_id`, `repo_id`, `scope_id`, or environment; blocks `incident` until `incident_id` is supplied and downstream routes until a service/repo/scope anchor exists (optional `provider`, `provider_service_id`, `since`, `until`).

Surfaces: HTTP `GET /api/v0/investigation-workflows` (paged `limit=20`, `offset`, `truncated`, `next_offset`; `view=full` includes shapes, grouped tools, starter prompts, failure modes, and missing-evidence routes), `POST /api/v0/investigation-workflows/resolve` (returns `recommended_next_calls`, `blocked_next_calls`, `unmatched_missing_evidence` without guessing unknown keys), and MCP `list_investigation_workflows` / `resolve_investigation_workflow`.

| Missing evidence key | Typical next call |
| --- | --- |
| `scanner` / `advisory` / `package` / `impact` | `get_vulnerability_scanner_read_contract`, `list_advisory_evidence`, `list_package_registry_correlations`, `explain_supply_chain_impact` |
| `sbom` / `image` / `workload` | `list_sbom_attestation_attachments`, `list_container_image_identities`, `list_supply_chain_impact_findings` |
| `service` / `owner` | `get_service_story` or `get_workload_story`, `list_service_catalog_correlations` |
| `admission` / `deployment_config` / `runtime` | `list_admission_decisions`, `investigate_deployment_config`, `list_cloud_runtime_drift_findings` or `trace_deployment_chain` |
| `incident` / `observability` / `changes` | `get_incident_context`, `list_observability_coverage_correlations`, `list_ci_cd_run_correlations` + `list_ci_cd_runs` |
| `freshness` / `permission_hidden` | `get_generation_lifecycle`, `get_hosted_governance_status` |

Verification: `cd go && go test ./internal/query -count=1 -run Playbook && go test ./internal/mcp/playbooks ./internal/mcp -count=1`.

## Related Docs

- [CLI Reference](cli-reference.md)
- [Connect MCP](../mcp/index.md)
- [Truth Label Protocol](truth-label-protocol.md)

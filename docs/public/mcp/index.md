<!-- docs-catalog
title: Connect MCP
description: Shows how to connect Eshu to Claude Code, Codex, Cursor, VS Code, Antigravity, or another MCP client, interpret envelopes, pick tools, and run starter prompts.
type: how-to
audience: practitioner
entrypoint: true
landing: false
-->

# Connect MCP

MCP (Model Context Protocol) is Eshu's assistant-facing interface. Use it when
Claude Code, Codex, Cursor, VS Code, Antigravity, or another MCP client needs
indexed code, dependency, supply-chain, deployment, infrastructure, or
documentation context answered with evidence instead of guesses.

The verified core MCP catalog defines 221 read-only tools. Shipped
`eshu-mcp` `v0.3.0` (`ghcr.io/eshu-hq/eshu-mcp:0.3.0`, used by Helm, the
default `eshu-deploy` Compose stack `compose/docker-compose.yaml`, and embedded
in `eshu/Dockerfile` for source-build `compose/docker-compose.neo4j.yml`)
expands the registry to 228 tools (224 under its opt-in `production` query
profile, which hides 4 experimental code-divergence tools), serves Streamable
HTTP (`POST /mcp`, `DELETE /mcp`) alongside legacy HTTP+SSE (`GET /sse` +
`POST /mcp/message`), and adds `batch_call_tools` as a third router tool
(`find_tool`, `call_tool`, `batch_call_tools`). The default tool surface is
`full`.

## Choose a connection shape

| Shape | Use it when | Endpoint |
| --- | --- | --- |
| Zero-Docker local SQLite (`eshu local mcp` → `eshu-mcp --transport stdio --local-sqlite`) | Single-machine coding-agent code-graph dev on one repo/worktree (`detect_changes`, `get_repo_map`, symbols, callers/callees, call chains, dead code) with no Docker or Neo4j. Defaults to `core_router` + `shape=structured` + `compact=true`. | `eshu local mcp --worktree <repo>` (thin stdio bridge to `eshu-mcp --transport stdio --local-sqlite`; respects `ESHU_MCP_BIN` and forwards `ESHU_LOCAL_INDEXER_BIN`; run `eshu local hooks snippet --client claude\|codex\|antigravity`) |
| Docker Compose HTTP service (multi-repo / full SDLC) | You want the supported local API, MCP, Postgres, and Neo4j stack across multiple repos, cloud/IaC, and security context. | `http://localhost:8081/mcp` on both `compose/docker-compose.yaml` and source-build `compose/docker-compose.neo4j.yml` (`v0.3.0`, which also serves legacy `GET /sse` + `POST /mcp/message`) |
| Deployed HTTP service | You want assistants to query shared indexed state. | Deployed `mcp-server` runtime (`POST /mcp`) |
| Local stdio / HTTP owner (unvalidated) | You are explicitly testing the unvalidated embedded NornicDB workspace owner (`eshu mcp start --workspace-root <repo>`). Use `eshu local mcp` for single-repo code-graph dev or Docker Compose for full SDLC. | `eshu mcp start --workspace-root <repo>` (optional `--transport http --host 127.0.0.1 --port 8081`) |

From an [eshu-deploy](https://github.com/eshu-hq/eshu-deploy) checkout, start
the default pre-built Neo4j stack (API on `http://localhost:8080`, MCP on
`http://localhost:8081` — point clients at MCP, not API):

```bash
export ESHU_API_KEY="$(openssl rand -hex 24)"
docker compose -f compose/docker-compose.yaml up -d
```

For Compose, `./scripts/sync_local_compose_mcp.sh` discovers the MCP port and
token, writes the `eshu-local-compose` client entry, and probes health plus
`tools/list`. For embedded local-owner details (including PostgreSQL 16
fail-closed resets), see [Local MCP](../run-locally/mcp-local.md) and
[First successful run](../getting-started/first-successful-run.md#run-with-local-compose).

## Copy-paste client configs

These configs connect to the default local Compose MCP service
(`compose/docker-compose.yaml`, Streamable HTTP at `http://localhost:8081/mcp`)
using `ESHU_API_KEY` as a bearer token. For a deployed service, substitute
`ESHU_MCP_URL` and a personal token (`ESHU_MCP_TOKEN`); see
[MCP Client Authentication](../operate/mcp-client-auth.md).

**Claude Code**

```bash
claude mcp add --transport http eshu http://localhost:8081/mcp \
  --header "Authorization: Bearer $ESHU_API_KEY"
```

**Cursor** (`.cursor/mcp.json` or `~/.cursor/mcp.json`)

```json
{
  "mcpServers": {
    "eshu": {
      "url": "http://localhost:8081/mcp",
      "headers": { "Authorization": "Bearer ${env:ESHU_API_KEY}" }
    }
  }
}
```

**VS Code** (`.vscode/mcp.json`)

```json
{
  "inputs": [
    { "type": "promptString", "id": "eshu-api-key", "description": "Eshu API key", "password": true }
  ],
  "servers": {
    "eshu": {
      "type": "http",
      "url": "http://localhost:8081/mcp",
      "headers": { "Authorization": "Bearer ${input:eshu-api-key}" }
    }
  }
}
```

**Antigravity** (`~/.gemini/antigravity/mcp_config.json`)

```json
{
  "mcpServers": {
    "eshu": {
      "serverUrl": "http://localhost:8081/mcp",
      "headers": { "Authorization": "Bearer ${env:ESHU_API_KEY}" }
    }
  }
}
```

> **Connecting a legacy HTTP+SSE-only client (or a local binary built at `ESHU_MCP_REF=v0.2.18`)?**
> `eshu-mcp` `v0.3.0` keeps legacy HTTP+SSE (`GET /sse` + `POST /mcp/message`)
> available alongside Streamable HTTP. Switch `--transport http` /
> `"type": "http"` to `sse` and `/mcp` to `/sse` in Claude Code, Cursor, and
> VS Code. For Antigravity (which does not support `/sse`), bridge it over
> stdio with `mcp-remote`:
>
> ```json
> {
>   "mcpServers": {
>     "eshu": {
>       "command": "npx",
>       "args": ["-y", "mcp-remote", "http://localhost:8081/sse", "--header", "Authorization: Bearer ${ESHU_MCP_TOKEN}"]
>     }
>   }
> }
> ```

### Automated client setup and deployed auth

Standalone [`eshu-cli`](https://github.com/eshu-hq/eshu-cli) `v0.2.3+`
generates env-var-reference configs (never raw secrets) for `claude`, `cursor`,
`vscode`, `codex`, `antigravity` (alias `agy`), or `generic`:

```bash
eshu mcp setup --hosted --platform claude   # add --write to merge into config; --service-url for remote
eshu mcp tools                              # inspect advertised tools
```

- **Tool surface**: Default is `full`. Set `ESHU_MCP_TOOL_SURFACE=router`
  (`find_tool`, `call_tool`, plus `batch_call_tools` in `v0.3.0`) or
  `core_router` (10 core tools plus router) to reduce tool-list context size.
  See [Tool Surface](../reference/mcp-reference.md#tool-surface).
- **Result shape**: Default is `dual` (summary text + embedded resource +
  `structuredContent`). `structured` (`?shape=structured` or
  `ESHU_MCP_RESULT_SHAPE=structured`) omits the embedded resource copy and
  roughly halves wire payload size; `eshu mcp setup` opts Claude Code and Codex
  into `structured` automatically. See
  [MCP Result Shape](../reference/mcp-reference.md#mcp-result-shape).
- **HTTP auth requirement**: Hosted HTTP MCP refuses to start without
  `ESHU_API_KEY`, a scoped-token file, or an IdP bearer resolver, binds SSE
  sessions to the opening credential, and returns `401` on unauthenticated
  calls. Local stdio does not require HTTP credentials. See
  [Service Runtimes](../deployment/service-runtimes.md#core-runtime-map).
- **Direct deployed CLI add**: For Codex, run
  `codex mcp add eshu --url "$ESHU_MCP_URL" --bearer-token-env-var ESHU_MCP_TOKEN`
  (stores the env-var name, not the secret). For Claude Code,
  `claude mcp add --scope user --transport http eshu "$ESHU_MCP_URL" --header "Authorization: Bearer $ESHU_MCP_TOKEN"`
  (append `?shape=structured` for one-copy replies; run only from a trusted
  shell because the token expands in CLI arguments).

Restart or reload your client after changing config.

## Read the response envelope

Programmatic clients should read `structuredContent` when present, or (under
`dual`) parse the `application/eshu.envelope+json` resource's JSON `text`. The
human-readable text block is length-capped and never authoritative — do not
parse it.

| Field | Meaning |
| --- | --- |
| `data` | Tool-specific result payload. |
| `truth.level` | `exact`, `derived`, `partial`, `fallback`, or another profile-specific truth level. |
| `truth.truncated` | `true` only on a 64 KiB response-budget cut reachable via `data.next_offset` (absent past the 10,000 `search_entity_content` offset cap). Handler `limit` cuts report `data.truncated` instead. |
| `truth.capability` / `truth.profile` | Capability ID and runtime profile (`local`, `production`, etc.). |
| `truth.freshness.state` | `fresh`, `stale`, `building`, or unavailable evidence. |
| `truth.omissions` | Sections withheld (`omitted`) or reduced to identity rows (`handles`) with pre-cut `total`. Absent when complete. |
| `error` | Structured failure such as `unsupported_capability` or `mcp_response_over_budget`. |

Pass `fields` (for example `["name","file_path"]`) to narrow rows within the
64 KiB budget; see
[Narrow a response](../reference/mcp-reference.md#cookbook-workflows)
and [Truth Label Protocol](../reference/truth-label-protocol.md).

### Default `evidence_detail: handles` tools

Several high-fanout tools default to `evidence_detail: handles` on MCP so
replies stay within the 64 KiB budget:

- **`trace_deployment_chain`**: Primary families return identity rows and
  derived families (`delivery_paths`, `deployment_facts`) are omitted;
  `data.section_detail` and `truth.omissions` name cuts and include
  `drilldown_arguments` (`sections`, `evidence_detail: "full"`, plus original
  `direct_only`, `max_depth`, `include_related_module_usage`).
- **`get_workload_context`, `get_service_context`, `get_service_story`**:
  Artifacts (`resolved_id`) and endpoints return identity rows and counts stay
  exact (`partial_reasons` on context tools; `answer_metadata.partial_reasons`
  on story; `truth.omissions` on all three). Call with `evidence_detail: "full"`
  for full rows; see
  [Context Evidence Budget](../reference/http-api/repositories-ingesters-bundles.md#context-evidence-budget).
- **`find_cross_repo_dead_code`**: Caps `consumer_evidence` at 5 strongest
  groups per row (`consumer_evidence_handles_truncated`) and
  `boundary_consumer_evidence` at 25 while preserving counts. Call with
  `evidence_detail: "full"` and narrow with `consumer_repo_ids` and `limit`.

## Pick the right tool and keep calls bounded

| Need | Start with |
| --- | --- |
| Repo summary or language counts | `get_repo_story`, `count_repositories_by_language`, `list_repositories_by_language`, `get_repository_language_inventory` |
| Service, deployment, resource, or blast radius | `get_service_story`, `investigate_service`, `trace_deployment_chain`, `investigate_resource`, `investigate_change_surface` |
| Exact code search, symbols, calls, imports, dead code, secrets | `find_symbol`, `find_code` (`exact=true`; global substrings need >=3 Unicode chars), `search_file_content`, `get_code_relationship_story`, `find_function_call_chain` (names or `start_entity_id`/`end_entity_id`), `investigate_code_topic`, `investigate_import_dependencies`, `investigate_dead_code`, `investigate_hardcoded_secrets` |
| Optional LLM-assisted provenance (non-canonical) | `list_semantic_documentation_observations`, `list_semantic_code_hints` |

Use raw Cypher only for diagnostics when named tools cannot answer.

- **Confidence & provenance**: Code relationship rows report
  `resolution_method`; repo/correlation rows report `confidence_basis`
  (`evidence_constant`, `evidence_aggregate`, `assertion_override`). Use
  `get_relationship_evidence` with `resolved_id` while retention keeps its
  generation (if not found, re-read repo/service context). Omit
  `min_confidence` (`0..1`) unless you intentionally want to filter ambiguous,
  stale, or missing-confidence rows and the tool schema advertises support.
- **Keep calls bounded**: Pass narrow `repo_id`, service, workload,
  environment, or symbol arguments; use `limit`/`offset`/cursors; check
  `truncated`/`next_offset`/`next_cursor`; use `repo_id + relative_path` or
  `entity_id` instead of server-local paths (content reads prefer Postgres,
  then server workspace, graph cache, and user handoff).
- **Which files are indexed**: File tools see only parser-matched formats, docs,
  `.gitmodules`, and `CODEOWNERS`. Dotfiles like `.eslintrc.js` and
  `.github/workflows/ci.yml` ARE indexed; extensionless unmapped names like
  `.env`, gitignored/`.eshuignore` entries, default-pruned directories
  (`node_modules`, `dist`), generated files, and invalid symlinks are skipped
  ([default skips](../use/index-repositories.md#exclude-local-noise)). Check
  `list_repository_files` before assuming a file is missing.

## Starter prompts

Start narrow: name the repo, environment, workload, file, symbol, or resource.

### Playbook-backed first prompts

Each prompt maps to a [Query Playbook](../reference/assistant-guidance.md#query-playbooks) and its
ordered tools (for readiness or hosted-governance prompts, use status tools
from the [MCP Tool Contract Matrix](../reference/mcp-tool-contract-matrix.md)):

| Starter prompt | Playbook ID | Ordered tools | Expected truth & next step |
| --- | --- | --- | --- |
| "Build the service story for `<service>` and cite the evidence." | `service_story_citation@1.0.0` | `get_service_story` → `build_evidence_citation_packet` | `deterministic`, then `code_hint`; check `truth.freshness`, `limitations`, `recommended_next_calls`. |
| "Investigate `<topic>` in `<repo>` and read the relationship story." | `repository_code_topic_investigation@1.0.0` | `investigate_code_topic` → `get_code_relationship_story` | `code_hint`, then `deterministic`; confirm ranked matches via relationships or source lines. |
| "Resolve this documentation finding and confirm it is still current." | `documentation_truth_citation@1.0.0` | `get_documentation_evidence_packet` → `check_documentation_evidence_packet_freshness` | `semantic_observation`, then `deterministic`; re-fetch if stale. |
| "Find the service behind `<question>` in `<repo>` and tell its story." | `query_to_service_context@1.0.0` | `search_semantic_context` → `get_service_story` → `build_evidence_citation_packet` | `derived` → `deterministic` → `code_hint`; fall back to keyword mode on `semantic_unavailable`. |
| "Investigate `<question>` about `<repo>` code and read the relationship story." | `query_to_code_topic_context@1.0.0` | `search_semantic_context` → `investigate_code_topic` → `get_code_relationship_story` | `derived` → `code_hint` → `deterministic`. |
| "Find the incident behind `<question>` in `<repo>` and read its context." | `query_to_incident_context@1.0.0` | `search_semantic_context` → `get_incident_context` → `build_evidence_citation_packet` | `derived` → `derived` → `code_hint`; check `get_semantic_capability_status` if vectors are stale. |
| "Explain the supply-chain impact behind `<question>` in `<repo>`." | `query_to_supply_chain_context@1.0.0` | `search_semantic_context` → `explain_supply_chain_impact` → `build_evidence_citation_packet` | `derived` → `derived` → `code_hint`; separate provider observations from Eshu-derived state. |

### Role and task prompts

- **Security / supply chain**: "Use Eshu: which deployed images are affected by
  this advisory, and is the vulnerable code reachable?" / "Find possible
  hardcoded passwords, API keys, or secrets in `api-gateway`."
- **Code**: "Who calls `process_payment` across indexed repos?" / "Find the
  implementation of `PaymentProvider`." / "Show the shortest call chain from
  `main` to this handler." / "What code looks dead in `api-gateway`?"
- **Deployment & infra**: "Trace the deployment chain for `payments-api` in
  `prod`." / "Trace this RDS instance back to Terraform." / "Which workloads
  use this database?" / "Compare `prod` and `staging` for `checkout-service`."
- **Change risk & replatforming**: "What breaks if I change `payments-api`?" /
  "What is the blast radius of modifying this Terraform module?" / "Use Eshu to
  compose a re-platforming plan for this workload."
- **Onboarding & runbooks**: "Explain `<service>` to a new engineer with source
  and deployment evidence." / "Create a support runbook for `<service>` in
  `<environment>`."
- **Follow-ups**: "Now narrow that to `platform-qa`." / "Show only the repos
  and files involved." / "What is shared versus dedicated in that dependency
  set?" / "Which part of that path is least certain?"

## Related docs

- [MCP Reference](../reference/mcp-reference.md)
- [MCP Cookbook](../reference/mcp-reference.md#cookbook-workflows)
- [MCP Tool Contract Matrix](../reference/mcp-tool-contract-matrix.md)
- [Local MCP](../run-locally/mcp-local.md)

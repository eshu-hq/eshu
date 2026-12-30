# CLI Reference

Use this page as the command, flag, and runtime reference for the `eshu` CLI. Run `eshu help` on the installed binary for live help output.

## Command Model

Eshu splits CLI ownership across two binaries:

- **Standalone [`eshu-cli`](https://github.com/eshu-hq/eshu-cli) (`v0.2.3+`)** ships full user CLI parity: API reads, repository queries, impact analysis, playbooks, reports, `eshu mcp setup`, `eshu mcp tools`, `eshu demo`, `eshu demo-benchmark`, `eshu docs verify` (backed by core's `specs/docs-truth-surface.v1.json` merged with `eshu-cli`'s command tree; `--persist` stays core-internal and fails closed in `eshu-cli`), `eshu vuln-scan` (`provider-parity`, configured-service `repo`, and workspace-local `repo` autostart over core's redacted `local-host/v1` protocol), plus `scan`, `first-run`, `first-run-benchmark`, `hosted-setup`, `hosted-onboard`, `assistant`, `investigation`, `evidence`, `evidence-packet-dogfood`, and `competitive-parity`.
- **Core `eshu-admin`** (built from this repository as `go/cmd/eshu-admin`) owns the flattened operator admin, component, and status commands (`status`, `component`, `facts`, `reindex`, `collector-failure`, `nvd-baseline`, `reopen-setup`, `repository`, `scope`, `initial-credential`, `reset-initial-credential`, `tuning-report`, `version`, with `admin` retained as a hidden compatibility alias). This repository builds no `eshu` binary; in unified CLI docs below, `eshu <operator-cmd>` examples refer to the `eshu-admin` binary. Workspace-local indexing and stdio MCP ship in the standalone [`eshu-local`](https://github.com/eshu-hq/eshu-local) companion (invoked directly or via `eshu local` in `eshu-cli`).

CLI read commands call the HTTP API, not MCP. MCP is the assistant and IDE integration surface.

## Root Flags and API Target Resolution

| Flag | Scope |
| --- | --- |
| `--database` | Temporarily sets `ESHU_RUNTIME_DB_TYPE` for this process. |
| `--visual`, `-V` | Requests visual output on supported local paths. |
| `--version`, `-v` | Prints the installed CLI version (`dev` on plain source builds). |
| `--help`, `-h` | Prints help. |

`--workspace-root` is command-local on `scan`, `watch`, `graph`, `mcp`, and `workspace watch`.

Commands accepting remote flags (`--service-url`, `--api-key`, `--profile`) resolve targets in order:
1. Command flags (`--service-url`, `--api-key`, `--profile`)
2. Persisted `eshu config` values (`ESHU_SERVICE_URL`, `ESHU_API_KEY`, `ESHU_SERVICE_PROFILE`, `ESHU_REMOTE_TIMEOUT_SECONDS`, plus uppercased profile keys `ESHU_SERVICE_URL_<PROFILE>` / `ESHU_API_KEY_<PROFILE>`)
3. Process environment
4. `http://localhost:8080`

Runtime-only variables (`ESHU_SEMANTIC_PROVIDER_PROFILES_JSON`, `ESHU_SEMANTIC_EXTRACTION_POLICY_JSON`, `ESHU_SAML_PROVIDERS_JSON`, `ESHU_SEMANTIC_SEARCH_LOCAL_EMBEDDER`) are read by API/MCP runtimes, not CLI target resolution.

- **Commands honoring remote flags:** `scan`, `index-status`, flattened `eshu-admin` commands (`reindex`, `repository retire`, `collector-failure list|acknowledge`, `nvd-baseline pause|resume|status`, `scope retire|retire-status`, `tuning-report`, `facts replay|dead-letter|skip|backfill|list|decisions|replay-events`, also accepted via the hidden `admin` alias), `docs verify` (for API-backed container-image checks), `find` (`name`, `pattern`, `type`, `variable`, `content`, `decorator`, `argument`), `analyze` (`calls`, `callers`, `chain`, `deps`, `tree`, `complexity`, `dead-code`, `overrides`, `variable`), `map`, `trace service`, `mcp setup --hosted`.
- **API-backed commands without per-command remote flags (use config, env, or localhost):** `list`, `stats`, `query`, and `workspace status` (registers flags in help, but handler uses config/env).
- **Local runtime commands:** `index`, `watch`, `workspace watch`, `graph`, `local`, `mcp`, `api start`, `serve start`, `neo4j setup`, `config`, `component`.

## Quick Workflows

```bash
# Local index + query
eshu scan .
eshu list
eshu find name PaymentProcessor
eshu analyze callers process_payment

# Remote target via persisted config
eshu config set ESHU_SERVICE_URL https://eshu.qa.example.test
eshu config set ESHU_API_KEY your-token-here
eshu index-status
eshu facts list --status failed
eshu facts replay --work-item-id fact-work-123 --reason "dependency restored"
```

## Command Families

| Family | Owner | Commands | Reference |
| --- | --- | --- | --- |
| Local setup & runtime | `eshu-local` (`local`, workspace stdio MCP) / `eshu-cli` (`mcp setup|tools`) | `local`, `mcp start|setup|tools` | [Local Binaries](../run-locally/index.md#local-binaries-unvalidated), [Graph Backend Operations](graph-backend-operations.md), [Service Runtimes](../deployment/service-runtimes.md) |
| Guided onboarding & demo | `eshu-cli` | `demo up|status|down`, `demo-benchmark`, `first-run`, `first-run report` | [Demo Mode](../getting-started/first-five-questions.md#start-the-demo-stack), [First-Run Evidence](first-run-evidence.md) |
| Indexing & workspaces | `eshu-cli` (`scan`, `index`, `workspace`, `list`, `stats`, `index-status`), delegating local runs to `eshu-local` | See [Indexing and Watch](#indexing-and-watch) below | [Index Repositories](../use/index-repositories.md) |
| Code search & analysis | `eshu-cli` | `find`, `analyze`, `query` (see [Code Analysis and Search](#code-analysis-and-search)) | [Ask Code Questions](../use/code-questions.md), [Language Query DSL](language-query-dsl.md) |
| Query playbooks & ecosystem | `eshu-cli` | `playbooks list|resolve`, `ecosystem overview` | [Query Playbooks](assistant-guidance.md#query-playbooks) |
| Pre-change impact & plan | `eshu-cli` | `change impact`, `change plan` (`--repo-id`, `--base`/`--head` or `--file`; exits non-zero on stale/partial/truncated evidence) | `/api/v0/impact/pre-change`, `/api/v0/impact/developer-change-plan` |
| Code-to-cloud tracing | `eshu-cli` | `trace service`, `map` | [Trace Infrastructure](../use/trace-infrastructure.md), [Relationship Mapping](relationship-mapping.md) |
| Security intelligence | `eshu-cli` | `vuln-scan repo`, `vuln-scan provider-parity` (see [Vulnerability Scanning](#vulnerability-scanning)) | [Security Intelligence](security-intelligence.md) |
| Documentation truth | `eshu-cli` | `docs verify` (local Markdown + optional API-backed image truth checks; `--persist` fails closed in `eshu-cli`) | `specs/docs-truth-surface.v1.json` |
| Reports & evidence packets | `eshu-cli` | `report` (`operator_digest.v1`), `service-report`, `investigation export` (`investigation_evidence_packet.v2`, `json|md|html`), `evidence bundle export|validate` (`evidence_bundle.v1`) | [Operator Digest](operator-digest.md), [Investigation Evidence Packet](investigation-evidence-packet.md), [First-Run Evidence](first-run-evidence.md) |
| Hosted onboarding | `eshu-cli` | `hosted-setup`, `hosted-onboard` | [Hosted Operations Runbook](../operate/hosted-operations-runbook.md) |
| Admin, status & components | Core `eshu-admin` | `status`, `component` (`--json`, `--dry-run`), `facts`, `reindex`, `collector-failure`, `nvd-baseline`, `reopen-setup`, `repository`, `scope`, `initial-credential`, `reset-initial-credential`, `tuning-report` (hidden `admin` alias) | [Health and Readiness](health-readiness.md), [Component Package Manager](component-package-manager.md) |
| System & assistant | `eshu-cli` (`version` in both) | `doctor`, `config`, `neo4j setup`, `version`, `assistant install|status|uninstall|hook preflight` | [System and Configuration](#system-and-configuration), [Assistant Guidance](assistant-guidance.md) |

Maintainer benchmark commands (`demo-benchmark`, `first-run-benchmark`, `answer-quality-scorecard`, `evidence-packet-dogfood`, `competitive-parity validate`) ship in `eshu-cli v0.2.3+` and score release/dogfood artifacts.

## Indexing and Watch

| Command | Runtime contract |
| --- | --- |
| `eshu scan [path]` | Preflights API status and `/api/v0/repositories?limit=1`, runs `eshu-bootstrap-index`, and polls `/api/v0/status/pipeline` until queryable. Flags: `--force`, `--wait=false`, `--timeout` (`30m`), `--poll-interval` (`3s`), `--allow-partial`, `--json` (reports bootstrap/queue-zero timings; collector/projection timestamps remain `null` with warnings), `--discovery-report <file>`, `--workspace-root <path>`. |
| `eshu index [path]` | Runs `eshu-bootstrap-index --path <resolved-root>` and returns on exit without readiness polling. Flags: `--force`, `--discovery-report <file>` (`discovery_advisory.v1`). |
| `eshu list` | Reads current repositories from the configured HTTP API (never inspects local files). |
| `eshu watch [path]` | Foreground local-host watch supervisor: bootstraps missing index state, then debounces file events into repo-level reindexing. |

Eshu skips `.git`, `.terraform`, `.terragrunt-cache`, `.pulumi`, `.crossplane`, `.serverless`, `.aws-sam`, `cdk.out`, `vendor/`, `node_modules/`, `site-packages/`, and `deps/` by default; use [.eshuignore](../use/index-repositories.md#exclude-local-noise) for project exclusions. Local launcher state lives under `ESHU_HOME/state/go-bootstrap-index/`; workspace state lives under `${ESHU_HOME}/local/workspaces/<workspace_id>/` ([Local Data Root Spec](local-data-root-spec.md)). For fleet-wide re-parsing, use `eshu reindex [--repository <selector>]` ([Reconciliation Sweep](reconciliation-sweep.md#reindex-requests)).

## Code Analysis and Search

Analysis and search commands query the indexed API surface; they never scan the local filesystem.

| Command | Use | API route |
| --- | --- | --- |
| `eshu analyze callers <fn>` / `calls <fn>` | Direct or transitive (`--transitive`, `--depth`) callers/callees. | `POST /api/v0/code/relationships` (`CALLS`) |
| `eshu analyze chain <from> <to>` | Shortest call path (`--depth`). | `POST /api/v0/code/call-chain` |
| `eshu analyze deps <module>` / `tree <class>` / `overrides <name>` | `IMPORTS`, bidirectional `INHERITS`, or incoming `OVERRIDES`. | `POST /api/v0/code/relationships` |
| `eshu analyze complexity` | Relationship-based complexity metrics. | `POST /api/v0/code/complexity` |
| `eshu analyze dead-code` | Graph-backed `derived` dead-code candidates (`--repo`, `--limit`, `--exclude`, `--fail-on-found`; reports `truncated=true` when capped). | `POST /api/v0/code/dead-code` |
| `eshu analyze divergence` | Parallel-implementation findings (`--kind`, `--limit`, `--offset`, `--include-tests`, `--report [--top N]`). | `POST /api/v0/code/divergence/findings` or `/report` |
| `eshu analyze variable <name>` | Variable definitions and usage (no `--repo`/`--repo-id` flags). | `POST /api/v0/code/search` |
| `eshu find name <name>` | Legacy graph-domain name resolution; fails closed on untyped global names (never widens into content search; use typed `resolve_entity` or `find pattern`). | `POST /api/v0/entities/resolve` |
| `eshu find pattern|type|variable|decorator|argument <arg>` | Substring, node-type, variable, decorator, or parameter search. | `POST /api/v0/code/search` |
| `eshu find content <text>` | Full-text search across source content. | `POST /api/v0/content/entities/search` |

## Admin Facts Selectors

Each `eshu facts` flag maps directly to one admin API body field (unlisted fields are not accepted):

| Command | Flags | Body fields |
| --- | --- | --- |
| `list` | `--status`, `--scope-id`, `--stage`, `--failure-class`, `--limit` | `statuses` (1 entry), `scope_id`, `stage`, `failure_class`, `limit` |
| `dead-letter` | `--work-item-id`, `--scope-id`, `--stage`, `--failure-class`, `--note`, `--limit` (requires work-item, scope, or stage) | `work_item_ids` (1 entry), `scope_id`, `stage`, `failure_class`, `operator_note`, `limit` |
| `skip` | `--repository-id` (required; repo ID, scope ID, or source key — repository-level only), `--note` | `repository_id`, `operator_note` |
| `backfill` | `--scope-id`, `--generation-id` (one required), `--note` | `scope_id`, `generation_id`, `operator_note` |

## System and Configuration

- **`eshu doctor`:** Checks Eshu config directory, `.env` file, service binaries on `PATH`, API `/health`, Bolt URI, and `ESHU_POSTGRES_DSN`.
- **`eshu neo4j setup`:** Prints environment variables for an explicit Neo4j backend (does not pull images or start containers).
- **`eshu config`:** Manages `${ESHU_HOME}/.env` (`show`, `set`, `reset`, `db neo4j`, `validate [--strict|--reference]`). See [Environment Variables and Configuration](environment-variables.md).
- **`eshu mcp setup`:** Prints client config snippets without writing unless `--write` is passed (merges into existing files; never embeds raw secrets). Supports `--platform <codex|claude|cursor|vscode|generic>`, `--hosted`, `--auth <auto|sso|token|shared-key>`, `--shared-key` (admin/dev opt-in only), `--write`, `--target <path>`, `--verify` (four independent stages: config generated, reachable, tools visible, first query successful), and remote flags. Default `--write` targets: `claude` -> `.mcp.json`, `cursor` -> `.cursor/mcp.json`, `vscode` -> `.vscode/mcp.json` (`servers` key); `codex` (`~/.codex/config.toml`) and `generic` print only. See [Connect MCP](../mcp/index.md).

## Compatibility Stubs

Legacy commands (`clean`, `delete`, `add-package`, `unwatch`, `watching`, `ecosystem index|status`, `workspace plan|sync|index`) remain as stubs printing replacement guidance. Use Go admin/runtime commands, `eshu index` / `eshu reindex`, or `eshu component` instead.

## Vulnerability Scanning

`eshu vuln-scan repo [path]` runs against an explicit API (`--service-url`, config, or `ESHU_SERVICE_URL`) or starts/attaches to the workspace-local runtime over core's redacted `local-host/v1` protocol. It runs in scoped mode by default (`--broad` opts out), deriving its scope plan from `/api/v0/supply-chain/impact/findings` readiness and downgrading `ready_*` to `evidence_incomplete` when aggregate `freshness` is `stale` (`advisory_cache_stale`) or unknown (`advisory_cache_freshness_unknown`).

- **`--json`:** Returns `{data, truth, error}` with `data.report` (`schema_version: "eshu.vulnerability_report.v1"`), raw reducer `data.findings`, `data.scope_mode`, `data.scope_plan`, and `data.scan_performance` (`*_facts` count source facts, and missing scoped registry metadata sets `package_registry_freshness = "missing"`).
- **`--export sarif`:** Writes SARIF v2.1.0 to stdout with run properties for readiness, freshness, scope mode, exit code, missing evidence, and unsupported targets; non-ready scans emit a location-free status result. See [SARIF Export](standalone-vulnerability-scanner-boundary.md#sarif-export-and-cli-scanner-contract).
- **`--export vex`:** Writes `eshu.vex_statements.v1`, mapping only reducer-owned impact statuses (`affected_exact`/`affected_derived` -> `affected`, `not_affected_known_fixed` -> `not_affected`, `possibly_affected`/`unknown_impact` -> `under_investigation`). Non-ready states never emit `not_affected`. Cannot be combined with `--json`.
- **`eshu vuln-scan provider-parity`:** API-backed operator-local parity check (`--allowlist-file`, credentials from local env var) emitting aggregate counts only (no repos, packages, URLs, or tokens).

Exit codes are the authoritative scanner verdict:

| Code | Meaning |
| --- | --- |
| `0` | `ready_zero_findings`: required evidence is ready and no reducer-owned findings exist. |
| `3` | `ready_with_findings`: reducer-owned findings are present. |
| `4` | Non-ready evidence (`not_configured`, `target_incomplete`, `target_skipped`, `evidence_incomplete`, `readiness_unavailable`). |
| `5` | `unsupported`: observed target evidence cannot be resolved by the matcher. |
| `1` | Runtime or transport failure before readiness classification. |

## Version Probes and Status Latency Diagnostics

Direct service binaries in [Service Runtimes](../deployment/service-runtimes.md) accept `--version` / `-v` as a single argument, printing build version and exiting before telemetry or store startup.

Setting `ESHU_STATUS_DIAGNOSTIC_REPORT` on the direct API binary enables bounded diagnostics for `GET /api/v0/status/ingesters/repository` requests, emitting `X-Eshu-Diagnostic-ID` headers correlated with the latency gate's `-diagnostic-client-report <path>` (requires concurrent pilot; missing IDs, overflow, or incomplete reports invalidate evidence).

## Related Docs

- [Environment Variables and Configuration](environment-variables.md)
- [HTTP API](http-api.md)
- [MCP Reference](mcp-reference.md)
- [Operate Eshu](../operate/index.md)

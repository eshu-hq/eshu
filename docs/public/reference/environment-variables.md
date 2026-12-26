# Environment Variables and Configuration

Use this page to choose the right configuration surface, understand operator tuning rules, and find the runtime contract for environment variables. For the full code-owned catalog of registered variables, defaults, and subsystem tables, see the generated [Environment Variable Reference](env-registry.md) or run `eshu config validate --reference`.

Do not tune from intuition. A queue backlog alone does not prove a worker count should increase, and a timeout alone does not prove the timeout should be longer. Identify the failing stage, phase, label, row count, claim age, and latest failure class from status output, structured logs, traces, or a discovery advisory first.

## Configuration Surfaces

| Need | Use |
| --- | --- |
| Persist local CLI defaults | `eshu config` |
| Browse every registered `ESHU_*` variable by subsystem | [Environment Variable Reference](env-registry.md) |
| Check environment aliases and precedence | [Environment Alias Contract](environment-alias-contract.md) |
| Configure Docker Compose services and ports (Neo4j + Postgres) | [Docker Compose](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md) |
| Install or rebuild host helper binaries from source | [Local Binaries](../run-locally/index.md#local-binaries-unvalidated) |
| Configure Neo4j or inspect graph backend operations | [Graph Backend Operations](graph-backend-operations.md) |
| Configure Postgres sizing, pools, and dead-client bounds | [Postgres Operations](postgres-operations.md) |
| Configure Kubernetes values | [Helm Values](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/helm-values.md) |
| Exclude repository-local files from indexing | [.eshuignore](../use/index-repositories.md#exclude-local-noise) and [Discovery Advisory](https://github.com/eshu-hq/eshu/blob/main/docs/internal/testing/discovery-advisory.md) |
| Verify local stacks, live smokes, and proof gates | [Local Testing](local-testing.md) |

## Local CLI Config (`eshu config`)

`eshu config` reads and writes the local CLI `.env` file at `${ESHU_HOME}/.env` (default `~/.eshu/.env`). It does not compute a fully merged runtime configuration.

```bash
eshu config show
eshu config set ESHU_GRAPH_BACKEND neo4j
eshu config set ESHU_API_KEY local-compose-token
eshu config db neo4j        # sets ESHU_GRAPH_BACKEND, DEFAULT_DATABASE, ESHU_NEO4J_DATABASE
eshu config db nornicdb     # switches the same keys to local embedded NornicDB
eshu config reset           # prompts, then writes an empty .env file
eshu config validate        # validates current ESHU_* env vars (--strict, --reference)
```

`eshu config validate` checks the current environment against `go/internal/envregistry`, reporting invalid values as errors, deprecated names as warnings, and likely typos. Use project-local `.eshuignore` and `.eshu/discovery.json` for repository-specific exclusions before raising worker counts or timeouts. Workspace and recovery commands live in [CLI Reference](cli-reference.md), [Health and Readiness](health-readiness.md), and [Local Data Root Spec](local-data-root-spec.md).

## Tuning Rules

| Rule | Why |
| --- | --- |
| Change the narrowest knob that names the failing stage. | Broad knobs hide root cause and make regressions harder to bisect. |
| Prefer input filtering before increasing graph-write budgets. | Larger batches of wrong or noisy input still produce wrong graph truth. |
| Keep claim windows near worker count for slow backends. | Pre-claiming more work than workers can start causes lease expiry and duplicate work. |
| Increase timeouts only after the statement shape is proven correct. | Longer timeouts can hide missing indexes, bad query routing, or row-shape bugs. |
| Record before/after evidence in the affected reference page, package README, or evidence note. | Performance tuning without provenance becomes folklore. |

## Common Operator Knobs

| Variable | Use |
| --- | --- |
| `ESHU_HOME` | Isolate local state, managed binaries, API keys, and local-authoritative workspaces. |
| `ESHU_COMPONENT_HOME` | Local component registry home; enables read-only component inventory on API/MCP and trusted hosted collector activations when set. |
| `ESHU_GRAPH_BACKEND` | Select `neo4j` (canonical validated backend) or `nornicdb` (unvalidated local-only fallback). |
| `ESHU_QUERY_PROFILE` | Select runtime/query profile (`production`, `local_lightweight`, `local_authoritative`). Not a performance knob. |
| `ESHU_FACT_STORE_DSN`, `ESHU_CONTENT_STORE_DSN`, `ESHU_POSTGRES_DSN` | Configure Postgres-backed fact, queue, content, and query stores. Prefer explicit fact/content DSNs in split-service deployments. |
| `ESHU_NEO4J_URI`, `NEO4J_URI` | Configure the Bolt endpoint for Neo4j or NornicDB (`ESHU_*` wins). Set `ESHU_NEO4J_DATABASE=neo4j` for Neo4j. |
| `ESHU_MCP_TRANSPORT`, `ESHU_MCP_TOOL_SURFACE`, `ESHU_MCP_RESULT_SHAPE`, `ESHU_MCP_RESPONSE_BYTE_BUDGET` | Control MCP transport (`http`/`stdio`), advertised surface (`full`/`router`/`core_router`), wire shape (`dual`/`structured`), and byte budget (`65536` default). See [MCP Reference](mcp-reference.md). |
| `ESHU_AUTH_OIDC_ENABLED`, `ESHU_AUTH_OIDC_CONFIG_FILE`, `ESHU_SCOPED_TOKENS_FILE` | Configure OIDC login and scoped-token registries; malformed configs fail closed. |
| `ESHU_SAML_PROVIDERS_JSON` | Enable SAML SP metadata, login, and ACS routes for active identity-provider config rows; references IdP metadata via env handles. |
| `ESHU_SEMANTIC_PROVIDER_PROFILES_JSON`, `ESHU_SEMANTIC_EXTRACTION_POLICY_JSON` | Declare redacted semantic provider profiles (credential handles only) and allowlist hosted extraction/search embedding by scope, limits, redaction, and retention. See [Search and Retrieval Contract](search-retrieval-contract.md). |
| `ESHU_SEMANTIC_SEARCH_LOCAL_EMBEDDER`, `ESHU_SEMANTIC_SEARCH_PROVIDER_PROFILE_ID` | Select deterministic no-network local vector mode (`hash`/`local_hash`/`auto_hash`) or pin one governed `search_documents` provider profile. |
| `ESHU_HOSTED_COLLECTOR_EGRESS_POLICY_JSON`, `ESHU_HOSTED_EXTENSION_EGRESS_POLICY_JSON` | Gate hosted active-mode collector and component-extension scheduling (`restricted` or `broad`); missing extension policy denies extension claims and deny rules win. |
| `ESHU_GOVERNANCE_AUDIT_EVENT_COUNT`, `ESHU_GOVERNANCE_AUDIT_DENIED_DECISION_COUNT`, `ESHU_GOVERNANCE_AUDIT_UNAVAILABLE_DECISION_COUNT` | Aggregate hosted governance audit decision counters reported without event bodies. |
| `ESHU_PPROF_ADDR` | Enable opt-in `net/http/pprof` on a runtime (bare port binds `127.0.0.1`). |
| `ESHU_DISCOVERY_REPORT`, `ESHU_DISCOVERY_IGNORED_PATH_GLOBS` | Write per-repo discovery advisory JSON and apply operator-controlled ignore overlays. |
| `ESHU_CANONICAL_WRITE_TIMEOUT` | Set canonical graph-write timeout (`300s` Neo4j default, `30s` NornicDB default) after statement shape is proven correct. |
| `ESHU_GRAPH_WRITE_MAX_IN_FLIGHT`, `ESHU_GRAPH_WRITE_CANONICAL_MAX_IN_FLIGHT`, `ESHU_GRAPH_WRITE_SEMANTIC_MAX_IN_FLIGHT` | Bound concurrent graph writes; splitting canonical and semantic pools on the reducer prevents head-of-line blocking. |
| `ESHU_REDUCER_WORKERS`, `ESHU_REDUCER_BATCH_CLAIM_SIZE`, `ESHU_REDUCER_BATCH_PREFETCH_DEPTH` | Tune reducer concurrency, claim batch size, and lookahead depth (`0` disables prefetch). |
| `ESHU_REDUCER_HANDLER_TIMEOUT`, `ESHU_REDUCER_HANDLER_TIMEOUT_OVERRIDES` | Bound per-handler reducer execution (`domain=duration,...`; `0s` disables). |
| `ESHU_REDUCER_ADMISSION_HIGH_WATER_MARK`, `ESHU_REDUCER_ADMISSION_POLL_INTERVAL`, `ESHU_REDUCER_ADMISSION_MAX_WAIT`, `ESHU_REDUCER_ADMISSION_MAX_ATTEMPTS` | Backpressure controls deferring projector reducer-intent enqueues when reducer queue depth exceeds the high-water mark. |
| `ESHU_REPO_DEPENDENCY_PROJECTION_WORKERS`, `ESHU_REPO_DEPENDENCY_PROJECTION_LEASE_TTL`, `ESHU_REPO_DEPENDENCY_PROJECTION_CYCLE_TIMEOUT`, `ESHU_REPO_DEPENDENCY_PROJECTION_LEASE_OWNER` | Dedicated repo-dependency projection lane (`1`, `2`, or `4` workers; lease TTL `5m` must exceed cycle timeout + `ESHU_CANONICAL_WRITE_TIMEOUT` + `30s`, or reducer startup fails). |
| `ESHU_COLLECTOR_INSTANCES_JSON` | Declare claim-capable collector instances for coordinator-owned workflows. |

## Subsystem Contracts

### Runtime, Storage, and Schema Bootstrap

- **Postgres pools and dead clients:** `ESHU_POSTGRES_MAX_OPEN_CONNS` (`30`), `ESHU_POSTGRES_MAX_IDLE_CONNS` (`10`), `ESHU_POSTGRES_CONN_MAX_LIFETIME` (`30m`), `ESHU_POSTGRES_CONN_MAX_IDLE_TIME` (`10m`), `ESHU_POSTGRES_PING_TIMEOUT` (`10s`), and `ESHU_POSTGRES_DEAD_CLIENT_TIMEOUT` (`1m`) govern runtimes opening Postgres through `internal/runtime.OpenPostgres` (API/MCP apply dead-client timeout on their pools; `bootstrap-index` requires at least 2 open connections). See [Postgres Operations](postgres-operations.md).
- **Schema bootstrap lock bounds:** `ESHU_SCHEMA_BOOTSTRAP_OWNERSHIP_WAIT` (`3m`), `ESHU_SCHEMA_LOCK_RETRY_BUDGET` (`3m`), and `ESHU_SCHEMA_LOCK_TIMEOUT` (`5s`) bound schema migration advisory waits and `lock_timeout` retries. Bare `CREATE`/`DROP INDEX CONCURRENTLY` statements are exempt from `lock_timeout`. Keep total wait plus retry budget below the bootstrap Job's `activeDeadlineSeconds`. See [Bootstrap Runtime Services](../deployment/service-runtimes-bootstrap.md).
- **Graph schema marker:** Graph-writing runtimes check the latest Postgres graph-schema marker at startup. Use `ESHU_GRAPH_SCHEMA_ADOPT_ONLY` when adopting an existing schema without DDL, and force reapply only after wiping or replacing a graph (see [Rebuild the Graph from Facts](../operate/graph-rebuild-from-facts.md)).
- **Hosted component trust:** `ESHU_COMPONENT_TRUST_MODE` defaults to `disabled`; `allowlist` or `strict` (with `ESHU_COMPONENT_ALLOW_IDS`, `ESHU_COMPONENT_ALLOW_PUBLISHERS`, `ESHU_COMPONENT_REVOKE_IDS`, `ESHU_COMPONENT_REVOKE_PUBLISHERS`, and `ESHU_COMPONENT_CORE_VERSION`) is required before component activations become claim-capable. API and MCP expose trust booleans and stable config handles only, never raw paths or credentials.
- **Telemetry and Go memory:** Standard OpenTelemetry (`OTEL_EXPORTER_OTLP_*`, `OTEL_TRACES_EXPORTER`, `OTEL_METRICS_EXPORTER`, `OTEL_LOGS_EXPORTER`, `OTEL_SERVICE_NAME`, `OTEL_METRIC_EXPORT_INTERVAL`, `OTEL_RESOURCE_ATTRIBUTES`) and Go runtime (`GOMEMLIMIT`, `GODEBUG`) controls apply across services. See [Telemetry](telemetry/index.md).
- **Terraform provider schemas:** `ESHU_TERRAFORM_SCHEMA_DIR` overrides the packaged Terraform provider schema bundle directory.

### Ingestion, SCIP, and NornicDB Graph-Only Controls

- **Git and GitLab discovery:** `ESHU_GITLAB_HOST` (default `gitlab.com`, bare hostname only) and `ESHU_GITLAB_GROUP` govern self-managed GitLab and `gitlabGroup` discovery (token auth only; `GITHUB_TOKEN` is not accepted as a fallback for `gitlabGroup`). `ESHU_REPO_SELECTION_LIVENESS_WINDOW` (`48h`, min `1h`) bounds selection observation freshness.
- **SCIP supplement indexing:** `SCIP_INDEXER` (`false` default), `SCIP_LANGUAGES` (`python,typescript,javascript,go,rust,java,cpp,c`), and `SCIP_WORKERS` (`4` default; `1` for serial fallback) opt into SCIP indexing when matching `scip-*` binaries exist. Pre-parse identity hashes the indexer binary SHA-256 content digest.
- **Webhook trigger refresh:** `ESHU_WEBHOOK_TRIGGER_CLAIM_LEASE_WINDOW` (`15m`), `ESHU_WEBHOOK_TRIGGER_MAX_CLAIM_ATTEMPTS` (`3`), `ESHU_WEBHOOK_TRIGGER_SWEEP_MAX_YIELDS` (`8`), and `ESHU_WEBHOOK_TRIGGER_SWEEP_YIELD_CHECK_REPOS` (`16`) bound webhook-trigger claiming and scheduled-sweep yielding.
- **Neo4j and NornicDB container controls:** `NEO4J_IMAGE`, `NEO4J_PLATFORM`, `NORNICDB_IMAGE`, `NORNICDB_PLATFORM`, `NORNICDB_PULL_POLICY`, and `NORNICDB_ENABLE_PPROF` control container images and profiling in Compose.

The following table is the supported graph-only search startup policy for the canonical NornicDB lane (curated BM25, vector, or hybrid retrieval uses an explicit search projection rather than indexing every canonical graph node):

| Variable | Default | Read by | Purpose |
| --- | --- | --- | --- |
| `NORNICDB_PERSIST_SEARCH_INDEXES` | `false` in Eshu Compose and Helm | NornicDB container | Keeps disabled BM25/vector search indexes from creating canonical graph restart artifacts. |
| `NORNICDB_SEARCH_BM25_ENABLED` | `false` in Eshu Compose and Helm | NornicDB container | Keeps BM25 indexing off for the canonical graph lane. |
| `NORNICDB_SEARCH_VECTOR_ENABLED` | `false` in Eshu Compose and Helm | NornicDB container | Keeps vector indexing off for the canonical graph lane. |
| `NORNICDB_SEARCH_BM25_WARMING` | `lazy` in Eshu Compose and Helm | NornicDB container | Uses lazy BM25 warming only when an operator deliberately enables BM25 for a search proof. |
| `NORNICDB_SEARCH_VECTOR_WARMING` | `lazy` in Eshu Compose and Helm | NornicDB container | Uses lazy vector warming only when an operator deliberately enables vector search for a search proof. |
| `NORNICDB_EMBEDDING_ENABLED` | `false` in Eshu Compose and Helm | NornicDB container | Keeps embedding workers off during Eshu indexing. |
| `NORNICDB_ASYNC_WRITES_ENABLED`, `NORNICDB_HEIMDALL_ENABLED`, `NORNICDB_QDRANT_GRPC_ENABLED` | `false` in Eshu Compose and Helm | NornicDB container | Keeps optional backend behavior off for the Eshu graph path. |

### Workflow Coordinator and Extracted Collector Satellites

All hosted collectors run as extracted satellites driven by `ESHU_COLLECTOR_INSTANCES_JSON` and the workflow coordinator (`ESHU_WORKFLOW_COORDINATOR_*`). Active mode requires `ESHU_WORKFLOW_COORDINATOR_DEPLOYMENT_MODE=active`, `ESHU_WORKFLOW_COORDINATOR_CLAIMS_ENABLED=true`, and at least one enabled claim-capable instance. Terminal `workflow_work_items` rows expire after `ESHU_WORKFLOW_COORDINATOR_WORK_ITEM_RETENTION_AGE` (`720h` default; `0` disables; see [Workflow Work Item Retention](telemetry/generation-retention-search-index.md#workflow-work-item-retention)). Satellite-side process variables are not in-tree `envregistry` entries, so `eshu config validate` does not cover them; each satellite resolves credentials and redaction through its activation config (`*_env` references, never committed literals).

| Satellite | Repository | Key target and operational contract |
| --- | --- | --- |
| Terraform state | `eshu-hq/eshu-collector-terraform-state` | Under an unknown provider schema, all scalars fail closed except `arn`, `id`, and `self_link` (required for drift correlation joins); emits `provider_schema_not_covered` warnings until `ESHU_TERRAFORM_SCHEMA_DIR` covers the provider. |
| AWS, GCP, Azure cloud | `eshu-collector-aws-cloud`, `eshu-collector-gcp-cloud`, `eshu-collector-azure-cloud` | Claim-driven cloud metadata collection via activation config. Azure is POC-retired (`resource_graph` lane only; core retains fact kinds and read surfaces as contract). |
| Vault live | `eshu-hq/eshu-collector-vault-live` | Claim-only metadata endpoints via `token_env`; never reads KV `/data` paths or secret values. |
| OCI registry | `eshu-hq/eshu-collector-oci-registry` | Supports JFrog, ECR, Docker Hub, GHCR, Harbor, GAR, ACR. Per-target `tls_ca_cert_path` pins private CAs (`tls_mode=custom_ca`); `tls_insecure_skip_verify` is local/test-only and rejected when combined with `tls_ca_cert_path`. |
| Package registry | `eshu-hq/eshu-collector-package-registry` | Explicit `targets` or `derive_from_owned_packages` (npm, default limit `100`, max `5000`, 1 version default per package identity, rotating hash slots). |
| SBOM attestation | `eshu-hq/eshu-collector-sbom-attestation` | Supports `source_type=configured_source` (HTTP(S)) and `oci_referrer` (CycloneDX, SPDX, in-toto; ECR uses AWS `GetAuthorizationToken` via default chain). Reducer `reducer_sbom_attestation_attachment` owns attachment vs. signature verification status. |
| Security alerts | `eshu-hq/eshu-collector-security-alerts` | GitHub Dependabot alerts in `scope: "repository"` or `scope: "org"` (bounded per-repo fanout on org truncation), with exclusive `auth_mode: "token_env"` or `"github_app"`; HTTPS required on `api_base_url`. |
| CI/CD run | `eshu-hq/eshu-collector-cicd-run` | Hosted via `eshu-collector-component-extension`. GitHub Actions supports `auth_mode` (`token_env`, `host_minted`, `github_app`), `max_jobs`/`max_artifacts` (`1..500`), `max_runs` (`0..100`, default `10`; emits `ci.warning` with `runs_truncated` when cut short). GitLab CI uses `token_env`. Actions webhook intake verifies HMAC into the durable inbox (202 duplicate, 409 conflicting delivery ID). |
| PagerDuty | `eshu-hq/eshu-collector-pagerduty` | Claim-only incident/change and optional `config_validation_enabled` routing facts; HTTPS required on `api_base_url`. Follows offset pagination bounded by `pagination_max_pages` (`10`) and `pagination_max_records` (`1000`, max `5000`), emitting `incident_routing.coverage_warning` (`reason=truncated`) when cut short. |
| Jira | `eshu-hq/eshu-collector-jira` | Claim-only Jira Cloud (`provider: "jira_cloud"`, `token_env`, optional `email_env`, `jql` or preferred `jql_env`, `metadata_limit`); emits `work_item.*` facts only. |
| Grafana, Prometheus/Mimir, Loki, Tempo | `eshu-collector-grafana`, `eshu-collector-prometheus-mimir`, `eshu-collector-loki`, `eshu-collector-tempo` | Grafana and Prometheus/Mimir now collect from their extracted satellites (`eshu-hq/eshu-collector-grafana`, `eshu-hq/eshu-collector-prometheus-mimir`), alongside Loki and Tempo. API console trend charts reuse the enabled `prometheus_mimir` target (must scrape Eshu's own `/metrics`; see [Status and Admin API](http-api/status-admin.md#historical-metrics)). Loki `series_lookback` defaults to `24h` independently of `stale_after` and excludes older series silently. |
| Vulnerability intelligence | `eshu-hq/eshu-collector-vulnerability-intelligence` | CISA KEV, FIRST EPSS, OSV, NVD. `derive_from_owned_packages` derives bounded OSV targets (`cargo`, `composer`, `go`, `hex`, `maven` incl. Gradle/sbt, `npm`, `nuget`, `pub`, `pypi`, `rubygems`, `swift`; installed-evidence adds `alma`, `alpine` per-release `Alpine:vX.Y`, `debian`, `rocky`, `ubuntu`; optional `max_staleness` and `slot_progress`). `derive_from_findings` packs CVE IDs for FIRST EPSS across 64 hash buckets (`<=100` IDs / `2000` chars per page). Targets support `fallback_urls` and `source_cache` (`refresh` or fail-closed `offline`). |
| Confluence | `eshu-hq/eshu-collector-confluence` | Space/page-tree sync requiring exactly one of space ID, space IDs list, or root page ID; max total pages defaults to `5000` (with defensive 200-fetch stop and `source_metadata.coverage_warning=truncated`). |
| Webhook intake | `eshu-hq/eshu-webhook` | Admitted via core `eshu-webhook-intake` (`ESHU_WEBHOOK_INTAKE_TOKEN` shared bearer; `ESHU_WEBHOOK_SATELLITE_HTTP_PORT`). Verifies GitHub, GitLab, Bitbucket, PagerDuty, Jira, AWS EventBridge, and GCP CAI (token or Pub/Sub OIDC) signatures/tokens; enqueues freshness triggers only. |

### Compose, Remote E2E, and Live-Smoke Variables

Local Compose port overrides, Postgres/Neo4j container sizing, MCP helper sync (`scripts/sync_local_compose_mcp.sh`), remote E2E verifier bounds, and maintainer-only live-smoke inputs are test and local-harness surfaces rather than production tuning knobs. See [Docker Compose](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md), [Local Testing](local-testing.md), and [Collector Live Smokes](https://github.com/eshu-hq/eshu/blob/main/docs/internal/testing/collector-live-smokes.md).

## Secrets

Treat these variables as credentials or secret material:

- `ESHU_API_KEY`, `ESHU_API_KEY_<PROFILE>`, `ESHU_MCP_TOKEN`, `ESHU_WEBHOOK_INTAKE_TOKEN`
- `ESHU_GIT_TOKEN`, `GITHUB_TOKEN`, `ESHU_GITHUB_APP_PRIVATE_KEY`, `GITHUB_APP_PRIVATE_KEY`
- `ESHU_NEO4J_PASSWORD`, `NEO4J_PASSWORD`, `ESHU_POSTGRES_PASSWORD`
- SAML IdP metadata env handles referenced by `ESHU_SAML_PROVIDERS_JSON`
- `ESHU_CONFLUENCE_API_TOKEN`, `ESHU_CONFLUENCE_BEARER_TOKEN`
- Collector `token_env` / `*_env` handles, webhook secrets, and live-smoke registry passwords or bearer tokens

Prefer Kubernetes Secrets, local credential stores, or short-lived maintainer shell exports. Do not commit secret values.

## Deprecated or Unsupported

These names may appear in older docs, scripts, or historical configs. They are not supported tuning surfaces for the current Go runtime:

- `ESHU_REPO_FILE_PARSE_MULTIPROCESS`
- `ESHU_MULTIPROCESS_START_METHOD`
- `ESHU_WORKER_MAX_TASKS`
- `ESHU_INDEX_QUEUE_DEPTH`
- `ESHU_WATCH_DEBOUNCE_SECONDS`
- `ESHU_COMMIT_WORKERS`
- `ESHU_MAX_CALLS_PER_FILE`

If one of these looks necessary, identify which current Go stage owns the behavior before adding a replacement knob.

## Legacy Unregistered Go Environment Variables

Active Go runtime and collector variables pending registration in `go/internal/envregistry/` remain documented in three focused legacy tables:

- [Ingestion, Queue, and Projection Legacy Variables](environment-ingestion-queues.md)
- [Runtime and Storage Legacy Variables](environment-runtime-storage.md)
- [Collector Legacy Variables](environment-collectors.md)

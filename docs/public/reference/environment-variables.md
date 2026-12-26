# Environment Variables

This is the route map for Eshu environment variables. Use it to find the
runtime that reads a value, the default Eshu uses when it is unset, and the
evidence that justifies changing it.

Do not tune from vibes. A queue backlog alone does not prove a worker count
should go up. A timeout alone does not prove the timeout should be longer.
First identify the stage, phase, label, row count, claim age, and latest failure
class from status output, structured logs, traces, or a discovery advisory.

## Start Here

| Need | Read |
| --- | --- |
| API, MCP, local service, auth, Postgres, Bolt, OTEL, pprof, memory, and installer variables | [Runtime And Storage Environment](environment-runtime-storage.md) |
| Repository discovery, parsing, projector, reducer, queue, graph-write, and NornicDB tuning variables | [Ingestion And Queue Environment](environment-ingestion-queues.md) |
| Workflow coordinator, Terraform-state, AWS, Vault live, OCI, package-registry, SBOM-attestation, security-alert, vulnerability-intelligence, Confluence, and webhook variables | [Collector Environment](environment-collectors.md) |
| Docker Compose ports, remote E2E, verifier, live-smoke, and proof-run variables | [Compose And Test Environment](environment-compose-tests.md) |
| NornicDB write-shape tuning decisions and evidence requirements | [NornicDB Tuning](https://github.com/eshu-hq/eshu/blob/main/docs/internal/nornicdb/nornicdb-tuning.md) |
| Compose service purpose and when to use each Compose file | [Docker Compose](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md) |
| Local validation commands and gates | [Local Testing](local-testing.md) |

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
| `ESHU_GRAPH_BACKEND` | Select `nornicdb` or explicit `neo4j`. |
| `ESHU_QUERY_PROFILE` | Select runtime/query profile. Do not use it as a performance knob. |
| `ESHU_FACT_STORE_DSN`, `ESHU_CONTENT_STORE_DSN`, `ESHU_POSTGRES_DSN` | Configure Postgres-backed fact, queue, content, and query stores. |
| `ESHU_NEO4J_URI`, `NEO4J_URI` | Configure the Bolt endpoint for NornicDB or Neo4j. |
| `ESHU_SEMANTIC_PROVIDER_PROFILES_JSON` | Declare redacted semantic provider profiles using credential handles only; no provider keys. Search profiles include `source_classes:["search_documents"]`, model id, endpoint profile id, and `embedding_dimensions`. |
| `ESHU_SEMANTIC_EXTRACTION_POLICY_JSON` | Allowlist hosted semantic extraction and search embedding by provider profile, source class, source scope, limits, redaction posture, and retention posture. |
| `ESHU_SEMANTIC_SEARCH_LOCAL_EMBEDDER` | Force deterministic no-network local vector builds on the reducer and semantic/hybrid retrieval for API/MCP search with `hash` or `local_hash`; `auto_hash` selects one governed `search_documents` provider profile when configured and otherwise falls back to local hash; unset allows provider-only auto-selection. |
| `ESHU_SEMANTIC_SEARCH_PROVIDER_PROFILE_ID` | Select one governed `search_documents` provider profile when more than one eligible semantic-search profile is configured. |
| `ESHU_SAML_PROVIDERS_JSON` | Enable SAML service-provider metadata, login, and ACS routes for configured providers whose `provider_config_id` already exists as an active identity-provider config row. Entries reference IdP metadata through env handles and map normalized group claims to tenant/workspace auth grants. |
| `ESHU_HOSTED_COLLECTOR_EGRESS_POLICY_JSON` | Gate hosted active-mode collector scheduling before claimable work is planned. |
| `ESHU_HOSTED_EXTENSION_EGRESS_POLICY_JSON` | Gate hosted component-extension scheduling before claimable work is planned. |
| `ESHU_GOVERNANCE_AUDIT_EVENT_COUNT` | Report the aggregate hosted governance audit event count without event bodies. |
| `ESHU_GOVERNANCE_AUDIT_DENIED_DECISION_COUNT` | Report the aggregate denied hosted governance audit decision count. |
| `ESHU_GOVERNANCE_AUDIT_UNAVAILABLE_DECISION_COUNT` | Report the aggregate hosted governance audit decisions blocked by unavailable policy or sinks. |
| `ESHU_PPROF_ADDR` | Enable opt-in pprof on a specific runtime for profiling. |
| `ESHU_DISCOVERY_REPORT` | Write discovery advisory JSON before changing ignored paths or size caps. |
| `ESHU_DISCOVERY_IGNORED_PATH_GLOBS` | Apply an operator-controlled generated/vendor/archive ignore overlay. |
| `ESHU_CANONICAL_WRITE_TIMEOUT` | Set the canonical graph-write timeout after statement shape is proven correct. |
| `ESHU_GRAPH_WRITE_MAX_IN_FLIGHT` | Bound concurrent reducer/projector graph writes so a slow backend slows intake instead of dead-lettering recoverable work; non-positive disables the bound (passthrough). On the reducer this is the fallback ceiling for both `ESHU_GRAPH_WRITE_CANONICAL_MAX_IN_FLIGHT` and `ESHU_GRAPH_WRITE_SEMANTIC_MAX_IN_FLIGHT` when either is unset; it remains the projector's only graph-write knob. |
| `ESHU_GRAPH_WRITE_CANONICAL_MAX_IN_FLIGHT` | Bound concurrent reducer canonical/handler-edge/shared-projection/secrets-IAM/orphan-sweep/materializer graph writes independently of the semantic pool (issue #4448); unset falls back to `ESHU_GRAPH_WRITE_MAX_IN_FLIGHT`. |
| `ESHU_GRAPH_WRITE_SEMANTIC_MAX_IN_FLIGHT` | Bound concurrent reducer semantic-entity graph writes independently of the canonical pool (issue #4448); unset falls back to `ESHU_GRAPH_WRITE_MAX_IN_FLIGHT`. Splitting the pool prevents a slow write on one class from starving the other (head-of-line blocking). |
| `ESHU_REDUCER_WORKERS` | Tune reducer worker count after queue and graph-write evidence. |
| `ESHU_REDUCER_BATCH_CLAIM_SIZE` | Keep reducer claim batch size near worker count on slower graph backends. |
| `ESHU_REDUCER_BATCH_PREFETCH_DEPTH` | Set the reducer batch lookahead buffer depth (default worker count, capped by claim size). Explicit `0` disables prefetch and keeps idle-only claiming. |
| `ESHU_REPO_DEPENDENCY_PROJECTION_WORKERS` | Set the dedicated repo-dependency projection lane to `1`, `2`, or `4` workers. The backend-aware default is the remotely proven `4` on NornicDB and the unscaled `1` on Neo4j; unsupported values fall back to that backend default. Stable source-repository acceptance-unit sharding keeps the same repository serialized and allows unrelated repositories to run concurrently. |
| `ESHU_REPO_DEPENDENCY_PROJECTION_LEASE_TTL` | Set the repo-dependency shard lease; default `5m`. It must exceed `ESHU_REPO_DEPENDENCY_PROJECTION_CYCLE_TIMEOUT + ESHU_CANONICAL_WRITE_TIMEOUT + 30s`, or reducer startup fails. An error, cycle deadline, or ambiguous commit leaves the shard quarantined until this lease expires; a process shutdown that interrupts a cycle before its acceptance-unit transaction opened releases the lease at once, and one that lands after that point keeps the quarantine. |
| `ESHU_REPO_DEPENDENCY_PROJECTION_CYCLE_TIMEOUT` | Bound the complete repository acceptance cycle, including the Postgres repository lock, lease validation, graph retract/write, intent completion, and Postgres commit; default `45s`. |
| `ESHU_REPO_DEPENDENCY_PROJECTION_LEASE_OWNER` | Set the lease-owner prefix. The reducer always appends hostname, PID, and a boot-unique nonce; the supplied value is never the complete owner identity. |
| `ESHU_COLLECTOR_INSTANCES_JSON` | Declare claim-capable collector instances for coordinator-owned workflows. |

## Secrets

Treat these variables as credentials or secret material:

- `ESHU_API_KEY`
- `ESHU_API_KEY_<PROFILE>`
- `ESHU_GIT_TOKEN`
- `GITHUB_TOKEN`
- `ESHU_GITHUB_APP_PRIVATE_KEY`
- `GITHUB_APP_PRIVATE_KEY`
- `ESHU_NEO4J_PASSWORD`
- `NEO4J_PASSWORD`
- `ESHU_POSTGRES_PASSWORD`
- SAML IdP metadata env handles referenced by `ESHU_SAML_PROVIDERS_JSON`
- `ESHU_CONFLUENCE_API_TOKEN`
- `ESHU_CONFLUENCE_BEARER_TOKEN`
- webhook secrets and live-smoke registry passwords or bearer tokens

Prefer Kubernetes Secrets, local credential stores, or short-lived maintainer
shell exports. Do not commit secret values.

## Deprecated Or Unsupported

These names may appear in older docs, scripts, or historical configs. They are
not supported tuning surfaces for the current Go runtime:

- `ESHU_REPO_FILE_PARSE_MULTIPROCESS`
- `ESHU_MULTIPROCESS_START_METHOD`
- `ESHU_WORKER_MAX_TASKS`
- `ESHU_INDEX_QUEUE_DEPTH`
- `ESHU_WATCH_DEBOUNCE_SECONDS`
- `ESHU_COMMIT_WORKERS`
- `ESHU_MAX_CALLS_PER_FILE`

If one of these looks necessary, stop and identify which current Go stage owns
the behavior before adding a replacement knob.

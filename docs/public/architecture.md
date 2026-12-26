<!-- docs-catalog
title: Understand Eshu's system architecture
description: Explains Eshu's runtime boundaries, durable write path, bounded read path, and graph backend seam.
type: concept
audience: practitioner, operator, contributor
entrypoint: true
landing: false
-->

# Understand Eshu's system architecture

Eshu is a self-hosted context graph. It turns source, infrastructure,
deployment, supply-chain, cloud, and runtime observations into a linked graph
where every relationship keeps its evidence. This page explains which runtime
owns each stage, what runs where, and where correctness boundaries sit.

![Eshu architecture: your systems feed intake services, eshu-workflow, and 20 read-only collectors (19 optional + 1 experimental). They emit facts into Postgres. The ingester's embedded projector writes source-local canonical nodes and the reducer links cross-source evidence into the Neo4j context graph. eshu-api reads Postgres and Neo4j directly and serves the Console UI, eshu-mcp, and eshu-cli. eshu-deploy runs the stack with Docker Compose or Helm.](assets/eshu-architecture.svg)

Start with [How It Works](concepts/how-it-works.md) for the shorter concept path.
Use [Flow Atlas](concepts/flows/index.md) for every end-to-end diagram,
[Deploy Eshu](deployment/index.md) for deployment topologies and service
ownership, and [Decisions](decisions/index.md) for architecture decision records.

## Follow the facts-first model

Eshu moves observations through four boundaries:

1. Intake runtimes observe bounded source scopes and commit versioned facts.
2. Durable queues make projection and reduction work claimable, retryable, and
   recoverable.
3. Behind the shared Cypher seam, the ingester's embedded projector (or
   standalone `eshu-projector`) writes source-local canonical graph nodes, and
   the resolution engine (`eshu-reducer`) materializes cross-source
   correlations, shared edges, replay, repair, and read models.
4. `eshu-api` returns bounded, truth-labeled reads straight from Postgres and
   Neo4j. The MCP server, Console, and CLI are front ends over that one read
   path.

Hosted collectors and webhooks record source truth in Postgres only and do not
write canonical graph state directly. Within the core write path, the
ingester's embedded projector (or standalone `eshu-projector`) writes
source-local canonical nodes behind the shared Cypher seam, while the
resolution engine (`eshu-reducer`) owns cross-source correlations, shared
edges, replay, and repair so recovery follows the same contract as the initial
projection.

## See the runtime boundaries

```mermaid
flowchart LR
  Sources["Repositories, registries, cloud, and webhooks"]
  Ingester["Ingester + embedded projector\n(or standalone eshu-projector)"]
  Collectors["Webhooks & hosted collectors"]
  Pg[("Postgres\nfacts, queues, status, content")]
  Reducer["Resolution engine\neshu-reducer"]
  Graph[("Neo4j graph")]
  Core["Core lifecycle daemon\neshu-core-api"]
  API["HTTP API\neshu-api"]
  MCP["MCP server\neshu-mcp-server"]
  CLI["CLI"]

  Sources -->|"Git repositories"| Ingester
  Sources -->|"cloud, registries, webhooks"| Collectors
  Ingester -->|"facts, content, and work"| Pg
  Ingester -->|"source-local nodes"| Graph
  Collectors -->|"versioned facts"| Pg
  Pg -->|"claimable work"| Reducer
  Reducer -->|"cross-source edges & repair"| Graph
  Reducer -->|"read models"| Pg
  Core -->|"bootstrap, OIDC refresh, probes"| Pg
  API --> Graph
  API --> Pg
  MCP -->|"tool calls over HTTP"| API
  CLI -->|"normal reads"| API
```

The main ownership rules are:

- Hosted collectors and webhooks own source observation and immutable fact
  generations in Postgres only; they never write canonical graph state
  directly.
- Postgres owns facts, queues, claims, status, content, and read models.
- The ingester's embedded projector (or standalone `eshu-projector`) writes
  source-local canonical graph nodes behind the shared Cypher seam and enqueues
  reducer intents.
- The resolution engine (`eshu-reducer`) owns cross-source correlations, shared
  edges, retry, replay, and repair.
- Headless `eshu-core-api` (built from this repository) opens bounded Postgres
  for admin bootstrap seeding, OIDC session refresh, health/metrics probes, and
  optional internal commit-claim intake; it serves no HTTP query routes.
- The standalone HTTP API satellite (`eshu-api`) owns all HTTP query,
  authentication, Ask Eshu, and canonical OpenAPI routes, reading canonical
  graph and relational state directly from Neo4j and Postgres.
- The MCP server (`eshu-mcp-server`, from the `eshu-mcp` repository) serves
  the read-only MCP tool catalog (219 tools in the verified core catalog; the
  shipped standalone `eshu-mcp` `v0.3.0` (`ghcr.io/eshu-hq/eshu-mcp:0.3.0`,
  used by both Helm and the default `eshu-deploy` Compose stack
  `compose/docker-compose.yaml`) expands to 228 tools — 224 under its opt-in
  `production` query profile — over Streamable HTTP (`POST /mcp`) with a
  3-tool router that adds `batch_call_tools`, while the embedded `eshu-mcp`
  `0.2.18` in `eshu/Dockerfile` used by source-build
  `compose/docker-compose.neo4j.yml` ships 180 tools with the 2-tool router
  over HTTP+SSE (`GET /sse` + `POST /mcp/message`)) and
  turns each tool call into an HTTP request to `eshu-api`. It holds no
  database connection of its own.
- Normal CLI read commands call `eshu-api`. Local launcher and admin commands
  may own embedded services or Compose-backed stores.

For local development, run the Docker Compose stack with Neo4j
(`compose/docker-compose.yaml` for pre-built images, or
`compose/docker-compose.neo4j.yml` to build from a local `eshu` checkout). The
single-process embedded NornicDB supervisor (`eshu graph start` /
workspace-local `eshu mcp start`) still exists in code but is not currently
validated until NornicDB or another embedded graph backend is qualified.

## See what runs where

Several runtimes still ship inside the core `ghcr.io/eshu-hq/eshu` image while
their satellite repositories are extracted. The table maps each runtime to the
image it runs from, the repository that owns its source, and its deployment
names in [eshu-deploy](https://github.com/eshu-hq/eshu-deploy).

| Runtime | Binary | Image | Source repository | Helm values key | Compose service |
| --- | --- | --- | --- | --- | --- |
| HTTP API | `eshu-api` | `ghcr.io/eshu-hq/eshu-api` on Helm and default Compose (`compose/docker-compose.yaml`); built from `eshu/Dockerfile` on source-build `compose/docker-compose.neo4j.yml` | `eshu-api` | `extractedApi` | `eshu` |
| Headless core lifecycle (admin bootstrap, sign-in session refresh, probes) | `eshu-core-api` | core image | `eshu` | `api` (`headless: true`) | `core-api` |
| MCP server | `eshu-mcp-server` | `ghcr.io/eshu-hq/eshu-mcp:0.3.0` on Helm and default Compose (`compose/docker-compose.yaml`); `eshu/Dockerfile` copies `0.2.18` for source-build `compose/docker-compose.neo4j.yml` | `eshu-mcp` | `mcpServer` | `mcp-server` |
| Git intake and parsing | `eshu-ingester` | core image | `eshu` (the `eshu-ingester` repository is an early skeleton) | `ingester` | `ingester` |
| Projector | `eshu-projector` | core image | `eshu` | see [Service Runtimes](deployment/service-runtimes.md) | `projector` |
| Reducer (resolution engine) | `eshu-reducer` | core image | `eshu` | `resolutionEngine` | `resolution-engine` |
| Workflow coordinator | `eshu-workflow` | `ghcr.io/eshu-hq/eshu-workflow` (standalone service; in-tree coordinator removed from core) | `eshu-workflow` | `workflowCoordinator` | `workflow-coordinator` |
| Schema bootstrap | `eshu-bootstrap-data-plane` | core image | `eshu` | `schemaBootstrap` | `db-migrate` |
| Webhook receiver | `eshu-webhook` | `ghcr.io/eshu-hq/eshu-webhook` | `eshu-webhook` | `webhookSatellite` | `webhook-satellite` |
| Optional collectors | `eshu-collector-*` | per-collector images or the core image | `eshu-collector-*` | one key per collector, off by default | not in the default stack |

For the CLI, standalone [eshu-cli](https://github.com/eshu-hq/eshu-cli)
(`v0.2.3+`) ships full user CLI parity: API queries, `eshu mcp setup`,
`eshu mcp tools`, `eshu demo`, `eshu demo-benchmark`, `eshu docs verify`
(backed by core's versioned `specs/docs-truth-surface.v1.json`, with
`--persist` staying core-internal), `eshu vuln-scan` (`provider-parity`,
configured-service `repo`, and automatic local-runtime `repo` startup over
core's redacted `local-host/v1` subprocess protocol), plus `scan`, `first-run`,
`first-run-benchmark`, `hosted-setup`, `hosted-onboard`, `assistant`,
`investigation`, `evidence`, `evidence-packet-dogfood`, and
`competitive-parity`. The core `eshu` binary owns admin, graph, index,
`mcp start`, watch, and component commands; only the 4 core-retained stubs
(`admin`, `graph`, `watch`, `w`) in `eshu-cli` point back to core `eshu`.

The API has one data-plane mutation: the all-scopes vulnerability-suppression
policy endpoint. It commits an immutable fact generation and projector intent
in one Postgres transaction; it does not write canonical graph truth directly.

## Trace the durable write path

```mermaid
sequenceDiagram
  participant Source as Source system
  participant Intake as Intake runtime
  participant Pg as Postgres
  participant Reducer as Resolution engine
  participant Graph as Graph backend

  Source->>Intake: observe bounded scope
  Intake->>Pg: commit facts and enqueue work
  Reducer->>Pg: claim work and load facts
  Reducer->>Graph: write canonical graph state
  Reducer->>Pg: write read models
  Reducer->>Pg: ack, retry, or dead-letter work
```

Facts, queues, claims, status rows, and graph-write telemetry make this path
diagnosable and replayable. For Git repositories, the ingester's embedded
projector (or standalone `eshu-projector`) claims projector work from Postgres
to write source-local canonical nodes behind the shared Cypher seam before
enqueueing reducer intents; hosted collectors and webhooks write Postgres facts
only. A failed cross-source graph write stays a resolution concern rather than
splitting truth ownership into collectors.

## Trace the bounded read path

```mermaid
flowchart LR
  User["User or automation"] --> API["HTTP API (eshu-api)"]
  Client["MCP client"] --> MCP["MCP server"]
  CLI["CLI"] --> API
  MCP -->|"HTTP"| API
  API --> Query["Query handlers"]
  Query --> Graph[("Canonical graph")]
  Query --> Pg[("Content, status, and read models")]
  Query --> Response["Bounded, truth-labeled response"]
```

Because every surface reaches the same query handlers, an MCP tool and the
matching HTTP route return the same truth label and the same data.

List-style reads set scope, limit, timeout, and deterministic ordering before
execution. When the active profile cannot answer accurately, the surface
returns `unsupported_capability` or an explicit truth label instead of silently
downgrading the answer.

## See how the repositories fit together

Eshu ships from 33 repositories: 30 that make up the product and three
tooling and experimental ones. This core holds the parsers, fact store,
projector, reducer, headless `eshu-core-api`, the Console source
(`apps/console`), and docs. `eshu-api` owns the HTTP query, auth, Ask
Eshu, and canonical OpenAPI surface.

```mermaid
flowchart TB
  subgraph Core["Core"]
    eshu["eshu: parsers, facts, reducer, projector, eshu-core-api, docs"]
  end
  subgraph Satellites["Required satellites"]
    api["eshu-api"]
    mcp["eshu-mcp"]
    cli["eshu-cli"]
    sdk["eshu-sdk"]
    deploy["eshu-deploy"]
  end
  subgraph Platform["Platform services"]
    ingester["eshu-ingester (skeleton)"]
    webhook["eshu-webhook"]
    workflow["eshu-workflow"]
    scanner["eshu-scanner-worker"]
    exthost["eshu-extension-host"]
  end
  subgraph Collectors["Optional collectors (19)"]
    subgraph CloudInfra["Cloud and infrastructure"]
      aws["aws-cloud"]
      azure["azure-cloud"]
      gcp["gcp-cloud"]
      k8s["kubernetes-live"]
      tfstate["terraform-state"]
      vault["vault-live"]
    end
    subgraph CodeSec["Code, CI, and supply-chain security"]
      cicd["cicd-run"]
      oci["oci-registry"]
      pkg["package-registry"]
      sbom["sbom-attestation"]
      vuln["vulnerability-intelligence"]
      alerts["security-alerts"]
    end
    subgraph ObsOps["Observability, operations, and knowledge"]
      grafana["grafana"]
      prom["prometheus-mimir"]
      loki["loki"]
      tempo["tempo"]
      pagerduty["pagerduty"]
      jira["jira"]
      confluence["confluence"]
    end
  end
  subgraph Tooling["Tooling and experimental"]
    agentkit["eshu-agent-kit"]
    automations["eshu-automations"]
    cloudflare["eshu-collector-cloudflare"]
  end
  Collectors -->|"facts"| eshu
  Platform -->|"facts and work"| eshu
  api -->|"reads Postgres and Neo4j"| eshu
  mcp -->|"HTTP"| api
  cli -->|"HTTP"| api
  sdk -.->|"shared contracts"| Collectors
  deploy -.->|"Helm and Compose"| eshu
  automations -.->|"REST and MCP"| api
```

Collector boxes drop the `eshu-collector-` prefix. Collectors observe one
outside system each and emit facts; none of them writes the graph. The
repository map in the project root, `REPOSITORIES.md`, gives one line per
repository, and [Collector and reducer readiness](reference/collector-reducer-readiness.md)
says which collector families are ready to enable.

## Keep backend differences behind the seam

Query handlers depend on capability ports rather than database drivers.
`GraphQuery` serves read-only traversal, `ContentStore` serves relational reads,
and graph writes use the backend-neutral Cypher storage layer.

**Neo4j** is the only validated graph backend for both deployments and local
Docker Compose development (`compose/docker-compose.yaml` and
`compose/docker-compose.neo4j.yml`), and the one correctness proofs and
performance budgets run against. **NornicDB** (embedded via `eshu graph start`)
is not currently validated and is not supported for deployment; use Docker
Compose with Neo4j for local development until NornicDB or another embedded
graph backend is qualified.

`ESHU_GRAPH_BACKEND` selects the active adapter (`neo4j` or `nornicdb`; an empty
value falls back to the local default, and an invalid value fails startup).
Backend-specific DDL, runtime settings, retry classification, and adapter
differences stay inside narrow storage seams so query handlers and reducer
domains never branch on graph brand.

The same contracts run locally and in deployed Kubernetes services. A profile
that lacks graph-authoritative data refuses graph-authoritative questions
instead of returning a lower-authority answer without saying so.

## Prove accuracy, then performance, then concurrency

For runtime work the order is fixed, and a later step does not excuse a failure
in an earlier one.

1. **Accuracy:** persisted facts, graph truth, API/MCP/CLI truth, and fixture
   intent agree.
2. **Performance:** the correct path has a before/after or no-regression
   measurement on the same input shape.
3. **Concurrency:** idempotency, retry boundaries, claim ordering, transaction
   scope, conflict keys, and dead-letter behavior hold under the intended
   worker counts.

## Service workflows and operator checkpoints

Long-running platform services (API, MCP server, ingester, workflow
coordinator, webhook listener, resolution engine, and enabled hosted collectors)
and one-shot helpers (`bootstrap-data-plane`, `bootstrap-index`) reuse the same
binaries across Compose, Helm, and local CLI while differing in command,
environment, process shape, volumes, ports, and health checks.

| Stage | Owner | Operator checks |
| --- | --- | --- |
| Continuous ingestion | Ingester collects repositories, commits facts, and runs source-local projection. | Ingester `/admin/status`, fact commits, projector queue depth/oldest age, graph-write logs. |
| Reducer and shared projection | Resolution engine claims durable reducer work, admits cross-domain truth, writes shared graph/read-model state, and repairs phase publication. | Reducer `/admin/status`, reducer backlog, shared projection backlog, failure-class logs, dead letters. |
| Query reads | API reads canonical graph, content, status, and read models; MCP serves tool transport and delegates to the same query contracts. | API status, graph/content availability, reducer backlog, request scope, pagination/truncation fields. |
| Bootstrap and recovery | Bootstrap-index seeds empty or recovered environments through the facts-first data plane; replay targets durable queue rows. | Bootstrap logs, queue state, replay selectors, retry/dead-letter rows. |
| Collector workflow control | Workflow coordinator creates/reaps claims; hosted collectors emit external-source facts; webhooks create freshness triggers. | Coordinator claims, collector facts, webhook trigger rows, claim heartbeat/reap status. |

In the steady-state ingester path, the resolution engine does not own the
source-local projector queue; it owns reducer domains, semantic
materialization, shared projection, retries, replay, and repair after
source-local projection publishes durable work.

### Query diagnosis and troubleshooting by stage

Do not diagnose missing graph truth from pod health alone: a healthy pod can
still have pending, retrying, or dead-lettered durable work. When reads look
wrong, check in order: (1) query scope selector (repository, service, workload,
environment, account, or route-specific selector), (2) source-local projection
completion for the source generation, (3) reducer and shared-projection backlog
for the domain, (4) graph backend or Postgres read-model rows, and (5) API/MCP
response `count`, `limit`, `truncated`, and cursor fields.

| Symptom | Start here | Then check |
| --- | --- | --- |
| No new repository data | ingester `/admin/status` and ingester logs | repository selection, sync errors, parse failures |
| Facts written but graph state missing | projector queue metrics and ingester graph-write logs | source-local projection claims, graph backend writes, content writes |
| Shared infra or deployment traces missing | reducer shared projection backlog and logs | relationship evidence facts, reducer normalization, canonical edge writes |
| API answers stale or incomplete | API status plus reducer backlog | graph backend/content-store state, repository coverage/status |
| Replay did not recover work | recovery metrics and status | dead-letter rows, failure class, replay selector |

Maintainer implementation details live in `go/cmd/ingester/README.md`,
`go/internal/reducer/README.md`, `go/internal/workflow/README.md`, and
`go/internal/query/README.md`.

## Go deeper by contract

| Concern | Authoritative page |
| --- | --- |
| End-to-end diagrams and flows | [Flow Atlas](concepts/flows/index.md) |
| Deployment topologies and runtimes | [Deploy Eshu](deployment/index.md) and [Service Runtimes](deployment/service-runtimes.md) |
| Sizing, backup, and recovery | [Health Checks and Sizing](operate/health-checks.md#default-footprint-and-sizing) and [Rebuild the graph from facts](operate/graph-rebuild-from-facts.md) |
| Service workflows and operator checkpoints | [Service workflows and operator checkpoints](#service-workflows-and-operator-checkpoints) |
| Status, readiness, and failure surfaces | [Runtime admin API](reference/health-readiness.md#mounted-runtime-admin-endpoints) |
| Metrics, traces, logs, and correlation | [Telemetry](reference/telemetry/index.md) |
| Backend operation and compatibility | [Graph backend operations](reference/graph-backend-operations.md) and [backend conformance](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/backend-conformance.md) |
| Profile capabilities and truth levels | [Capability conformance](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/capability-conformance-spec.md) and [truth labels](reference/truth-label-protocol.md) |
| Supported versions and format boundaries | [Supported Versions And Boundaries](reference/supported-versions-and-boundaries.md) |
| Collector and reducer readiness | [Collector and reducer readiness](reference/collector-reducer-readiness.md) |
| Fact and plugin contracts | [Fact schema versioning](reference/fact-schema-versioning.md) and [plugin trust](reference/plugin-trust-model.md) |
| Supply-chain impact paths | [Supply-Chain Traceability](supply-chain-traceability.md) |
| Deployable-unit admission and correlation | [Deployable-Unit Correlation](reference/relationship-mapping-evidence.md#deployable-unit-correlation-contract) |
| Extension package lifecycle | [Component Package Manager](reference/component-package-manager.md) |
| Semantic enrichment policy and provenance | [Semantic Enrichment Posture](reference/search-retrieval-contract.md#semantic-enrichment-posture) |
| Source package ownership | [Source layout](reference/source-layout.md) |
| Conformance and fault proof | [IFA Conformance Platform](concepts/ifa-conformance-platform.md) |
| Vocabulary | [Glossary](glossary.md) |

Historical plans and incident notes are not architecture contracts. Put durable
lessons in the current workflow, deployment, telemetry, backend, or package
documentation that owns the behavior.

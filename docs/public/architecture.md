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

![Eshu architecture: your systems feed intake services, eshu-workflow, and 23 read-only collectors (1 core Git + 21 optional + 1 experimental). They emit facts into Postgres. The ingester's embedded projector writes source-local canonical nodes and the reducer links cross-source evidence into the Neo4j context graph. eshu-api reads Postgres and Neo4j directly and serves the Console UI, eshu-mcp, and eshu-cli. eshu-deploy runs the stack with Docker Compose or Helm.](assets/eshu-architecture.svg)

Start with [How It Works](concepts/how-it-works.md) for the shorter concept path.
Use [Flow Atlas](concepts/flows/index.md) for every end-to-end diagram,
[Deploy Eshu](deployment/index.md) for deployment topologies and service
ownership, and [Decisions](decisions/index.md) for architecture decision records.

## Follow the facts-first model

Eshu moves observations through four boundaries:

1. Intake runtimes observe bounded source scopes and commit versioned facts.
2. Durable queues make projection and reduction work claimable, retryable, and
   recoverable.
3. Behind the shared Cypher seam, `eshu-ingester` (with `--role=all` or
   `--role=project`) writes source-local canonical graph nodes, and
   the resolution engine (`eshu-reducer`) materializes cross-source
   correlations, shared edges, replay, repair, and read models.
4. `eshu-api` returns bounded, truth-labeled reads straight from Postgres and
   Neo4j. The MCP server, Console, and CLI are front ends over that one read
   path.

Hosted collectors and webhooks record source truth in Postgres only and do not
write canonical graph state directly. Within the core write path,
`eshu-ingester` (`--role=all` or `--role=project`) writes
source-local canonical nodes behind the shared Cypher seam, while the
resolution engine (`eshu-reducer`) owns cross-source correlations, shared
edges, replay, and repair so recovery follows the same contract as the initial
projection.

## See the runtime boundaries

```mermaid
flowchart LR
  Sources["Repositories, registries, cloud, and webhooks"]
  Ingester["Ingester\neshu-ingester (--role=collect|project|all)"]
  Collectors["Webhooks & hosted collectors"]
  Pg[("Postgres\nfacts, queues, status, content")]
  Reducer["Resolution engine\neshu-reducer"]
  Graph[("Neo4j graph")]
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
- `eshu-ingester` (`--role=all` or `--role=project`) writes
  source-local canonical graph nodes behind the shared Cypher seam and enqueues
  reducer intents.
- The resolution engine (`eshu-reducer`) owns cross-source correlations, shared
  edges, retry, replay, and repair.
- The ingester also hosts the dark-by-default internal commit-claim intake
  (`ESHU_COMMIT_LISTEN`) and webhook intake for the webhook satellite;
  admin bootstrap seeding and OIDC session refresh run in `eshu-api`.
- The standalone HTTP API satellite (`eshu-api`) owns all HTTP query,
  authentication, Ask Eshu, and canonical OpenAPI routes, reading canonical
  graph and relational state directly from Neo4j and Postgres.
- The MCP server (`eshu-mcp-server`, from the `eshu-mcp` repository) serves
  the read-only MCP tool catalog (221 tools in the verified core catalog; the
  shipped `eshu-mcp` `v0.3.2` (`ghcr.io/eshu-hq/eshu-mcp:0.3.2`, used by Helm
  and the default `eshu-deploy` Compose stack `compose/docker-compose.yaml`)
  expands to 230 tools — 226 under its
  opt-in `production` query profile — over Streamable HTTP (`POST /mcp`) and
  legacy HTTP+SSE (`GET /sse` + `POST /mcp/message`) with a 3-tool router that
  adds `batch_call_tools`) and turns each tool call into an HTTP request to
  `eshu-api`. It holds no database connection of its own.
- Normal CLI read commands call `eshu-api`. Local launcher and admin commands
  may own embedded services or Compose-backed stores.

For local development, run the Docker Compose stack with Neo4j
(`compose/docker-compose.yaml` for pre-built images, or
`compose/docker-compose.neo4j.yml` to build from a local `eshu` checkout). For
workspace-local SQLite code indexing and stdio MCP without Docker, use the
standalone `eshu-local` companion binary (delegated from `eshu local` in
`eshu-cli`).

## See what runs where

The core `ghcr.io/eshu-hq/eshu` image ships only its 7 pure-Go core binaries and
defaults to `CMD ["eshu-ingester"]`. `eshu-api`, `eshu-mcp`, and
`eshu-collector-git` run from their own satellite images. The table maps each
runtime to the image it runs from, the repository that owns its source, and
its deployment names in [eshu-deploy](https://github.com/eshu-hq/eshu-deploy).

| Runtime | Binary | Image | Source repository | Helm values key | Compose service |
| --- | --- | --- | --- | --- | --- |
| HTTP API | `eshu-api` | `ghcr.io/eshu-hq/eshu-api` on Helm and default Compose (`compose/docker-compose.yaml`) | `eshu-api` | `extractedApi` | `eshu` |
| Auth/session lifecycle (admin bootstrap, sign-in session refresh) | `eshu-api` | `ghcr.io/eshu-hq/eshu-api` | `eshu-api` | `extractedApi` | `eshu` |
| MCP server | `eshu-mcp-server` | `ghcr.io/eshu-hq/eshu-mcp:0.3.2` on Helm and default Compose (`compose/docker-compose.yaml`) | `eshu-mcp` | `mcpServer` | `mcp-server` |
| Git intake, parsing, and source-local projection | `eshu-ingester` (`--role=collect\|project\|all`) | core image | `eshu` | `ingester` | `ingester` |
| Reducer (resolution engine) | `eshu-reducer` | core image | `eshu` | `resolutionEngine` | `resolution-engine` |
| Workflow coordinator | `eshu-workflow` | `ghcr.io/eshu-hq/eshu-workflow` (standalone service; in-tree coordinator removed from core) | `eshu-workflow` | `workflowCoordinator` | `workflow-coordinator` |
| Derived-target planning | `eshu-derived-planner` | core image | `eshu` | — | not in the default stack |
| Schema bootstrap | `eshu-bootstrap-data-plane` | core image | `eshu` | `schemaBootstrap` | `db-migrate` |
| Webhook receiver | `eshu-webhook` | `ghcr.io/eshu-hq/eshu-webhook` | `eshu-webhook` | `webhookSatellite` | `webhook-satellite` |
| Optional collectors | `eshu-collector-*` | per-collector images or the core image | `eshu-collector-*` | one key per collector, off by default | not in the default stack |

Planning splits by where targets come from. `eshu-workflow` plans static
collector targets from configuration and owns all claim and lease state.
Core's `eshu-derived-planner` plans targets derived from facts already in
Postgres and submits them to `eshu-workflow` over `workflow.v1`; it holds no
workflow tables of its own
([ADR-006](decisions/index.md#adr-006-core-read-side-derived-target-planning-over-workflowv1)).

For the CLI, standalone [eshu-cli](https://github.com/eshu-hq/eshu-cli)
(`v0.2.3+`) ships full user CLI parity: API queries, `eshu mcp setup`,
`eshu mcp tools`, `eshu demo`, `eshu demo-benchmark`, `eshu docs verify`
(backed by core's versioned `specs/docs-truth-surface.v1.json`, with
`--persist` staying core-internal), `eshu vuln-scan` (`provider-parity`,
configured-service `repo`, and automatic local-runtime `repo` startup over
core's redacted `local-host/v1` subprocess protocol), plus `scan`, `first-run`,
`first-run-benchmark`, `hosted-setup`, `hosted-onboard`, `assistant`,
`investigation`, `evidence`, `evidence-packet-dogfood`, and
`competitive-parity`. Workspace-local SQLite indexing, hooks, and stdio MCP
live in standalone [eshu-local](https://github.com/eshu-hq/eshu-local)
(invoked directly or via `eshu local` in `eshu-cli`). The core operator CLI is
`eshu-admin` (flattened operator commands, `status`, `component`, `version`,
`help`, plus a hidden `admin` compatibility alias); the `admin` stub in
`eshu-cli` points operators to `eshu-admin`.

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
diagnosable and replayable. For Git repositories, `eshu-ingester` (`--role=all`
or `--role=project`) claims projector work from Postgres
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

Eshu ships from 40 product repositories (41 active public repositories
including `.github`). This core repository holds the pure-Go fact store,
projector, reducer, and docs. The Console source
lives in `eshu-console` and the public website in `eshu-website`. Tree-sitter parsing and Git repository snapshotting
run out-of-tree in `eshu-parser` and `eshu-collector-git`, and `eshu-api` owns
the HTTP query, auth, Ask Eshu, and canonical OpenAPI surface. Browser, auth,
and Console end-to-end suites live in `eshu-e2e` (while the self-contained core
pipeline integration runner lives in-tree at `go/tools/cmd/eshu-e2e`), and
workspace-local SQLite indexing lives in `eshu-local`.

Collectors observe one outside system each and emit facts; none of them writes
the graph. See the root `REPOSITORIES.md` for the grouped repository-family
diagram and one-line summary of every repository, and
[Collector and reducer readiness](reference/collector-reducer-readiness.md) for
which collector families are ready to enable.

As the ecosystem grows beyond the current 40 product repositories, Eshu scales
collectors, parsing, reducer extensibility, schema-driven writers, and
repository governance along the five boundaries recorded in
[ADR-007](decisions/index.md#adr-007-ecosystem-scaling-architecture).

Telemetry bootstrap is shared, not per-binary. Services and short-lived
collectors start OpenTelemetry through `github.com/eshu-hq/eshu-sdk/otel`
(one of the 9 `eshu-sdk` modules): it wires the Prometheus registry, optional
OTLP metric and trace export, W3C trace-context propagation, and structured
JSON logging, while core's `go/internal/telemetry` registers the data-plane
instruments on top. Keeping the OpenTelemetry SDK in its own module lets
contract-only consumers stay free of exporter dependencies. See
[Telemetry Overview](reference/telemetry/index.md).

## Keep backend differences behind the seam

Query handlers depend on capability ports rather than database drivers.
`GraphQuery` serves read-only traversal, `ContentStore` serves relational reads,
and graph writes use the backend-neutral Cypher storage layer.

**Neo4j** is the only validated graph backend for both deployments and local
Docker Compose development (`compose/docker-compose.yaml` and
`compose/docker-compose.neo4j.yml`), and the one correctness proofs and
performance budgets run against. An embedded graph backend is not currently validated and is
not supported for deployment; use Docker Compose with Neo4j for local
development until an embedded graph backend is qualified.

`ESHU_GRAPH_BACKEND` selects the active adapter (`neo4j` is the only supported
value; an empty value defaults to `neo4j`, and retired or invalid values fail closed).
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
`go/internal/runtime/apicontract/README.md`. The read/query implementation itself
lives in the `eshu-api` satellite.

## Go deeper by contract

| Concern | Authoritative page |
| --- | --- |
| End-to-end diagrams and flows | [Flow Atlas](concepts/flows/index.md) |
| Deployment topologies and runtimes | [Deploy Eshu](deployment/index.md) and [Service Runtimes](deployment/service-runtimes.md) |
| Sizing, backup, and recovery | [Health Checks and Sizing](operate/health-checks.md#default-footprint-and-sizing) and [Rebuild the graph from facts](operate/graph-rebuild-from-facts.md) |
| Service workflows and operator checkpoints | [Service workflows and operator checkpoints](#service-workflows-and-operator-checkpoints) |
| Status, readiness, and failure surfaces | [Runtime admin API](reference/health-readiness.md#mounted-runtime-admin-endpoints) |
| Metrics, traces, logs, and correlation | [Telemetry](reference/telemetry/index.md) |
| Backend operation and compatibility | [Graph backend operations](reference/graph-backend-operations.md) |
| Profile capabilities and truth levels | [Capability catalog](reference/capability-catalog.md) and [truth labels](reference/truth-label-protocol.md) |
| Supported versions and format boundaries | [Supported Versions And Boundaries](reference/supported-versions-and-boundaries.md) |
| Collector and reducer readiness | [Collector and reducer readiness](reference/collector-reducer-readiness.md) |
| Fact and plugin contracts | [Fact schema versioning](reference/fact-schema-versioning.md) and [plugin trust](reference/plugin-trust-model.md) |
| Ecosystem scaling boundaries | [ADR-007: Ecosystem Scaling Architecture](decisions/index.md#adr-007-ecosystem-scaling-architecture) |
| Supply-chain impact paths | [Supply-Chain Traceability](supply-chain-traceability.md) |
| Deployable-unit admission and correlation | [Deployable-Unit Correlation](reference/relationship-mapping-evidence.md#deployable-unit-correlation-contract) |
| Extension package lifecycle | [Component Package Manager](reference/component-package-manager.md) |
| Semantic enrichment policy and provenance | [Semantic Enrichment Posture](reference/search-retrieval-contract.md#semantic-enrichment-posture) |
| Source package ownership | [Source layout](reference/source-layout.md) |
| Conformance and fault proof | [Conformance & Testing](concepts/conformance-and-testing.md) |
| Vocabulary | [Glossary](glossary.md) |

Historical plans and incident notes are not architecture contracts. Put durable
lessons in the current workflow, deployment, telemetry, backend, or package
documentation that owns the behavior.

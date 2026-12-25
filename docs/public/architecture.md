<!-- docs-catalog
title: Understand Eshu's system architecture
description: Explains Eshu's runtime boundaries, durable write path, bounded read path, and graph backend seam.
type: concept
audience: practitioner, operator, contributor
entrypoint: true
landing: false
-->

# Understand Eshu's system architecture

Eshu turns source, infrastructure, deployment, supply-chain, cloud, and runtime
observations into an evidence-backed graph. This page explains which runtime
owns each stage and where correctness boundaries sit.

Start with [Understand Eshu](understand/index.md) for the shorter concept path.
Use [Flow Atlas](concepts/flows/index.md) for every end-to-end diagram,
[Deploy Eshu](deployment/index.md) for deployment topologies and service
ownership, and [Decisions](decisions/index.md) for architecture decision records.

## Follow the facts-first model

Eshu moves observations through four boundaries:

1. Intake runtimes observe bounded source scopes and commit versioned facts.
2. Durable queues make projection work claimable, retryable, and recoverable.
3. The resolution engine materializes canonical graph and read-model truth.
4. The core read API returns bounded, truth-labeled reads. The HTTP API, MCP
   server, Console, and CLI are front ends over that one read path.

Collectors and webhooks record source truth. They do not write canonical graph
state directly. The resolution engine owns that decision so replay and repair
follow the same contract as the initial projection.

## See the runtime boundaries

```mermaid
flowchart LR
  Sources["Repositories, registries, cloud, and webhooks"]
  Intake["Ingester, webhook listener, and hosted collectors"]
  Pg[("Postgres\nfacts, queues, status, content")]
  Reducer["Resolution engine"]
  Graph[("Neo4j graph")]
  Core["Core lifecycle daemon\neshu-core-api"]
  API["HTTP API\neshu-api"]
  MCP["MCP server\neshu-mcp-server"]
  CLI["CLI"]

  Sources -->|"bounded observation"| Intake
  Intake -->|"versioned facts and work"| Pg
  Pg -->|"claimable work"| Reducer
  Reducer -->|"canonical nodes and edges"| Graph
  Reducer -->|"content and read models"| Pg
  Core -->|"bootstrap, OIDC refresh, probes"| Pg
  API --> Graph
  API --> Pg
  MCP -->|"tool calls over HTTP"| API
  CLI -->|"normal reads"| API
```

The main ownership rules are:

- Intake owns source observation and immutable fact generations.
- Postgres owns facts, queues, claims, status, content, and read models.
- The resolution engine owns graph projection, retry, replay, and repair.
- Headless `eshu-core-api` (built from this repository) opens bounded Postgres
  for admin bootstrap seeding, OIDC session refresh, health/metrics probes, and
  optional internal commit-claim intake; it serves no HTTP query routes.
- The standalone HTTP API satellite (`eshu-api`) owns all HTTP query,
  authentication, Ask Eshu, and canonical OpenAPI routes, reading canonical
  graph and relational state directly from Neo4j and Postgres.
- The MCP server (`eshu-mcp-server`, from the `eshu-mcp` repository) exposes
  219 read-only tools and turns each tool call into an HTTP request to
  `eshu-api`. It holds no database connection of its own.
- Normal CLI read commands call `eshu-api`. Local launcher and admin commands
  may own embedded services or Compose-backed stores.

On a laptop, `eshu mcp start` runs the same shape at workspace scale: the local
supervisor starts a per-session read API over the workspace's embedded stores
and points `eshu-mcp-server` at it.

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
diagnosable and replayable. A failed graph write stays a resolution concern;
moving it into intake would split the truth owner.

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
projector, reducer, workflow coordinator, headless `eshu-core-api`, and docs.
`eshu-api` owns the HTTP query, auth, Ask Eshu, and canonical OpenAPI surface.

```mermaid
flowchart TB
  subgraph Core["Core"]
    eshu["eshu: parsers, facts, reducer, projector, workflow, eshu-core-api, docs"]
  end
  subgraph Satellites["Required satellites"]
    api["eshu-api"]
    mcp["eshu-mcp"]
    cli["eshu-cli"]
    sdk["eshu-sdk"]
    deploy["eshu-deploy"]
  end
  subgraph Platform["Platform services"]
    ingester["eshu-ingester"]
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
  api -->|"read API"| eshu
  mcp -->|"read API"| eshu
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

**Neo4j** is the supported canonical graph backend for shared deployments,
correctness proofs, and performance budgets. **NornicDB** is a local and
embedded development store (for example via `eshu graph start`) and is not
supported for deployment.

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

## Go deeper by contract

| Concern | Authoritative page |
| --- | --- |
| End-to-end diagrams and flows | [Flow Atlas](concepts/flows/index.md) |
| Deployment topologies and runtimes | [Deploy Eshu](deployment/index.md) and [Service Runtimes](deployment/service-runtimes.md) |
| Service workflows and operator checkpoints | [Service workflows](reference/service-workflows.md) |
| Status, readiness, and failure surfaces | [Runtime admin API](reference/runtime-admin-api.md) |
| Metrics, traces, logs, and correlation | [Telemetry](reference/telemetry/index.md) |
| Backend operation and compatibility | [Graph backend operations](reference/graph-backend-operations.md) and [backend conformance](reference/backend-conformance.md) |
| Profile capabilities and truth levels | [Capability conformance](reference/capability-conformance-spec.md) and [truth labels](reference/truth-label-protocol.md) |
| Collector and reducer readiness | [Collector and reducer readiness](reference/collector-reducer-readiness.md) |
| Fact and plugin contracts | [Fact schema versioning](reference/fact-schema-versioning.md) and [plugin trust](reference/plugin-trust-model.md) |
| Supply-chain impact paths | [Supply-Chain Traceability](supply-chain-traceability.md) |
| Deployable-unit admission and correlation | [Deployable-Unit Correlation](reference/deployable-unit-correlation.md) |
| Extension package lifecycle | [Component Package Manager](reference/component-package-manager.md) |
| Semantic enrichment policy and provenance | [Semantic Enrichment Posture](reference/semantic-enrichment-posture.md) |
| Source package ownership | [Source layout](reference/source-layout.md) |
| Conformance and fault proof | [How Eshu proves itself](concepts/how-eshu-proves-itself.md) and the [conformance platform](concepts/ifa-conformance-platform.md) |
| Vocabulary | [Glossary](glossary.md) |

Historical plans and incident notes are not architecture contracts. Put durable
lessons in the current workflow, deployment, telemetry, backend, or package
documentation that owns the behavior.

<!-- docs-catalog
title: How It Works
description: Explains Eshu's fact-based pipeline from discovery through graph projection and query, plus the core concepts to keep separate.
type: concept
audience: new-user, practitioner, operator
entrypoint: true
landing: true
-->

# How It Works

Eshu turns your repositories and external sources into a queryable graph through
a fact-based pipeline:
`sync → discover → parse → emit facts → enqueue → reduce → project → query`.
Facts are the durable boundary between intake and the graph, so work can be
retried, replayed, and recovered. Understanding the pipeline helps you ask
better questions and interpret the answers.

```mermaid
flowchart LR
  Sync["1. Sync & Discover\nGit + ignore rules"] --> Parse["2. Parse\neshu-parser + IaC"]
  Parse --> Facts["3. Emit Facts\nPostgres fact store"]
  Coll["Optional Collectors\ncloud, CI, SBOM, ops"] -->|"read-only facts"| Facts
  Facts --> Queue["4. Queue & Reduce\nfact_work_items + reducer"]
  Queue --> Graph["5. Project Graph\nNeo4j + Postgres read models"]
  Graph --> Query["6. Query\neshu-api, Console, CLI, MCP"]
```

## 1. Discovery

Eshu syncs each repository, then walks its file tree honoring `.gitignore` and
`.eshuignore`. Hidden and cache directories (`.git`, `.terraform`,
`.terragrunt-cache`, `node_modules`, `vendor/`) are pruned automatically. What
remains is the set of files that represent your actual code and infrastructure.

## 2. Parsing

Each file is routed to the appropriate parser:

- **Source code** — tree-sitter and native Go grammars extract functions,
  classes, imports, inheritance, and call relationships across 20 programming
  languages
- **Terraform / HCL** — dedicated HCL parser extracts resources, modules,
  variables, and module source references
- **Kubernetes / Helm / Kustomize** — YAML parser identifies workloads,
  services, config maps, and overlay relationships
- **ArgoCD** — Application and ApplicationSet manifests are parsed to extract
  deployment targets, sync policies, and source repos
- **Crossplane** — XRD and Claim definitions are extracted to map
  infrastructure provisioning
- **CloudFormation / Docker Compose** — resource, output, and service
  definitions are parsed from JSON/YAML templates

Language parsing runs out-of-tree in `eshu-parser` (invoked via
`eshu-collector-git` over the collector SDK protocol). Add new parser
capability in `eshu-parser` or relationship extraction in
`go/internal/relationships/` with fixtures and focused tests.

## 3. Fact emission and external collectors

Parsers emit versioned facts rather than writing the graph directly. External
collectors emit facts too, so the graph reaches beyond the repository tree:
cloud inventory and posture from AWS service scanners, container images from
registries, dependencies from package ecosystems, vulnerability intelligence
(CISA KEV, FIRST EPSS, OSV, NVD), Kubernetes runtime, observability, CI/CD, and
incident sources. Every fact is generation-stamped so a later run can supersede
an earlier one without losing provenance.

## 4. Queue and reduce

Facts are stored in Postgres and queued as reducer work. The reducer (the
resolution engine) claims that work, admits each fact into canonical state or
keeps it as provenance, and **correlates** evidence across sources — connecting
a Terraform module source URL to the repository that contains it, or tracing an
ArgoCD Application through Kubernetes resources to the image and source that
define a workload. This correlation layer is what makes Eshu different from a
code search tool. Queued, idempotent work is what lets it run concurrently and
recover from partial failure.

## 5. Graph and content projection

Two runtimes write canonical graph state behind the shared Cypher seam: the
ingester's embedded projector (or standalone `eshu-projector`) writes
source-local canonical nodes and content rows, while the reducer
(`eshu-reducer`) materializes cross-source correlations, shared edges, replay,
and repair, gating edge writes behind readiness phases so endpoints exist
before an edge is merged:

- **Neo4j** — the supported canonical graph backend
- **NornicDB** — secondary, not supported for deployment
- **PostgreSQL** — content store for source text retrieval and full-text search

Direct facts (files, functions, Terraform resources, K8s manifests, images,
packages) and inferred relationships (deployment chains, shared-infrastructure
consumption, code-to-cloud handler and runtime bridges) land in the same model.
`eshu-api` reads both stores directly, and the Console, MCP server, and CLI all
reach your data through it.

## 6. Querying

Queries resolve user-friendly input ("payment-service", "shared-rds-cluster")
into canonical graph entities — repositories, workloads, workload instances,
cloud resources — and traverse the graph from there.

A concrete example: `trace_deployment_chain payment-service` resolves
"payment-service" to its ArgoCD Application, walks to the K8s Deployment, finds
the container image reference, maps that image to a repository, and returns the
full chain with evidence at each hop.

Every answer carries a wire-level `truth.level` (`exact`, `derived`, `partial`,
or `fallback`), reports `missing_evidence` when required data is absent on a
supported query, or returns an `unsupported_capability` error when the active
profile cannot answer accurately, so callers know how much to trust each result
instead of receiving a silent guess. See the
[Truth Label Protocol](../reference/truth-label-protocol.md) for the exact
envelope contract.

The same query model works across CLI, MCP, and HTTP API — same capabilities,
same results, different interfaces.

## Concepts to keep separate

- **Health**: whether a process is alive and ready.
- **Completeness**: whether indexed state is fresh enough for the question.
- **Truth level**: whether an answer is exact, derived, partial, fallback, or
  unsupported for the active profile.
- **Backend**: Neo4j (primary canonical graph backend) or local NornicDB behind
  the shared graph ports. Handlers depend on graph and content ports, not
  concrete backend code.

## Concept map

| Topic | Read |
| --- | --- |
| Runtime and storage boundaries | [Architecture](../architecture.md) |
| End-to-end pipeline and correlation diagrams | [Flow Atlas](flows/index.md) |
| Deployment shapes and runtimes | [Deploy Eshu](../deployment/index.md) |
| Nodes, edges, and identity rules | [Graph Model](graph-model.md) |
| Interfaces, profiles, and modes | [Interfaces and Modes](modes.md) |
| Conformance and fault proof | [IFA Conformance Platform](ifa-conformance-platform.md) |
| Service-by-service workflow | [Service Workflows](../architecture.md#service-workflows-and-operator-checkpoints) |
| Truth levels | [Truth Label Protocol](../reference/truth-label-protocol.md) |
| Capability support by profile | Capability Conformance Spec |
| Architecture decisions | [Decisions](../decisions/index.md) |
| Test ecosystems that exercise this pipeline | [Fixture Ecosystems](../guides/fixture-ecosystems.md) |

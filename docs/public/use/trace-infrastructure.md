<!-- docs-catalog
title: Trace infrastructure
description: Shows how to trace services, workloads, cloud resources, shared infrastructure, Terraform, graph visualization, and pre-indexed registry bundles.
type: how-to
audience: platform-engineer, operator
entrypoint: true
landing: false
-->

# Trace infrastructure

Use this guide when you need to understand what deploys a service, which
workloads share a database or queue, how to visualize a subgraph, or how to
search pre-indexed package registry bundles.

Before you begin, start Eshu and index the repositories and infrastructure
evidence you want to trace. CLI examples require the `eshu` binary on `PATH`
and a reachable API (Local Compose serves it at `http://localhost:8080`).

## Choose a starting point

Start with a concrete anchor: a service or workload name, Kubernetes object,
Argo CD application, Terraform module or resource, Helm chart, repository name,
or environment name.

## Trace from CLI or MCP

```bash
eshu trace service payments-api --env prod
eshu map --from payments-api --type service --env prod
```

`eshu trace service` renders the service story from the API. `eshu map` renders
a bounded graph neighborhood from one resolved entity.

From an MCP client, ask for evidence at each hop:

- "What deploys this service to prod?"
- "Which workloads use this database?"
- "Trace this RDS instance back to Terraform."
- "Compare stage and prod for this workload."
- "What changes if this Helm chart changes?"

> Use Eshu to trace this workload to deployment sources and backing
> infrastructure. Show the repos, files, and graph relationships that support
> each step.

Confirm every step names its environment, source repository or file, and graph
relationship. Narrow mixed-environment results with `--env` before acting.

## Trace shared infrastructure

Use this HTTP sequence when a shared resource (such as an RDS cluster) supports
multiple workloads in one environment:

1. **Resolve the resource** and keep its canonical ID:

   ```bash
   curl -s -X POST http://localhost:8080/api/v0/impact/resource-investigation \
     -H 'Content-Type: application/json' \
     -d '{"query":"shared payments rds prod","resource_type":"cloud_resource","environment":"prod","max_depth":4,"limit":5}'
   ```

2. **Trace resource to code** across Terraform, config, workload usage, and
   repositories:

   ```bash
   curl -s -X POST http://localhost:8080/api/v0/impact/trace-resource-to-code \
     -H 'Content-Type: application/json' \
     -d '{"start":"cloud-resource:shared-payments-prod","environment":"prod","max_depth":8}'
   ```

   With a scoped (personal) token, you see only paths your grant owns end to
   end: paths crossing another tenant are dropped whole, an unowned start looks
   unknown, and a `truncated: true` page may carry fewer than `limit` paths.
   See [Scoped callers on the impact path routes](../reference/http-api.md#scoped-callers-on-the-impact-path-routes).
3. **Inspect a workload** (`GET /api/v0/workloads/workload:payments-api/context?environment=prod`
   or the alias `GET /api/v0/services/workload:payments-api/context?environment=prod`).
4. **Measure impact** across every dependent workload and repository:

   ```bash
   curl -s -X POST http://localhost:8080/api/v0/impact/change-surface \
     -H 'Content-Type: application/json' \
     -d '{"target":"terraform-module:shared-data/rds","environment":"prod"}'
   ```

5. **Explain one dependency path** (`POST /api/v0/impact/explain-dependency-path`
   with `source`, `target`, and `environment`). With a scoped token, both
   endpoints and every intermediate node must belong to your grant, or no path
   is returned.

## Visualize query results

Execute a read-only Cypher query through the HTTP API or MCP
(`visualize_graph_query`) to receive a bounded, renderable
`visualization_packet` (`nodes` and `edges`) without needing Neo4j Browser:

```bash
curl -s \
  -X POST http://localhost:8080/api/v0/code/visualize \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/vnd.eshu.v1+json' \
  -d '{"cypher_query":"MATCH (n)-[r]->(m) RETURN n, r, m LIMIT 25"}'
```

- `RETURN` whole graph entities — nodes, relationships, or paths (`RETURN n, r, m`
  or `RETURN p`). Queries returning scalar properties return
  `supported: false` and recommend `execute_cypher_query`.
- Response `data` includes `visualization_packet` (`view`, `supported`, `nodes`,
  `edges`, `limits` with `max_nodes: 60`, `max_edges: 120`, `ordering: stable_id`,
  and `truncation`), plus `limit` (default `100`, max `1000`) and `truncated`.
- Node IDs derive from graph element IDs; edges whose endpoints are not both
  present are dropped into `truncation`. Mutation keywords are rejected before
  reaching the graph. Requires `local_authoritative` or higher (returns
  `unsupported_capability` on `local_lightweight`).
- If you use Neo4j Desktop, Neo4j Bloom works directly against the Neo4j graph
  for spatial pan/zoom and visual node filtering with no extra Eshu config.

## Work with bundles

Bundles are read-only catalog candidates for pre-indexed dependency and library
graph content (`:Package` nodes materialized from package registry and SBOM
facts). Normal repository indexing skips `vendor/` and `node_modules/`, so
bundle search lets you find pre-indexed package candidates without scanning
vendored trees. The Go platform does not ship a public HTTP upload or import
route for `.eshu` archives.

Search via HTTP (`POST /api/v0/code/bundles`) or MCP
(`search_registry_bundles`). Every request must supply a non-whitespace `query`
(case-insensitive match on name, namespace, or PURL), an `ecosystem` (for
example `npm`, `pypi`, `maven`, `nuget`), or both — empty scopes return `400`:

```bash
curl -s \
  -X POST http://localhost:8080/api/v0/code/bundles \
  -H 'Content-Type: application/json' \
  -d '{"query":"react","ecosystem":"npm","limit":10}'
```

Each result returns `package_id`, `name`, `ecosystem`, `registry`, `namespace`,
`purl`, and `version_count`.

## Read next

- [Connect MCP & Starter Prompts](../mcp/index.md#starter-prompts)
- [Relationship Graph Examples](../guides/relationship-graphs.md)
- [Relationship Mapping](../reference/relationship-mapping.md)
- [HTTP API](../reference/http-api.md)
- [MCP Cookbook](../reference/mcp-reference.md#cookbook-workflows)

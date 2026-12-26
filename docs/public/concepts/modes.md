<!-- docs-catalog
title: Interfaces and Runtime Modes
description: Compares Eshu's CLI, MCP, and HTTP API interfaces and maps local workspace modes to deployed service runtimes.
type: concept
audience: new-user, practitioner, operator
entrypoint: false
landing: false
-->

# Interfaces: CLI, MCP, and HTTP API

Eshu exposes the same graph through three interfaces backed by `eshu-api`. Same
query model, same truth labels — pick the interface that fits your workflow.

## CLI

Use the CLI when you are driving work directly from a terminal or CI step.
Standalone [`eshu-cli`](https://github.com/eshu-hq/eshu-cli) (`v0.2.3+`) owns
user commands and API reads, while the core `eshu` binary owns local indexing,
embedded graph/runtime lifecycle, admin, and component commands.

```bash
# Start the zero-credential synthetic demo (eshu-cli v0.2.3+, from an eshu-deploy checkout)
eshu demo up

# Verify a running stack and run your first bounded query (eshu-cli v0.2.3+)
eshu first-run

# Verify documentation claims against the published truth surface (eshu-cli v0.2.3+)
eshu docs verify

# Index a local repository directly (core eshu)
eshu index /path/to/repo
```

**Best for:** zero-credential evaluation, local indexing, scripting, CI checks,
and operator diagnostics.

## MCP

Use MCP when your AI assistant is driving the workflow. Point your client at
the running Docker Compose or Helm `eshu-mcp` service and generate a client
config with `eshu-cli`:

```bash
# Generate an IDE/assistant MCP config snippet for a Compose or hosted stack (eshu-cli v0.2.3+)
eshu mcp setup --hosted --platform claude --auth shared-key
```

> **Embedded local stdio MCP (`eshu mcp start`):** The workspace-local embedded
> NornicDB supervisor is not currently validated. Use the Docker Compose MCP
> service (`http://localhost:8081/mcp` on `compose/docker-compose.yaml`) for
> local development until NornicDB or another embedded graph backend is
> qualified. See [Local MCP](../run-locally/mcp-local.md).

Then ask your AI tool natural-language questions. The assistant calls Eshu tools
over MCP and receives structured, truth-labeled graph context back:

- "What breaks if I change the payment service?" → calls `find_blast_radius`
- "How is this deployed?" → calls `trace_deployment_chain`
- "Compare prod and staging" → calls `compare_environments`

**Best for:** AI-assisted development, debugging with cited context, and
natural-language graph queries.

## HTTP API

Use the HTTP API when you need a stable OpenAPI contract for automation, the
Console UI, or a shared deployment.

```bash
# Start the local HTTP API delegate over eshu-api (core eshu)
eshu api start --host 127.0.0.1 --port 8080
```

In shared deployments, `eshu-api` runs as its own service via Docker Compose or
Helm (see [eshu-deploy](https://github.com/eshu-hq/eshu-deploy)). All CLI reads,
MCP tool calls, and Console views route through `eshu-api` so every surface
returns the same answer and truth label.

**Best for:** CI/CD pipelines, service-to-service automation, shared team
deployments, and custom agent frameworks.

## Which interface should I use?

| Workflow | Interface | Why |
| --- | --- | --- |
| Zero-credential evaluation | CLI (`eshu demo up`) | Boots a synthetic organization and prints a first truth-labeled answer |
| Local development | CLI | Direct indexing, workspace control, and scriptable reads |
| AI-assisted coding | MCP | Gives your assistant cited, truth-labeled graph context |
| CI/CD checks | CLI or HTTP | Run `eshu docs verify` or `eshu first-run` in pipelines, or call `eshu-api` over HTTP |
| Shared team deployment | HTTP | One `eshu-api` surface shared by Console, MCP, CLI, and automation |

## Local modes vs deployed services

Eshu keeps the same facts-first data contracts locally and in production, but
packages runtimes differently depending on scale:

### Local modes

- **Zero-credential demo (`eshu demo up`):** launched by standalone `eshu-cli`
  (`v0.2.3+`) against `eshu-deploy`'s `compose/docker-compose.demo.yaml` on
  synthetic fixture data.
- **Docker Compose with Neo4j (`eshu-deploy`):** the supported path for local
  evaluation (`compose/docker-compose.yaml` with published images) and local
  Eshu source development (`compose/docker-compose.neo4j.yml`), running the
  full service stack over Postgres and Neo4j on one machine.
- **Embedded local workspace runtime (`eshu graph start`, `eshu mcp start`):**
  still exists in core `eshu` over embedded PostgreSQL 18.6.1 and embedded
  NornicDB, but is **not currently validated** and is not supported for
  deployment. Use Docker Compose with Neo4j for local development until
  NornicDB or another embedded graph backend is qualified; see
  [Local Binaries](../run-locally/local-binaries.md).

### Deployed services (Docker Compose and Kubernetes / Helm)

Shared and production deployments run separate services over external Postgres
and Neo4j (the canonical deployed graph backend):

| Service | Binary | Responsibility |
| --- | --- | --- |
| HTTP API | `eshu-api` | Standalone HTTP API satellite owning all query, auth, Ask Eshu, and OpenAPI routes; reads Postgres and Neo4j directly. |
| MCP server | `eshu-mcp-server` | Standalone MCP satellite turning tool calls into HTTP requests to `eshu-api`; holds no database connection of its own. |
| Core lifecycle daemon | `eshu-core-api` | Headless core process for admin bootstrap seeding, OIDC session refresh, and health/metrics probes; serves no HTTP query routes. |
| Git ingester and projector | `eshu-ingester` / `eshu-projector` | Syncs and parses repositories, commits versioned facts to Postgres, writes source-local canonical graph nodes behind the shared Cypher seam, and enqueues reducer intents. |
| Resolution engine | `eshu-reducer` | Claims queued work to materialize cross-source correlations, shared edges, replay, repair, and Postgres read models. |
| Workflow coordinator | `eshu-workflow` | Standalone planning and scheduling service for claim-driven collectors. |

Scale API serving, MCP serving, ingestion, and resolution independently in
Kubernetes. See [System Architecture](../architecture.md),
[Deployment Topology Flow](flows/deployment-topology.md), and
[Deploy to Kubernetes](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/index.md).

## Next steps

- [Understand Eshu](../understand/index.md) — concepts, architecture, truth, and service workflows
- [MCP Guide](../guides/mcp-guide.md) — connect Eshu to your AI assistant
- [HTTP API Reference](../reference/http-api.md) — full endpoint documentation
- [CLI Reference](../reference/cli-reference.md) — all CLI commands and flags

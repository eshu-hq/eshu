<!-- docs-catalog
title: Index repositories
description: Explains the local and Compose paths for indexing source, infrastructure, and docs repositories.
type: how-to
audience: practitioner
entrypoint: true
landing: false
-->

# Index repositories

Indexing turns source code, infrastructure files, docs, and deployment config
into Eshu facts, content, and graph relationships. This page lists the ways to
start indexing. For a guided first pass through the Compose path, follow the
[Index Repositories tutorial](../tutorials/index-repositories.md).

## Before you begin

Run the Docker Compose commands from an
[eshu-deploy](https://github.com/eshu-hq/eshu-deploy) checkout with Docker
Compose installed. Keep the repositories you want to index under the directory
you set as `ESHU_FILESYSTEM_HOST_ROOT`.

The host CLI and local-service paths also require the Eshu binaries on `PATH`
(run the installer from your [eshu](https://github.com/eshu-hq/eshu) checkout):

```bash
./scripts/install-local-binaries.sh
export PATH="$(go env GOPATH)/bin:$PATH"
```

## Choose an indexing path

| Path | Use it when |
| --- | --- |
| Docker Compose bootstrap | You want the supported local stack (Neo4j + Postgres) to index a mounted directory on startup. |
| Host CLI into Compose stores | Compose is already running and you want to index another checkout from your terminal. |
| Local Eshu service (unvalidated) | You are explicitly testing the unvalidated embedded NornicDB owner (`eshu graph start`). Use Docker Compose for routine local development instead. |

## Bootstrap with Docker Compose

```bash
export ESHU_FILESYSTEM_HOST_ROOT="$HOME/src"
export ESHU_REPOSITORY_RULES_JSON='{"exact":["payments-api","payments-infra"]}'

docker compose -f compose/docker-compose.yaml up
```

Use this when you want API, MCP, ingester, reducer, projector, Postgres, and
Neo4j running together using published pre-built images. To build from a local
`eshu` checkout while developing Eshu, configure your `eshu` checkout path per
the [eshu-deploy Compose guide](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md)
and run `docker compose -f compose/docker-compose.neo4j.yml up --build`.

## Host CLI into Compose stores

Start Compose from your `eshu-deploy` checkout:

```bash
docker compose -f compose/docker-compose.yaml up -d
```

Point the host CLI at the Compose stores (Neo4j is the supported canonical
backend for both local Compose and deployments):

```bash
export ESHU_GRAPH_BACKEND=neo4j
export NEO4J_URI=bolt://localhost:7687
export NEO4J_USERNAME=neo4j
export NEO4J_PASSWORD=change-me
export DEFAULT_DATABASE=neo4j
export ESHU_NEO4J_DATABASE=neo4j
export ESHU_POSTGRES_DSN=postgresql://eshu:change-me@localhost:15432/eshu
export ESHU_CONTENT_STORE_DSN=postgresql://eshu:change-me@localhost:15432/eshu
```

Use `scan` when you want the readiness wait:

```bash
eshu scan .
```

Use `index` when you only need to launch `eshu-bootstrap-index`:

```bash
eshu index .
```

If you are explicitly testing a NornicDB backend instead of Neo4j (not
currently validated for local development or deployment), set
`ESHU_GRAPH_BACKEND=nornicdb`, `DEFAULT_DATABASE=nornic`, and
`ESHU_NEO4J_DATABASE=nornic`.

## Start a local Eshu service (unvalidated)

Embedded local service mode (`eshu graph start` with embedded NornicDB) is not
currently validated; use Docker Compose with Neo4j above for local development.
If you are explicitly testing or qualifying embedded mode:

```bash
eshu graph start --workspace-root "$PWD"
```

See [Local binaries](../run-locally/local-binaries.md).

## Verify the indexed repositories

For the workspace-local owner, generate the Codex MCP configuration:

```bash
eshu mcp setup --platform codex
```

Copy the printed `[mcp_servers.eshu]` block into `~/.codex/config.toml`. Then
open the target repository as the Codex workspace, restart Codex, and ask it
to call `get_index_status` with `{}`. When the status is `healthy`, call
`list_indexed_repositories` with `{"limit": 25, "offset": 0}` and confirm that
the bounded page contains the repository.

For Local Compose or another API-backed runtime, use the CLI:

```bash
eshu index-status
eshu list
eshu stats
```

Compose defaults to API `http://localhost:8080`.

## Exclude local noise

Eshu skips common cache and dependency directories by default, including `.git`,
`.terraform`, `.terragrunt-cache`, `.pulumi`, `node_modules`, `vendor`, and
`site-packages`.

Use [.eshuignore](../reference/eshuignore.md) for repo-specific generated files,
local state, or large fixtures that should not be indexed.

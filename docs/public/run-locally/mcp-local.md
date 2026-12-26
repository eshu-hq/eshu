# Local MCP

MCP is how most AI assistants talk to Eshu. For local development and
evaluation, use the **Docker Compose MCP service** backed by Neo4j. The
workspace-local embedded NornicDB owner (`eshu graph start` / workspace-local
`eshu mcp start`) is **not currently validated** until NornicDB (or another
embedded graph backend) is qualified.

## Use the Compose MCP service (recommended)

From an [eshu-deploy](https://github.com/eshu-hq/eshu-deploy) checkout, start
the default Neo4j Compose stack (published pre-built images, binds
`127.0.0.1` by default; configure your host repository directory per the
[eshu-deploy Compose guide](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md)):

```bash
export ESHU_API_KEY="$(openssl rand -hex 24)"
docker compose -f compose/docker-compose.yaml up -d
```

To build the services from a local `eshu` checkout while developing Eshu,
configure your `eshu` checkout path per the
[eshu-deploy Compose guide](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md)
and use the source-build Neo4j Compose file instead:

```bash
export ESHU_API_KEY="$(openssl rand -hex 24)"
docker compose -f compose/docker-compose.neo4j.yml up -d --build
```

The MCP service listens on `http://localhost:8081`:

- `compose/docker-compose.yaml` runs `ghcr.io/eshu-hq/eshu-mcp:0.3.0`, serving
  Streamable HTTP at `http://localhost:8081/mcp` (228 tools, 3-tool router).
- `compose/docker-compose.neo4j.yml` builds `eshu/Dockerfile`, which currently
  embeds `eshu-mcp` `0.2.18` over legacy HTTP+SSE at
  `http://localhost:8081/sse` (180 tools, 2-tool router).

## Configure an MCP client

For the default Compose stack (`http://localhost:8081/mcp`), print a client
snippet with standalone [`eshu-cli`](https://github.com/eshu-hq/eshu-cli)
(`v0.2.3+`):

```bash
eshu mcp setup --hosted --platform claude --auth shared-key
```

Pass `claude`, `cursor`, `vscode`, `codex`, `antigravity` (alias `agy`), or
`generic` to `--platform`. Add the printed configuration to your MCP client and
restart it. See [Connect MCP](../mcp/index.md) for copy-paste configs for both
Streamable HTTP (`/mcp`) and source-build HTTP+SSE (`/sse`), as well as token
guidance for deployed endpoints.

## Attach to a running local `eshu-api` over HTTP

If you run `eshu-api` directly against Postgres and Neo4j (for example via
`eshu api start` or Docker Compose) and want a standalone local
`eshu-mcp-server` process pointed at it:

```bash
eshu mcp start --transport http --host 127.0.0.1 --port 8081 --core-base-url http://127.0.0.1:8080
```

Without `--workspace-root`, `eshu mcp start` execs the satellite
`eshu-mcp-server` directly against `--core-base-url` (default
`http://localhost:8080`). The legacy `--transport sse` value is accepted as an
alias for the HTTP transport.

## Workspace-local owner (unvalidated embedded NornicDB)

!!! warning "Not currently validated"
    The workspace-local owner (`eshu graph start` and `eshu mcp start
    --workspace-root`) relies on embedded NornicDB, which is not currently
    validated. Use the Docker Compose MCP service above for local development
    until an embedded graph backend is qualified.

The commands below document the workspace-local owner mechanics for
contributors testing or qualifying embedded storage:

```bash
eshu graph start --workspace-root /path/to/repo
eshu mcp start --workspace-root /path/to/repo
```

For stdio, `eshu mcp start --workspace-root` attaches to the running owner when
one exists. If no owner is running, it boots the `local_authoritative` profile
by default (embedded Postgres, embedded NornicDB, the reducer, and the
ingester). To boot the lighter Postgres-only owner instead — where graph-backed
questions return `unsupported_capability` — pass `--profile local_lightweight`
(or set `ESHU_QUERY_PROFILE=local_lightweight`):

```bash
eshu mcp start --workspace-root /path/to/repo --profile local_lightweight
```

If an owner is already running for the workspace, `eshu mcp start` attaches to it
and uses that owner's profile; `--profile` only applies when this command starts
the owner.

For an HTTP MCP endpoint backed by a Neo4j-configured workspace owner, use:

```bash
eshu mcp start --workspace-root /path/to/repo --transport http --host 127.0.0.1 --port 8081
```

That spawns a session `eshu-api` against Neo4j (`ESHU_GRAPH_BACKEND=neo4j`)
plus the satellite `eshu-mcp-server` at your host:port and waits on both
(Ctrl-C stops both); non-Neo4j local sessions are refused and should use Docker
Compose instead.

Local `eshu mcp start --transport http` inherits whatever credential the
running local owner is configured with (typically none, since local dev
usually has no `ESHU_API_KEY` set). An HTTP MCP server with no
resolvable credential source refuses to start unless
`ESHU_MCP_ALLOW_UNAUTHENTICATED=true` is set. When you bind a **loopback**
host — `--host 127.0.0.1` (as shown above), `::1`, `localhost`, or the local
owner-attached flow — the CLI sets that escape hatch for you. Binding a
non-loopback host (for example `--host 0.0.0.0`) does **not** get that default:
it must configure a real credential source or set
`ESHU_MCP_ALLOW_UNAUTHENTICATED` itself, so an accidentally exposed local
server fails closed. An explicit `ESHU_MCP_ALLOW_UNAUTHENTICATED` in your
environment always wins over the loopback default. The stdio path
(`eshu mcp start --workspace-root <repo>`) keeps its process/filesystem trust
boundary and is not gated by HTTP credential configuration. See
[Service Runtimes](../deployment/service-runtimes.md#mcp-http-transport-auth-breaking-change)
for the full deployment-facing contract.

## What to ask first

Start with concrete questions:

- "Find `process_payment`."
- "Who calls this function?"
- "Trace this service to its deployment manifests."
- "What infrastructure does this workload use?"

For more examples, see [Starter Prompts](../guides/starter-prompts.md).

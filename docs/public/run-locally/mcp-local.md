# Local MCP

MCP is how most AI assistants talk to Eshu. Choose the local mode that matches
your scope:

- **Zero-Docker embedded SQLite code-graph (`eshu local mcp`):** Best for
  single-machine coding-agent workflows on one repository or git worktree
  (symbols, callers/callees, call chains, `detect_changes` git-diff blast
  radius, `get_repo_map` hub/cluster summary, and dead-code candidates) with no
  Docker, Postgres, or Neo4j required.
- **Docker Compose MCP service (Neo4j + Postgres):** Best for org-wide,
  multi-repository, cloud/IaC, security, and full SDLC context (230 tools).
- The older workspace-local embedded owner (`eshu graph start` /
  workspace-local `eshu mcp start`) remains **not currently validated**.

## Zero-Docker local SQLite code-graph (`eshu local`)

Index the current repository or worktree into `${ESHU_HOME}/local/codegraph/`
(never inside the working tree; sibling worktrees are isolated by
`git --git-common-dir` + worktree root):

```bash
eshu local index --worktree /path/to/repo
```

Start the zero-Docker stdio MCP server (defaults to `core_router` tool surface,
`shape=structured` with no duplicate embedded resource block, `compact=true`,
hard `64 KiB` response byte budget, and automatic incremental refresh):

```bash
eshu local mcp --worktree /path/to/repo
```

`eshu local mcp` delegates stdio MCP serving to the standalone `eshu-mcp`
binary (`eshu-mcp --local-sqlite --transport stdio`), resolving `ESHU_MCP_BIN`
first and falling back to `eshu-mcp` or `eshu-mcp-server` on `PATH`. It forwards
the resolved worktree root, `--surface`, `--shape`, `--compact`, and
`--auto-index` flags and sets `ESHU_LOCAL_INDEXER_BIN` to the active `eshu`
executable when unset so `eshu-mcp` refreshes stale or missing SQLite indexes
automatically. You can also invoke `eshu-mcp` directly:

```bash
eshu-mcp --local-sqlite --transport stdio --worktree /path/to/repo
```

Install idempotent `post-commit` and `post-checkout` git hooks for background
O(changed files) refresh, and print ready-to-paste client configs for Claude
Code, Codex, or Antigravity:

```bash
eshu local hooks install --worktree /path/to/repo
eshu local hooks snippet --client claude --worktree /path/to/repo
eshu local hooks snippet --client codex --worktree /path/to/repo
eshu local hooks snippet --client antigravity --worktree /path/to/repo
```

Local SQLite mode emits honest truth labels: `truth.profile="local_lightweight"`,
`truth.backend` omitted (`data.store="sqlite"`), `exact` for fresh
parity-proven Go AST declarations, and `derived` for callers/callees/call
chains, `get_repo_map`, `detect_changes` blast radius, and non-Go lexical facts.
`find_dead_code` returns `exact` for a Go scope only when all six
[local exact certification](../reference/dead-code-language-maturity.md#local-exact-certification-local_lightweight)
clauses hold (`analysis.exactness_certified = true`); otherwise it returns
`derived` and lists each exactness blocker in `analysis.observed_blockers`. For full
multi-repo, cloud, Kubernetes, or security-posture graphs, use Docker Compose
with Neo4j below.

## Use the Compose MCP service (multi-repo / full SDLC)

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

- Both `compose/docker-compose.yaml` and `compose/docker-compose.neo4j.yml`
  run the pre-built `ghcr.io/eshu-hq/eshu-mcp:0.3.2` satellite image and serve
  Streamable HTTP at `http://localhost:8081/mcp` (230 tools, 3-tool router
  `find_tool`, `call_tool`, `batch_call_tools`), while also keeping legacy
  HTTP+SSE (`GET /sse` + `POST /mcp/message`) available for older clients.

## Configure an MCP client

For the default Compose stack (`http://localhost:8081/mcp`), print a client
snippet with standalone [`eshu-cli`](https://github.com/eshu-hq/eshu-cli)
(`v0.2.3+`):

```bash
eshu mcp setup --hosted --platform claude --auth shared-key
```

Pass `claude`, `cursor`, `vscode`, `codex`, `antigravity` (alias `agy`), or
`generic` to `--platform`. Add the printed configuration to your MCP client and
restart it. See [Connect MCP](../mcp/index.md) for copy-paste configs and token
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

## Workspace-local owner (unvalidated embedded backend)

!!! warning "Not currently validated"
    The workspace-local owner (`eshu graph start` and `eshu mcp start
    --workspace-root`) relies on an embedded graph backend, which is not currently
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
by default (embedded Postgres, an embedded graph backend, the reducer, and the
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
[Service Runtimes](../deployment/service-runtimes.md#core-runtime-map)
for the full deployment-facing contract.

## What to ask first

Start with concrete questions:

- "Find `process_payment`."
- "Who calls this function?"
- "Trace this service to its deployment manifests."
- "What infrastructure does this workload use?"

For more examples, see [Starter Prompts](../mcp/index.md#starter-prompts).

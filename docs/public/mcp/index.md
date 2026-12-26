<!-- docs-catalog
title: Connect MCP
description: Shows how to connect Eshu to Claude Code, Codex, Cursor, VS Code, Antigravity, or another MCP client, with copy-paste configs.
type: how-to
audience: practitioner
entrypoint: true
landing: false
-->

# Connect MCP

MCP (Model Context Protocol) is the assistant-facing path into Eshu. Use it
when Claude, Codex, Cursor, VS Code, Antigravity, or another MCP client needs
indexed code, dependency, supply-chain, deployment, and infrastructure context,
answered with evidence instead of guesses.

The verified core MCP catalog defines 219 read-only tools. The shipped
standalone `eshu-mcp` `v0.3.0` (`ghcr.io/eshu-hq/eshu-mcp:0.3.0`, used by both
the default `eshu-deploy` Compose stack `compose/docker-compose.yaml` and Helm
deployments) expands the registry to 228 tools (all 228 advertised by default,
or 224 when its opt-in `production` query profile is enabled to hide 4
experimental code-divergence tools), serves Streamable HTTP (`POST /mcp`,
`DELETE /mcp`), and adds `batch_call_tools` as a third router tool. When you
build the source-build Compose stack (`compose/docker-compose.neo4j.yml`) from
`eshu/Dockerfile`, its embedded `eshu-mcp` `0.2.18` binary serves 180 tools
over legacy HTTP+SSE (`GET /sse` and `POST /mcp/message`) with a 2-tool router
(`find_tool`, `call_tool`). The default tool surface is `full`.

## Ask by role

Point your assistant at Eshu and lead with the question your role actually has.
These map to the [tool families](../reference/mcp-reference.md) Eshu exposes.

| Role | Ask your assistant |
| --- | --- |
| Security / supply chain | "Use Eshu: which deployed images are affected by this advisory, and is the vulnerable code reachable?" |
| Software engineer | "Use Eshu to find this symbol and its callers across indexed repos." |
| Platform / SRE | "Use Eshu to trace this service to its Kubernetes and Terraform evidence." |
| Architect / tech lead | "Use Eshu to compose a re-platforming plan for this workload." |
| Engineering leadership | "Use Eshu to explain the blast radius of this change before it lands." |
| New engineer | "Use Eshu to explain this service with its source and deployment evidence." |

## Choose a connection shape

| Shape | Use it when | Endpoint |
| --- | --- | --- |
| Docker Compose HTTP service (recommended locally) | You want the supported local API, MCP, Postgres, and Neo4j stack. | `http://localhost:8081/mcp` on default `compose/docker-compose.yaml` (`eshu-mcp` `v0.3.0`), or `http://localhost:8081/sse` on source-build `compose/docker-compose.neo4j.yml` (embedded `0.2.18`) |
| Deployed HTTP service | You want assistants to query shared indexed state. | Deployed `mcp-server` runtime (`POST /mcp`) |
| Local service over stdio (unvalidated) | You are explicitly testing the unvalidated embedded NornicDB workspace owner. Use Docker Compose for routine local development instead. | `eshu mcp start --workspace-root <repo>` |
| Local service over HTTP (unvalidated owner) | You are testing a local HTTP URL backed by a Neo4j-configured workspace owner or running `eshu mcp start --transport http --core-base-url http://127.0.0.1:8080`. | `eshu mcp start --workspace-root <repo> --transport http --host 127.0.0.1 --port 8081` |

## Compose service (recommended locally)

From an [eshu-deploy](https://github.com/eshu-hq/eshu-deploy) checkout, start
the default pre-built Neo4j stack (binds host ports to `127.0.0.1` by default,
no `eshu` checkout or source build needed; set your host repository directory
per the [eshu-deploy Compose guide](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md)):

```bash
export ESHU_API_KEY="$(openssl rand -hex 24)"  # shared key for the API and MCP
docker compose -f compose/docker-compose.yaml up -d
```

To build containers from a local `eshu` checkout while developing Eshu,
configure your `eshu` checkout path per the
[eshu-deploy Compose guide](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md)
and run `docker compose -f compose/docker-compose.neo4j.yml up -d --build`.

The Compose API listens on `http://localhost:8080` by default. The Compose MCP
service listens on `http://localhost:8081` by default. Point MCP clients at the
MCP service, not the API service. The local stack is for development only; see
[First successful run](../getting-started/first-successful-run.md#run-with-local-compose).

## Local service (unvalidated embedded NornicDB)

!!! warning "Embedded local mode is not currently validated"
    Workspace-local service mode (`eshu mcp start --workspace-root`) runs
    embedded PostgreSQL 18.6.1 and embedded NornicDB, which is not currently
    validated. Use the Docker Compose service above for local development until
    an embedded graph backend is qualified.

If an existing workspace still has a PostgreSQL 16 data directory from an
earlier build, startup fails closed and prints manual reset instructions.

```bash
eshu mcp start --workspace-root /path/to/repo
```

For an HTTP endpoint backed by the same local owner (requires a Neo4j-backed
session):

```bash
eshu mcp start --workspace-root /path/to/repo --transport http --host 127.0.0.1 --port 8081
```

See [Local MCP](../run-locally/mcp-local.md) for local owner and Compose
details.

## Copy-paste client configs

These configs connect to the default local Compose MCP service
(`compose/docker-compose.yaml`, running `ghcr.io/eshu-hq/eshu-mcp:0.3.0`) over
Streamable HTTP at `http://localhost:8081/mcp`, sending `ESHU_API_KEY` as a
bearer token. For a deployed service, swap in its URL and a personal token
(`ESHU_MCP_TOKEN`); see
[MCP Client Authentication](../operate/mcp-client-auth.md).

**Claude Code**

```bash
claude mcp add --transport http eshu http://localhost:8081/mcp \
  --header "Authorization: Bearer $ESHU_API_KEY"
```

**Cursor** (`.cursor/mcp.json` in the project, or `~/.cursor/mcp.json`)

```json
{
  "mcpServers": {
    "eshu": {
      "url": "http://localhost:8081/mcp",
      "headers": { "Authorization": "Bearer ${env:ESHU_API_KEY}" }
    }
  }
}
```

**VS Code** (`.vscode/mcp.json`)

```json
{
  "inputs": [
    { "type": "promptString", "id": "eshu-api-key", "description": "Eshu API key", "password": true }
  ],
  "servers": {
    "eshu": {
      "type": "http",
      "url": "http://localhost:8081/mcp",
      "headers": { "Authorization": "Bearer ${input:eshu-api-key}" }
    }
  }
}
```

**Antigravity** (`~/.gemini/antigravity/mcp_config.json`, opened from the MCP
servers panel's raw config view)

```json
{
  "mcpServers": {
    "eshu": {
      "serverUrl": "http://localhost:8081/mcp",
      "headers": { "Authorization": "Bearer ${env:ESHU_API_KEY}" }
    }
  }
}
```

Standalone [`eshu-cli`](https://github.com/eshu-hq/eshu-cli) `v0.2.3+`
generates the native Antigravity config
(`~/.gemini/antigravity/mcp_config.json` with
`"serverUrl": "http://localhost:8081/mcp"`) via
`eshu mcp setup --platform antigravity --hosted` (alias `agy`).

> **Using the source-build Compose stack (`compose/docker-compose.neo4j.yml`)?**
> `eshu/Dockerfile` currently embeds `eshu-mcp` `0.2.18`, which serves legacy
> HTTP+SSE at `http://localhost:8081/sse` (`GET /sse` + `POST /mcp/message`)
> with 180 tools and the 2-tool router (`find_tool`, `call_tool`). For that
> stack, switch `--transport http` / `"type": "http"` to `sse` and `/mcp` to
> `/sse` in Claude Code, Cursor, and VS Code; for Antigravity (which does not
> support `/sse`), bridge it over stdio with `mcp-remote`:
>
> ```json
> {
>   "mcpServers": {
>     "eshu": {
>       "command": "npx",
>       "args": ["-y", "mcp-remote", "http://localhost:8081/sse", "--header", "Authorization: Bearer ${ESHU_MCP_TOKEN}"]
>     }
>   }
> }
> ```

Restart or reload the client after you change its config, then ask it to list
the indexed repositories.

## Client setup

Print a client snippet with standalone `eshu-cli` (`v0.2.3+`):

```bash
eshu mcp setup --platform claude   # or cursor, vscode, codex, antigravity (alias: agy), generic
```

By default the command prints a local stdio config snippet. Pass `--hosted` for
hosted Streamable HTTP (`http://localhost:8081/mcp`, or `--platform antigravity
--hosted` to emit `"serverUrl": "http://localhost:8081/mcp"` for
`~/.gemini/antigravity/mcp_config.json`), and pass `--write` to merge it into
the client's config file instead. To list the tools advertised by a
remote MCP server, run `eshu mcp tools`. After updating your MCP client config,
restart the client so it reloads the server entry.

The default tool surface is `full`. To reduce client tool-list context size,
set `ESHU_MCP_TOOL_SURFACE=router` (advertises the 2 router tools `find_tool`
and `call_tool` in embedded `0.2.18` and core's env registry; standalone
`eshu-mcp` `v0.3.0` adds `batch_call_tools` as a 3rd router tool) or
`core_router` (10 core tools
plus the router tools). See [Tool Surface](../reference/mcp-reference.md#tool-surface).

For Claude Code and Codex the snippet asks for the one-copy `structured` result
shape: `?shape=structured` on a hosted URL, or an `ESHU_MCP_RESULT_SHAPE`
environment entry on the local stdio server. Without it, each tool result
carries its payload twice (the default `dual` shape), which costs those clients
extra context. Cursor, VS Code, and generic clients stay on `dual`. Remove the
parameter or the environment entry to go back. See
[MCP Result Shape](../reference/mcp-reference.md#mcp-result-shape).

For a deployed HTTP endpoint, keep the bearer token out of committed docs and
shell history when possible. Set `ESHU_MCP_URL` to the deployed `mcp-server`
URL and `ESHU_MCP_TOKEN` to the token issued for that endpoint.

With standalone `eshu-cli` `v0.2.3+`, `eshu mcp setup --hosted --platform <client>`
defaults to Streamable HTTP at `http://localhost:8081/mcp` (matching the
default pre-built `compose/docker-compose.yaml` stack; override with
`--service-url` for a remote deployment), detects whether your deployment uses
per-user tokens or SSO, and prints the matching env-var-reference snippet for
Claude Code, Cursor, VS Code, Codex, Antigravity (`antigravity` or `agy`), or a
generic client — never a raw secret, and never one interpolated into a CLI
argument. Use the `/sse` note above only when connecting to the source-build
`compose/docker-compose.neo4j.yml` stack's embedded `eshu-mcp` `0.2.18`, and
see [MCP Client Authentication](../operate/mcp-client-auth.md) for the full
posture model and per-client shapes. The manual commands below remain for
clients or scripts that call `claude mcp add` / `codex mcp add` directly.

> **Note:** HTTP transport requires configured credentials. All MCP HTTP
> transport routes (`initialize`, `tools/list`, `ping`, and `GET /sse`) use the
> same credential middleware as the HTTP API, and SSE sessions are bound to the
> credential that opened them. A hosted HTTP MCP server refuses to start unless
> `ESHU_API_KEY`, a scoped-token file, or an IdP bearer resolver is configured,
> and rejects unauthenticated requests with `401`. Local `stdio` sessions do not
> require HTTP credentials. See
> [Service Runtimes](../deployment/service-runtimes.md#mcp-http-transport-auth-breaking-change)
> for the full contract and escape hatch.

To use the one-copy shape with the manual commands below, end `ESHU_MCP_URL`
with `?shape=structured`.

Claude Code can add the deployed Eshu MCP server with:

```bash
claude mcp add --scope user --transport http eshu "$ESHU_MCP_URL" --header "Authorization: Bearer $ESHU_MCP_TOKEN"
```

> **Warning:** Bearer token exposure. Claude Code stores the header in its MCP
> configuration, and this one-liner expands the bearer token into a CLI argument
> while the command runs. Use it from a trusted shell on a trusted machine, and
> prefer a client-managed secret or environment-backed header mechanism when
> your Claude Code version supports one.

Codex can add the deployed Eshu MCP server with:

```bash
codex mcp add eshu --url "$ESHU_MCP_URL" --bearer-token-env-var ESHU_MCP_TOKEN
```

Codex stores the environment variable name, not the token value. Make sure
`ESHU_MCP_TOKEN` is exported in the shell or launch environment before starting
Codex.

## Result shape

Every `tools/call` result uses either `dual` (the default: summary text, an
embedded resource copy, and `structuredContent`) or `structured` (one copy:
summary text plus `structuredContent`, with no embedded resource). `structured`
cuts wire payload size roughly in half for clients that read `structuredContent`
directly without changing the 64 KiB server response budget.

- `eshu mcp setup --platform claude` and `--platform codex` opt into
  `structured` automatically (`?shape=structured` for hosted HTTP,
  `ESHU_MCP_RESULT_SHAPE=structured` for local stdio). `cursor`, `vscode`, and
  `generic` stay on `dual`.
- To opt in manually, add `?shape=structured` to `GET /sse` or
  `POST /mcp/message`, or set `ESHU_MCP_RESULT_SHAPE=structured` on the server
  process or stdio entry. Remove the parameter or set `dual` to revert.

See [MCP Result Shape](../reference/mcp-reference.md#mcp-result-shape) for exact
wire envelopes, precedence rules, and response-budget fallback behavior.

## Ask a first question

- "Use Eshu to find this symbol and its callers."
- "Use Eshu to trace this service to its Kubernetes and Terraform evidence."
- "Use Eshu to find which deployed images contain this vulnerable package."
- "Use Eshu to explain the blast radius of this change."
- "Use Eshu to list the indexed repositories."

Read [Starter Prompts](../guides/starter-prompts.md) for role-based prompts,
[MCP Guide](../guides/mcp-guide.md) for usage patterns, and
[MCP Reference](../reference/mcp-reference.md) for exact tool contracts.

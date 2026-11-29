<!-- docs-catalog
title: Connect MCP
description: Shows how to connect Eshu to Codex, Claude, Cursor, VS Code, or another MCP client.
type: how-to
audience: practitioner
entrypoint: true
landing: false
-->

# Connect MCP

MCP is the assistant-facing path into Eshu. Use it when Claude, Codex, Cursor,
VS Code, or another MCP client needs indexed code, dependency, supply-chain,
deployment, and infrastructure context — answered with evidence instead of
guesses.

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
| Local service over stdio | You are using one workspace-local Eshu service. | `eshu mcp start --workspace-root <repo>` |
| Local service over HTTP | You need a local URL backed by the same workspace owner. | `eshu mcp start --workspace-root <repo> --transport http --host 127.0.0.1 --port 8081` |
| Docker Compose HTTP service | You want the full local API and MCP stack. | `http://localhost:8081` by default |
| Deployed HTTP service | You want assistants to query shared indexed state. | Deployed `mcp-server` runtime |

## Local service

```bash
eshu mcp start --workspace-root /path/to/repo
```

For an HTTP endpoint backed by the same local owner:

```bash
eshu mcp start --workspace-root /path/to/repo --transport http --host 127.0.0.1 --port 8081
```

See [Local MCP](../run-locally/mcp-local.md) for local owner and Compose
details.

## Compose service

From an [eshu-deploy](https://github.com/eshu-hq/eshu-deploy) checkout:

```bash
docker compose up -d
```

The Compose API listens on `http://localhost:8080` by default. The Compose MCP
service listens on `http://localhost:8081` by default. Point MCP clients at the
MCP service, not the API service.

## Client setup

Print the local stdio client snippet with:

```bash
eshu mcp setup --platform claude   # or cursor, vscode, codex
```

The command prints a config snippet; it does not edit client files for you.
After updating your MCP client config, restart the client so it reloads the
server entry.

To reduce client tool-list context size, you can set `ESHU_MCP_TOOL_SURFACE=router`
(advertises `find_tool` and `call_tool` only) or `core_router` (10 core tools plus
the router). See [Tool Surface](../reference/mcp-reference.md#tool-surface).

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

**Prefer `eshu mcp setup --hosted --platform <client>`** over the manual
one-liners below: it detects whether your deployment uses per-user tokens or
SSO and prints the matching env-var-reference snippet for Claude Code,
Cursor, VS Code, Codex, or a generic client — never a raw secret, and never
one interpolated into a CLI argument. See [MCP Client
Authentication](../operate/mcp-client-auth.md) for the full posture model and
per-client shapes. The manual commands below remain for clients or scripts
that call `claude mcp add` / `codex mcp add` directly.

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
directly without changing the 256 KiB server response budget.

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

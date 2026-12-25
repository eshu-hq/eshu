<!-- docs-catalog
title: Choose your first successful run
description: Gets a new reader to one working runtime, one indexed repository, and one useful answer.
type: how-to
audience: new-user
time: Varies with repository size
entrypoint: true
landing: false
-->

# Choose your first successful run

Use this guide to reach one useful answer from one indexed repository with the
runtime you already have or plan to start.
`eshu first-run` detects a reachable API, local binaries, or Docker Compose. It
verifies the runtime without starting one, indexes the target or reuses a
drained index, waits for indexing completeness, and runs a bounded query. Pass
`--no-start` if you want verify-only mode recorded in failure hints.

## Before you begin

Want to try Eshu first with zero credentials on a seeded synthetic organization?
Run `eshu demo up` (available in pinned `v0.0.3-pre-release-21` pending
[#13290](https://github.com/eshu-hq/eshu/issues/13290)) using
[Demo Mode](demo-mode.md) instead.

Choose the path that matches the service you will use:

| Path | Choose it when |
| --- | --- |
| [Local Compose](#run-with-local-compose) | You want the full API, Console, and MCP stack in containers via `eshu-deploy`. |
| [Local binaries](#run-with-local-binaries) | You are developing from a checkout and want to query its workspace-local owner through MCP. |
| [Hosted service](#connect-to-a-hosted-service) | An operator already runs Eshu for you. |

Health only proves that a process is alive. The selected path is complete when
the index is ready and a bounded query returns. See [Health checks](../operate/health-checks.md)
for the distinction between `/healthz`, `/readyz`, and indexing readiness.

## Run with local Compose

The [Local Compose first run](../tutorials/first-successful-run.md) tutorial
walks through this path step by step, including the readiness signals to check
before you index again.

You need two checkouts: [eshu-deploy](https://github.com/eshu-hq/eshu-deploy)
holds the Compose files under `compose/`, and
[eshu](https://github.com/eshu-hq/eshu) holds the `Dockerfile` the images build
from. `ESHU_FILESYSTEM_HOST_ROOT` must be an absolute path (no `~`, and avoid
macOS `/tmp`), and each repository under it needs its `.git` directory.

!!! warning "Local development only"
    The default Compose stack publishes its ports on all interfaces with
    placeholder passwords and a publicly known encryption key. Don't run it on
    a shared or untrusted network.

From your `eshu-deploy` checkout (cloned alongside `eshu`, or with the `eshu`
checkout path set in `.env` per the
[eshu-deploy Compose guide](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md)):

```bash
export COMPOSE_FILE=compose/docker-compose.yaml   # lets the bare commands below find the stack
export ESHU_FILESYSTEM_HOST_ROOT="$HOME/src"
export ESHU_REPOSITORY_RULES_JSON='{"exact":["payments-api"]}'
export ESHU_API_KEY="$(openssl rand -hex 24)"
docker compose up -d --build
# Optional: re-index one path with the core binary. The one-shot bootstrap
# already indexes the repositories selected above.
docker compose exec eshu eshu index /data/repos/payments-api
```

Replace `$HOME/src` and `payments-api` with your own values.
The HTTP API listens on `http://localhost:8080` and the MCP server on
`http://localhost:8081`. The API can become healthy while the one-shot
bootstrap is still indexing, so check readiness before you ask questions:

```bash
curl -sf -H "Authorization: Bearer $ESHU_API_KEY" http://localhost:8080/api/v0/index-status
```

The core `eshu` container ships only the admin, graph, `index`, and `mcp start`
commands. For `eshu list`, `eshu stats`, and `eshu index-status` from your
host, install standalone [`eshu-cli`](https://github.com/eshu-hq/eshu-cli#install).
`eshu first-run`, `eshu hosted-setup`, and `eshu evidence` are currently
available only in the pinned `v0.0.3-pre-release-21` release, pending
[#13290](https://github.com/eshu-hq/eshu/issues/13290).

## Run with local binaries

!!! note "Known issue"
    On current `main`, `eshu mcp start` and `eshu graph start` fail during
    local bootstrap because a migration needs Postgres 18 and the embedded
    local Postgres is version 16
    ([#13281](https://github.com/eshu-hq/eshu/issues/13281)). Use the Compose
    path until that issue closes.

Install the local commands and put them on `PATH`. You need Go 1.26.x and a C
compiler for CGO (Xcode Command Line Tools or `build-essential`):

```bash
./scripts/install-local-binaries.sh
export PATH="$(go env GOPATH)/bin:$PATH"
```

Generate an MCP client configuration for the local stdio process using
standalone [eshu-cli](https://github.com/eshu-hq/eshu-cli) (pass `claude`,
`cursor`, `vscode`, or `codex` to `--platform`):

```bash
eshu mcp setup --platform claude   # or cursor, vscode, codex
```

Apply the printed configuration. Open the target repository as your client
workspace before restarting; the generated `eshu mcp start` command uses the
client process's working directory to select the workspace. It starts or
attaches to that workspace's local owner, which provides embedded storage,
ingestion, and reduction for single-workspace development without a separate
HTTP API process.

Ask your assistant to use Eshu and list the indexed repositories for the current
workspace. The API-backed `eshu first-run`, `eshu list`, and `eshu stats`
commands do not attach to this owner. Use the [Local Compose](#run-with-local-compose)
path when you need the exact `first-run` workflow or other HTTP API commands.

See [Local binaries](../run-locally/local-binaries.md) for runtime ownership,
ports, and recovery details.

## Connect to a hosted service

1. Get the HTTPS endpoint and bearer token from the service operator, then keep
   the token in the environment rather than a shell history or config file:

   ```bash
   export ESHU_SERVICE_URL="https://eshu.example.com"
   export ESHU_API_KEY="<token>"
   ```

2. Verify health, readiness, indexed scope, MCP visibility, and one bounded
   query (pass `claude`, `cursor`, `vscode`, or `codex` to `--platform`):

   ```bash
   eshu hosted-setup --platform claude --repository payments-api
   ```

   Add `--json` for the canonical scripting envelope. `hosted-setup` is
   currently available only in the pinned `v0.0.3-pre-release-21` release,
   pending [#13290](https://github.com/eshu-hq/eshu/issues/13290).
3. Query the hosted service through the same remote settings with standalone
   [`eshu-cli`](https://github.com/eshu-hq/eshu-cli#install):

   ```bash
   eshu list
   eshu stats payments-api
   ```

See [Hosted onboarding](../deployment/hosted-onboarding.md) for team repository
rules and operator handoff.

## Connect an assistant for the selected runtime

Follow only the instruction for the path you chose.

### Local Compose

The core `eshu` container no longer ships `eshu mcp setup`. Paste a ready-made
client config for Claude Code, Cursor, VS Code, or Antigravity from
[Connect MCP](../mcp/index.md#copy-paste-client-configs), and restart the client
with `ESHU_API_KEY` in its environment before asking a question. The Claude
Code, Cursor, and VS Code snippets point at `http://localhost:8081/sse` for the
embedded `eshu-mcp` `0.2.18` Compose stack (Streamable HTTP `POST /mcp` ships
in standalone `eshu-mcp` `v0.3.0`, `ghcr.io/eshu-hq/eshu-mcp:0.3.0`).
Antigravity doesn't support `/sse`, so its snippet
uses the `mcp-remote` stdio bridge.

### Local binaries

Keep the client configuration generated in the local-binary steps above. Do not use an HTTP setup command for the local stdio owner.

### Hosted service

Hosted readers: use the MCP snippet emitted by `eshu hosted-setup` in the
hosted steps above. Do not rerun either local setup command.

After you apply the configuration for your path, ask a narrow question that
requests its evidence:

```text
Use Eshu. List the indexed repositories, then explain what Eshu knows about
payments-api. Include the files and symbols that support the answer.
```

The answer should name the indexed repository and cite concrete graph or
content evidence. Verify it with the surface for your selected runtime:

- For local binaries, ask your assistant to call `get_index_status` with `{}`, then call
  `list_indexed_repositories` with `{"limit": 25, "offset": 0}`. Continue when
  the status is `healthy` and the bounded page includes the target repository.
- For Local Compose, rerun the `curl` index-status check above, then run
  `eshu list` with standalone `eshu-cli` (the default `ESHU_SERVICE_URL` is
  `http://localhost:8080`).
- For a hosted service, rerun `eshu list` with standalone `eshu-cli`; the
  exported `ESHU_SERVICE_URL` and `ESHU_API_KEY` select that service. The
  pinned `v0.0.3-pre-release-21` release also offers `eshu hosted-setup
  --platform <client> --repository payments-api`
  ([#13290](https://github.com/eshu-hq/eshu/issues/13290)).

If local status is `progressing`, follow its reasons and wait for it to drain.
If it is `degraded` or `stalled`, use the diagnostics below before asking
again.

## Troubleshoot a failed run

[Troubleshooting](../operate/troubleshooting.md) covers each symptom. The
common first-run failures are:

- `eshu` or a helper binary is missing:
  [Install and PATH](../operate/troubleshooting.md#install-and-path).
- Compose cannot see the repository:
  [Compose mount problems](../operate/troubleshooting.md#compose-mount-problems).
  Pass the managed `local_path` from `eshu list` to `eshu index`.
- The API returns 401 or 403:
  [API or MCP auth errors](../operate/troubleshooting.md#api-or-mcp-auth-errors).
- Health is green but the repository is missing or stale:
  [Health green, answers stale](../operate/troubleshooting.md#health-green-answers-stale).

For local binaries, reapply `eshu mcp setup --platform <client>`, restart your
client in the target workspace, then call `get_index_status` and a bounded
`list_indexed_repositories` again. See also the [MCP guide](../guides/mcp-guide.md)
and [Index repositories](../use/index-repositories.md).

## Prove the stack is working with an evidence bundle

Export a live evidence bundle when you need stack-wide repository, queue, and
provider state beyond the first bounded answer. `eshu evidence` is currently
available only in the pinned `v0.0.3-pre-release-21` release, pending
[#13290](https://github.com/eshu-hq/eshu/issues/13290):

```bash
eshu evidence bundle export --live --out evidence-bundle.json
eshu evidence bundle validate --from evidence-bundle.json
```

The live export reads status endpoints, so it cannot be combined with
`--scope`. Treat its redaction result as a screen for known private-data shapes,
not a guarantee that a bundle is safe to publish. Review the file before you
share it. See [Evidence bundles](../reference/evidence-bundle.md) for field and
truth-label details.

## Clean up

If this guide had you start Compose, run `docker compose down`. Closing your
MCP client ends the stdio session created by the local-binary path. Leave a
hosted service or a runtime that was already running alone.

## Continue from here

- [Ask code questions](../use/code-questions.md)
- [Trace infrastructure](../use/trace-infrastructure.md)
- [Connect MCP](../mcp/index.md)

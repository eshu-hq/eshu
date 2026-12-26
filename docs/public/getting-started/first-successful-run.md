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
Install standalone [`eshu-cli`](https://github.com/eshu-hq/eshu-cli) (`v0.2.3+`)
and run `eshu demo up` using [Demo Mode](demo-mode.md) instead.

Choose the path that matches the service you will use:

| Path | Choose it when |
| --- | --- |
| [Local Compose](#run-with-local-compose) | You want the supported local path: full API, Console, MCP, Postgres, and Neo4j stack in containers via `eshu-deploy` (pre-built images or local source build). |
| [Hosted service](#connect-to-a-hosted-service) | An operator already runs Eshu for you. |
| [Local binaries (unvalidated)](#run-with-local-binaries) | You are explicitly testing or qualifying the unvalidated embedded NornicDB workspace owner (`eshu graph start`). Use Local Compose for routine local development instead. |

Health only proves that a process is alive. The selected path is complete when
the index is ready and a bounded query returns. See [Health checks](../operate/health-checks.md)
for the distinction between `/healthz`, `/readyz`, and indexing readiness.

## Run with local Compose

The [Local Compose first run](../tutorials/first-successful-run.md) tutorial
walks through this path step by step, including the readiness signals to check
before you index again.

The default stack (`compose/docker-compose.yaml` in
[eshu-deploy](https://github.com/eshu-hq/eshu-deploy)) runs **Neo4j**,
Postgres, and published pre-built images (`ghcr.io/eshu-hq/eshu:0.1.0`,
`ghcr.io/eshu-hq/eshu-api:0.7.0`, `ghcr.io/eshu-hq/eshu-mcp:0.3.0`), so you
only need an `eshu-deploy` checkout and no source build.
`ESHU_FILESYSTEM_HOST_ROOT` must be an absolute path (no `~`, and avoid
macOS `/tmp`), and each repository under it needs its `.git` directory.

!!! warning "Local development only"
    The Compose stacks use placeholder passwords and a publicly known
    encryption key (the default `compose/docker-compose.yaml` binds host ports
    to `127.0.0.1`, while `compose/docker-compose.neo4j.yml` publishes on all
    interfaces). Don't run them on a shared or untrusted network.

From your `eshu-deploy` checkout:

```bash
export COMPOSE_FILE=compose/docker-compose.yaml   # lets the bare commands below find the stack
export ESHU_FILESYSTEM_HOST_ROOT="$HOME/src"
export ESHU_REPOSITORY_RULES_JSON='{"exact":["payments-api"]}'
export ESHU_API_KEY="$(openssl rand -hex 24)"
docker compose up -d
```

If you are developing Eshu itself and want containers built from your local
`eshu` checkout, set `COMPOSE_FILE=compose/docker-compose.neo4j.yml`, configure
your `eshu` checkout path per the
[eshu-deploy Compose guide](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md),
and run `docker compose up -d --build`.

Replace `$HOME/src` and `payments-api` with your own values. The one-shot
`bootstrap-index` container automatically indexes the repositories selected by
`ESHU_REPOSITORY_RULES_JSON`. The HTTP API listens on `http://localhost:8080`
and the MCP server on `http://localhost:8081`. The API can become healthy while
bootstrap is still indexing, so check readiness before you ask questions:

```bash
curl -sf -H "Authorization: Bearer $ESHU_API_KEY" http://localhost:8080/api/v0/index-status
```

For `eshu list`, `eshu stats`, `eshu index-status`, `eshu demo`,
`eshu mcp setup`, `eshu first-run`, `eshu hosted-setup`, and `eshu evidence`
from your host, install standalone
[`eshu-cli`](https://github.com/eshu-hq/eshu-cli#install) (`v0.2.3+`). To
trigger another repository scan from your host shell after bootstrap completes,
see [Host CLI into Compose stores](../use/index-repositories.md#host-cli-into-compose-stores).

## Run with local binaries

!!! warning "Unvalidated embedded local mode — use Local Compose for now"
    Local binary mode (`eshu graph start` and workspace-local `eshu mcp start`)
    runs embedded PostgreSQL 18.6.1 and embedded NornicDB inside the workspace
    owner. Embedded NornicDB is **not currently validated**, so use
    [Local Compose](#run-with-local-compose) with Neo4j for routine local
    development until an embedded graph backend is qualified.

If you are explicitly testing or qualifying embedded local mode (note that an
existing workspace with a PostgreSQL 16 data directory from an earlier build
fails closed and prints manual reset instructions):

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

   Add `--json` for the canonical scripting envelope. `eshu hosted-setup` ships
   in standalone [`eshu-cli`](https://github.com/eshu-hq/eshu-cli#install)
   (`v0.2.3+`).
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

Generate a client snippet with standalone `eshu-cli` (`v0.2.3+`) using
`eshu mcp setup --hosted --platform <client> --auth shared-key`, or paste a
ready-made config for Claude Code, Cursor, VS Code, or Antigravity from
[Connect MCP](../mcp/index.md#copy-paste-client-configs), and restart the client
with `ESHU_API_KEY` in its environment before asking a question. The default
Compose stack (`compose/docker-compose.yaml`) runs published
`ghcr.io/eshu-hq/eshu-mcp:0.3.0` over Streamable HTTP at
`http://localhost:8081/mcp`. If you run the source-build stack
(`compose/docker-compose.neo4j.yml`), its `eshu/Dockerfile` embeds `eshu-mcp`
`0.2.18` over legacy HTTP+SSE at `http://localhost:8081/sse` (and Antigravity
needs the `mcp-remote` bridge).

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
  exported `ESHU_SERVICE_URL` and `ESHU_API_KEY` select that service. You can
  also run `eshu hosted-setup --platform <client> --repository payments-api`
  with standalone `eshu-cli` (`v0.2.3+`).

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

Export a live evidence bundle with standalone
[`eshu-cli`](https://github.com/eshu-hq/eshu-cli#install) (`v0.2.3+`) when you
need stack-wide repository, queue, and provider state beyond the first bounded
answer:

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

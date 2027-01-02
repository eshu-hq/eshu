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
and run `eshu demo up` using
[First Five Questions & Demo Mode](first-five-questions.md) instead.

Choose the path that matches the service you will use:

| Path | Choose it when |
| --- | --- |
| [Local Compose](#run-with-local-compose) | You want the supported local path: full API, Console, MCP, Postgres, and Neo4j stack in containers via `eshu-deploy` (pre-built images or local source build). |
| [Hosted service](#connect-to-a-hosted-service) | An operator already runs Eshu for you. |
| [Local binaries (unvalidated)](#run-with-local-binaries) | You are explicitly testing or qualifying the unvalidated embedded workspace owner (`eshu graph start`). Use Local Compose for routine local development instead. |

Indexing time varies with repository size, enabled indexing features, and the
local machine. Health only proves that a process is alive; the selected path is
complete when the index is ready and a bounded query returns. See
[Health checks](../operate/health-checks.md) for the distinction between
`/healthz`, `/readyz`, and indexing readiness.

## Run with local Compose

Prerequisites:

- Docker with Compose v2.
- A local [eshu-deploy](https://github.com/eshu-hq/eshu-deploy) checkout
  (which holds the Compose files under `compose/`).
- A Git repository to index (for example `$HOME/src/payments-api` or
  `$HOME/src/eshu`) under an absolute parent path (no `~`, and avoid macOS
  `/tmp`). Each repository needs its `.git` directory.
- Standalone [`eshu-cli`](https://github.com/eshu-hq/eshu-cli#install)
  (`v0.2.3+`) on `PATH` for host commands (`eshu list`, `eshu stats`,
  `eshu index-status`, `eshu workspace status`, `eshu first-run`, `eshu demo`,
  `eshu mcp setup`, `eshu hosted-setup`, `eshu evidence`).

The default stack (`compose/docker-compose.yaml` in `eshu-deploy`) runs
**Neo4j**, Postgres, and published pre-built images
(`ghcr.io/eshu-hq/eshu:0.1.1`, `ghcr.io/eshu-hq/eshu-api:0.7.0`,
`ghcr.io/eshu-hq/eshu-mcp:0.3.2`), so no source build is required.

!!! warning "Local development only"
    The Compose stacks use placeholder passwords and a publicly known
    encryption key (`compose/docker-compose.yaml` binds host ports to
    `127.0.0.1`, while `compose/docker-compose.neo4j.yml` publishes on all
    interfaces). Don't run them on a shared or untrusted network.

### 1. Start the Compose stack

From your `eshu-deploy` checkout, expose the parent directory containing the
repository you want to index, select it by directory name, and start the stack:

```bash
export COMPOSE_FILE=compose/docker-compose.yaml   # lets the bare commands below find the stack
export ESHU_FILESYSTEM_HOST_ROOT="$HOME/src"
export ESHU_REPOSITORY_RULES_JSON='{"exact":["payments-api"]}'
export ESHU_API_KEY="$(openssl rand -hex 24)"
docker compose up -d
```

To build containers from a local `eshu` checkout while developing Eshu itself,
configure your `eshu` checkout path per the
[eshu-deploy Compose guide](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md),
set `COMPOSE_FILE=compose/docker-compose.neo4j.yml`, and run
`docker compose up -d --build`.

Replace `$HOME/src` and `payments-api` with your own parent directory and
checkout directory name. The one-shot `bootstrap-index` container automatically
indexes the repositories selected by `ESHU_REPOSITORY_RULES_JSON`. The HTTP API
listens on `http://localhost:8080` and the MCP server on `http://localhost:8081`.

### 2. Wait for indexing completeness and verify

The API can become healthy while `bootstrap-index` is still indexing. Confirm
bootstrap exited cleanly and the index drained before asking questions:

```bash
docker compose ps --all bootstrap-index
curl -sf -H "Authorization: Bearer $ESHU_API_KEY" http://localhost:8080/api/v0/index-status
eshu workspace status
eshu list
```

Continue when `bootstrap-index` shows `Exited (0)`, `eshu workspace status`
reports healthy state with no outstanding queue work, a completed or active
generation, and no failed or dead-letter stage or domain work, and `eshu list`
includes your repository with `local_path` set to `/data/repos/<repo-name>`.

Run the guided check and bounded read confirmation from the same host shell:

```bash
eshu first-run /data/repos/payments-api
eshu index-status
eshu list
eshu stats payments-api
```

`eshu first-run` verifies the running Compose API without starting a second
stack, waits for indexing completeness, and reports success only after its
bounded repository-list query returns. To trigger another repository scan from
your host shell after bootstrap completes, see
[Host CLI into Compose stores](../use/index-repositories.md#host-cli-into-compose-stores).

## Run with local binaries

!!! warning "Unvalidated embedded local mode — use Local Compose for now"
    Local binary mode (`eshu graph start` and workspace-local `eshu mcp start`)
    runs embedded PostgreSQL 18.6.1 and an embedded graph backend inside the workspace
    owner. That embedded backend is **not currently validated**, so use
    [Local Compose](#run-with-local-compose) with Neo4j for routine local
    development until an embedded graph backend is qualified.

If you are explicitly testing or qualifying embedded local mode (an existing
workspace with a PostgreSQL 16 data directory from an earlier build fails
closed and prints manual reset instructions):

1. Install the local commands (requires Go 1.26.x; core binaries and satellites are pure Go, so no C compiler is required):

   ```bash
   ./scripts/install-local-binaries.sh
   export PATH="$(go env GOPATH)/bin:$PATH"
   ```

2. Generate an MCP client configuration for the local stdio process using
   standalone `eshu-cli` (`claude`, `cursor`, `vscode`, or `codex`):

   ```bash
   eshu mcp setup --platform claude
   ```

3. Apply the printed configuration and open the target repository as your
   client workspace before restarting. `eshu mcp start` uses the client
   process's working directory to start or attach to that workspace's local
   owner (embedded storage, ingestion, and reduction without a separate HTTP
   API process).

API-backed `eshu first-run`, `eshu list`, and `eshu stats` commands do not
attach to this owner; use [Local Compose](#run-with-local-compose) when you
need HTTP API commands. See [Run locally](../run-locally/index.md) for runtime
ownership, ports, and recovery details.

## Connect to a hosted service

1. Get the HTTPS endpoint and bearer token from the service operator and keep
   the token in the environment rather than shell history or config files:

   ```bash
   export ESHU_SERVICE_URL="https://eshu.example.com"
   export ESHU_API_KEY="<token>"
   ```

2. Verify health, readiness, indexed scope, MCP visibility, and one bounded
   query (pass `claude`, `cursor`, `vscode`, or `codex` to `--platform`):

   ```bash
   eshu hosted-setup --platform claude --repository payments-api
   ```

   Add `--json` for the canonical scripting envelope.
3. Query the hosted service through the same remote settings with standalone
   `eshu-cli`:

   ```bash
   eshu list
   eshu stats payments-api
   ```

See [Hosted onboarding](../operate/hosted-operations-runbook.md#team-onboarding-eshu-hosted-onboard) for team repository
rules and operator handoff.

## Connect an assistant for the selected runtime

Follow only the instruction for the path you chose:

- **Local Compose**: Generate a snippet with
  `eshu mcp setup --hosted --platform <client> --auth shared-key`, or copy a
  ready-made config from [Connect MCP](../mcp/index.md#copy-paste-client-configs),
  and restart the client with `ESHU_API_KEY` set. Both Compose stacks
  (`compose/docker-compose.yaml` and source-build
  `compose/docker-compose.neo4j.yml`) run `eshu-mcp:0.3.2` and serve Streamable
  HTTP at `http://localhost:8081/mcp` (with legacy HTTP+SSE at
  `http://localhost:8081/sse` also available for older clients).
- **Local binaries**: Keep the client configuration generated in the
  local-binary steps above. Do not use an HTTP setup command for the local
  stdio owner.
- **Hosted service**: Use the MCP snippet emitted by `eshu hosted-setup`. Do
  not rerun either local setup command.

After applying the configuration, ask a narrow question requesting evidence:

```text
Use Eshu. List the indexed repositories, then explain what Eshu knows about
payments-api. Include the files and symbols that support the answer.
```

Verify the result with the surface for your runtime:

- **Local binaries**: Ask your assistant to call `get_index_status` (`{}`) and
  `list_indexed_repositories` (`{"limit": 25, "offset": 0}`). Continue when
  status is `healthy` and the target repository appears.
- **Local Compose**: Rerun the `curl` index-status check above, then `eshu list`
  (defaults to `http://localhost:8080`).
- **Hosted service**: Rerun `eshu list` or `eshu hosted-setup` with
  `ESHU_SERVICE_URL` and `ESHU_API_KEY` exported.

If status is `progressing`, wait for it to drain. If it is `degraded` or
`stalled`, troubleshoot before asking again.

## Troubleshoot a failed run

[Troubleshooting](../operate/troubleshooting.md) covers each symptom. Common
first-run failures:

- `eshu` or a helper binary is missing:
  [Install and PATH](../operate/troubleshooting.md#install-and-path).
- Compose cannot see the repository:
  [Compose mount problems](../operate/troubleshooting.md#compose-mount-problems)
  (check the exact directory name in `ESHU_REPOSITORY_RULES_JSON`, and pass the
  managed `local_path` from `eshu list` to `eshu index`).
- The API returns 401 or 403:
  [API or MCP auth errors](../operate/troubleshooting.md#api-or-mcp-auth-errors).
- Health is green but the repository is missing or stale:
  [Health green, answers stale](../operate/troubleshooting.md#health-green-answers-stale).

For local binaries, reapply `eshu mcp setup --platform <client>`, restart your
client in the target workspace, and call `get_index_status` plus a bounded
`list_indexed_repositories`. See also [Connect MCP](../mcp/index.md) and
[Index repositories](../use/index-repositories.md).

## Prove the stack is working with an evidence bundle

Export a live evidence bundle with standalone `eshu-cli` (`v0.2.3+`) when you
need stack-wide repository, queue, and provider state beyond the first bounded
answer:

```bash
eshu evidence bundle export --live --out evidence-bundle.json
eshu evidence bundle validate --from evidence-bundle.json
```

The live export reads status endpoints and cannot be combined with `--scope`.
Treat its redaction check as a screen for known private-data shapes, not a
guarantee that a bundle is safe to publish; review before sharing. See
[Evidence bundles](../reference/first-run-evidence.md#portable-evidence-bundle-evidence_bundlev1).

## Clean up

If this guide had you start Compose, stop it from the same checkout:

```bash
docker compose down
```

Closing your MCP client ends the stdio session created by the local-binary
path. Leave a hosted service or an already-running stack alone.

## Continue from here

- [Ask Eshu from an assistant](../tutorials/ask-from-assistant.md)
- [Debug stale answers](../tutorials/debug-stale-answers.md)
- [Ask code questions](../use/code-questions.md)
- [Trace infrastructure](../use/trace-infrastructure.md)
- [Connect MCP](../mcp/index.md)

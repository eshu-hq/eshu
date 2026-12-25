<!-- docs-catalog
title: Complete a local Compose first run
description: Guides a new reader through one local Compose runtime, one indexed repository, and one bounded repository-list result.
type: tutorial
audience: new-user
time: Varies with repository size
entrypoint: true
landing: false
-->

# Complete a local Compose first run

Use this tutorial to start Eshu with Docker Compose, index one repository, and
confirm that the Compose service returns a bounded repository list.

## What you will accomplish

By the end, the local stack will be running, the `eshu` repository will be
indexed, and the guided check will have returned a bounded repository-list
result.

## Before you begin

Indexing time varies with repository size, enabled indexing features, and the local
machine. Continue from status evidence rather than an elapsed-time estimate.
You need:

- Docker with Compose v2.
- A local [eshu-deploy](https://github.com/eshu-hq/eshu-deploy) checkout, which
  holds the Compose files under `compose/`.
- A local [eshu](https://github.com/eshu-hq/eshu) checkout at `$HOME/src/eshu`
  or an equivalent path. The Compose images build from its `Dockerfile`, and
  this tutorial also indexes it.
- An absolute parent path for the repositories you index (no `~`, and avoid
  macOS `/tmp`). Each repository needs its `.git` directory.

!!! warning "Local development only"
    The default Compose stack publishes its ports on all interfaces with
    placeholder passwords and a publicly known encryption key. Don't run it on
    a shared or untrusted network.

For a different runtime shape, use the
[first successful run chooser](../getting-started/first-successful-run.md).

## Start and verify Eshu

1. From your `eshu-deploy` checkout (cloned alongside your `eshu` checkout, or
   with the `eshu` repo path set in `.env`), expose the parent directory
   containing the repository you want to index and select it by its directory
   name:

   ```bash
   export COMPOSE_FILE=compose/docker-compose.yaml   # lets the bare commands below find the stack
   export ESHU_FILESYSTEM_HOST_ROOT="$HOME/src"
   export ESHU_REPOSITORY_RULES_JSON='{"exact":["eshu"]}'
   export ESHU_API_KEY="$(openssl rand -hex 24)"
   docker compose up -d --build
   ```

   The first start builds every image from source, which takes several
   minutes.

   Replace `$HOME/src` if your checkout has a different parent directory. Keep
   `eshu` in the selector only when that is the checkout's directory name.
2. The API can become healthy while the one-shot bootstrap is still indexing.
   Before running another indexing command, verify that the completed index is
   reusable:

   ```bash
   docker compose ps --all bootstrap-index
   docker compose exec eshu eshu workspace status
   docker compose exec eshu eshu list
   ```

   Continue when bootstrap shows `Exited (0)` and the API is healthy. `workspace
   status` must report healthy state, no outstanding queue work, a
   completed or active generation, and no failed or dead-letter stage or domain work.
   `list` must contain `eshu` with `local_path` set to `/data/repos/eshu`; these
   are the signals `first-run` uses for reuse. Then run the guided check inside
   the Compose API service with that managed path:

   ```bash
   docker compose exec eshu eshu first-run /data/repos/eshu
   ```

   The command uses the same repository and stores as the running stack. It
   verifies Compose without starting it, then waits for indexing completeness
   and a bounded repository query.
3. Confirm the result from the same service container:

   ```bash
   docker compose exec eshu eshu index-status
   docker compose exec eshu eshu list
   docker compose exec eshu eshu stats eshu
   ```

## Verify the result

The container-executed `index-status` command should show a drained index, and
`list` should include the selected repository. The guided check should report
success only after its bounded repository-list query returns. If it does not,
wait for the index to drain and rerun it.

## Troubleshoot the run

If the guided check fails, find the symptom in
[Troubleshooting](../operate/troubleshooting.md):

- the API is unreachable or the repository is missing:
  [Compose mount problems](../operate/troubleshooting.md#compose-mount-problems)
  (check the exact directory name in `ESHU_REPOSITORY_RULES_JSON` too);
- the API returns 401 or 403:
  [API or MCP auth errors](../operate/troubleshooting.md#api-or-mcp-auth-errors);
- health is green but the result is stale:
  [Health green, answers stale](../operate/troubleshooting.md#health-green-answers-stale).

## Clean up

If you started Compose for this tutorial, stop it from the same checkout:

```bash
docker compose down
```

Leave the stack running if it was already in use before the tutorial.

## Read next

- [Ask Eshu from an assistant](ask-from-assistant.md)
- [Debug stale answers](debug-stale-answers.md)
- [Index repositories](../use/index-repositories.md)

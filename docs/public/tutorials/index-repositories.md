<!-- docs-catalog
title: Index Repositories
description: Shows how to ingest repository code, infrastructure, docs, and deployment configuration.
type: tutorial
audience: practitioner
time: 10-20 minutes
entrypoint: true
landing: false
-->

# Tutorial: Index Repositories

Use this tutorial when you want Eshu to ingest source code, infrastructure
files, docs, and deployment config from one or more repositories.

## Outcome

Eshu has indexed your selected repositories and can report repository status,
counts, and basic facts.

## Time

About 10-20 minutes for a small local repository set, depending on repository
size and machine speed.

## Prerequisites

- A local checkout of [eshu-deploy](https://github.com/eshu-hq/eshu-deploy) with Docker Compose installed.
- Repository paths available on the host.
- Local helper binaries on `PATH` when using host CLI commands (installed from [eshu](https://github.com/eshu-hq/eshu)).

## Steps

1. Choose a parent directory that contains the repositories:

   ```bash
   export ESHU_FILESYSTEM_HOST_ROOT="$HOME/src"
   ```

2. Select the repositories by directory name:

   ```bash
   export ESHU_REPOSITORY_RULES_JSON='{"exact":["payments-api","payments-infra"]}'
   ```

3. From your `eshu-deploy` checkout, start the full local stack:

   ```bash
   docker compose up --build
   ```

4. Optional: to launch another scan from your shell instead of waiting for
   the Compose bootstrap, open another terminal and point the host CLI at the
   Compose stores with the environment block in
   [Host CLI into Compose stores](../use/index-repositories.md#host-cli-into-compose-stores).

5. Run a scan and wait for readiness:

   ```bash
   eshu scan .
   ```

6. Check the results:

   ```bash
   eshu index-status
   eshu list
   eshu stats
   ```

## Expected Result

`eshu index-status` shows indexing progress or completion, `eshu list` includes
the selected repositories, and `eshu stats` returns counts for indexed content.
The exact counts depend on the repository set.

## Failure Hints

- Repositories missing, or Compose cannot mount the path:
  [Compose mount problems](../operate/troubleshooting.md#compose-mount-problems).
- Indexing is slow, or generated and vendored files dominate the scan:
  [Slow or noisy repositories](../operate/troubleshooting.md#slow-or-noisy-repositories)
  and [.eshuignore](../reference/eshuignore.md).

## Read Next

- [Index Repositories](../use/index-repositories.md) for all indexing paths.
- [.eshuignore](../reference/eshuignore.md) for excluding local noise.
- [Debug stale answers](debug-stale-answers.md) when the index exists but
  answers are not fresh.

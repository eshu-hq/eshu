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

- Docker with Compose v2 and a local checkout of
  [eshu-deploy](https://github.com/eshu-hq/eshu-deploy) (Compose files under
  `compose/`). The default stack (`compose/docker-compose.yaml`) runs Neo4j,
  Postgres, and published pre-built images; you only need an
  [eshu](https://github.com/eshu-hq/eshu) checkout if you are building from
  source with `compose/docker-compose.neo4j.yml` or installing core host CLI
  binaries such as `eshu index`.
- Repository paths available on the host under one absolute parent directory
  (no `~`, and avoid macOS `/tmp`). Each repository needs its `.git`
  directory.
- Standalone [`eshu-cli`](https://github.com/eshu-hq/eshu-cli#install) on
  `PATH` for host read commands (`eshu index-status`, `eshu list`,
  `eshu stats`), plus local helper binaries from
  [eshu](https://github.com/eshu-hq/eshu) when running core-owned local
  commands such as `eshu index`.

## Steps

1. Choose a parent directory that contains the repositories:

   ```bash
   export ESHU_FILESYSTEM_HOST_ROOT="$HOME/src"
   ```

2. Select the repositories by directory name:

   ```bash
   export ESHU_REPOSITORY_RULES_JSON='{"exact":["payments-api","payments-infra"]}'
   ```

3. From your `eshu-deploy` checkout, point Compose at the default pre-built
   Neo4j stack file, then start the full local stack. It is for local
   development only (binds host ports to `127.0.0.1` by default with
   placeholder passwords; use `compose/docker-compose.neo4j.yml` with `--build`
   per the [eshu-deploy Compose guide](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md)
   to build from a local `eshu` checkout):

   ```bash
   export COMPOSE_FILE=compose/docker-compose.yaml
   docker compose up
   ```

4. Optional: to launch another scan from your shell instead of waiting for
   the Compose bootstrap, open another terminal and point the host CLI at the
   Compose stores with the environment block in
   [Host CLI into Compose stores](../use/index-repositories.md#host-cli-into-compose-stores).

5. Index one of the selected repositories with core `eshu index` (or run
   `eshu scan` in standalone `eshu-cli` `v0.2.3+` to index and wait for
   readiness). Pass the repository's path, not the `eshu-deploy` checkout you
   are standing in:

   ```bash
   eshu index "$ESHU_FILESYSTEM_HOST_ROOT/payments-api"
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
  and [.eshuignore](../use/index-repositories.md#exclude-local-noise).

## Read Next

- [Index Repositories](../use/index-repositories.md) for all indexing paths.
- [.eshuignore](../use/index-repositories.md#exclude-local-noise) for excluding local noise.
- [Debug stale answers](debug-stale-answers.md) when the index exists but
  answers are not fresh.

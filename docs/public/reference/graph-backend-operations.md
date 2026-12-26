# Graph Backend Installation and Operations

Neo4j (5.23 or later, required for GQL `SHORTEST` and scoped `CALL` subqueries) is Eshu's only validated canonical graph backend, used by Helm deployments and local Docker Compose (`compose/docker-compose.yaml` and `compose/docker-compose.neo4j.yml` in [eshu-deploy](https://github.com/eshu-hq/eshu-deploy)). Set `ESHU_GRAPH_BACKEND=neo4j` and configure Bolt connection variables.

!!! warning "Local NornicDB mode is not currently validated — use Docker Compose with Neo4j"
    NornicDB is not supported for deployment and is **not currently validated** for routine local development. Use Docker Compose with Neo4j until an embedded graph backend is qualified. The local `eshu graph` and `eshu install nornicdb` sections below apply only when explicitly testing or qualifying local NornicDB modes.

## Backend Selection and Installation Matrix

| Scenario | Separate NornicDB install? | Path |
| --- | --- | --- |
| Docker Compose (supported local path) | No | Compose provides Neo4j (`compose/docker-compose.yaml` or `compose/docker-compose.neo4j.yml` in `eshu-deploy`). |
| Kubernetes / Helm | No | Deployment connects to a Bolt-compatible Neo4j endpoint (`ESHU_GRAPH_BACKEND=neo4j`). |
| Standalone Neo4j | No | Run Neo4j 5.23+ separately and set `ESHU_GRAPH_BACKEND=neo4j` plus Bolt variables. |
| Local binary mode (unvalidated embedded NornicDB) | No | Built via `./scripts/install-local-binaries.sh` (`-tags nolocalllm`); linked inside `eshu`. |
| Specific NornicDB build testing | Yes | Set `ESHU_NORNICDB_RUNTIME=process` and point at a verified binary. |

Invalid `ESHU_GRAPH_BACKEND` values fail startup. Switching a workspace between `nornicdb` and `neo4j` is a full re-index, never an in-place data migration: stop the local owner, change `ESHU_GRAPH_BACKEND`, re-index, and restart. Graph schema differences live in schema bootstrap dialects; reducers, queries, and MCP tools are never forked per backend.

## Local NornicDB Modes and Process-Mode Install

- **Embedded mode** (`ESHU_NORNICDB_RUNTIME` unset or `embedded`): linked into `eshu` when built with `-tags nolocalllm` (fails with rebuild guidance if absent; never falls back to process mode).
- **Process mode** (`ESHU_NORNICDB_RUNTIME=process`): resolves binaries in order — `ESHU_NORNICDB_BINARY` (not a mode selector by itself), `${ESHU_HOME}/bin/nornicdb-headless`, `nornicdb-headless` on `PATH`, then `nornicdb` on `PATH`. Every candidate must pass `<binary> version` and print `NornicDB ...`.

Install or replace the managed process-mode binary (writes `${ESHU_HOME}/bin/nornicdb-headless` and `${ESHU_HOME}/graph-backends/nornicdb/manifest.json`):

```bash
# Local executable, .tar/.tar.gz/.tgz, or macOS .pkg (checksum optional; 64 hex chars if supplied)
eshu install nornicdb --from /absolute/path/to/nornicdb-headless [--force]

# Remote http/https source (--sha256 required; 30s default download timeout)
eshu install nornicdb \
  --from https://example.com/releases/nornicdb-headless-darwin-arm64.tar.gz \
  --sha256 <expected-source-sha256>

# Build from a NornicDB checkout
make build-headless   # fallback: go build -tags 'noui nolocalllm' -o /tmp/nornicdb-headless ./cmd/nornicdb
```

Bare `eshu install nornicdb` intentionally fails today (no release-backed embedded asset manifest; `--full` is reserved). Non-goals: installing Neo4j, running NornicDB as a system service, or installing NornicDB for embedded mode.

## Local Graph Commands (`eshu graph`)

All commands accept `--workspace-root`. For owner metadata and locks, see [Local Data Root Spec](local-data-root-spec.md).

| Command | Purpose |
| --- | --- |
| `eshu graph start` | Starts foreground local-authoritative owner (embedded Postgres, NornicDB, ingester, reducer). Flags: `--progress auto|plain|quiet`, `--logs file|terminal|quiet`, `--verbose`. |
| `eshu graph status` | Prints owner metadata, backend, PIDs, Bolt/health ports, data/log paths, version, and health. Healthy requires live PID, HTTP health, and successful Bolt handshake. |
| `eshu graph logs` | Prints `${ESHU_HOME}/local/workspaces/<workspace_id>/logs/graph-nornicdb.log`. |
| `eshu graph stop` | Sends `SIGTERM` to live owner (stopping children cleanly), or acquires `owner.lock` to reclaim stale metadata. Never delete `owner.json`, `owner.lock`, or Postgres lock files while alive. |
| `eshu graph upgrade` | Replaces managed process-mode binary after `eshu graph stop` (`--from`, plus `--sha256` for remote URLs); does not alter embedded NornicDB. |

```bash
ESHU_NORNICDB_RUNTIME=process \
ESHU_NORNICDB_BINARY=/absolute/path/to/nornicdb-headless \
eshu graph start --workspace-root /path/to/repo
```

| Symptom | First checks |
| --- | --- |
| `status` says no graph is running | Start `eshu graph start`; confirm `local_authoritative` if using `eshu watch`. |
| Process mode cannot find NornicDB | Verify `ESHU_NORNICDB_BINARY`, `${ESHU_HOME}/bin/nornicdb-headless`, and `PATH` print `NornicDB ...`. |
| `backend_unavailable` | Run `eshu graph status` and `eshu graph logs`; restart owner if pointing at a dead PID. |
| Content search works, graph degraded | Investigate graph projection failure/timeout and [NornicDB Tuning](https://github.com/eshu-hq/eshu/blob/main/docs/internal/nornicdb/tuning.md). |

## Sizing (Neo4j, QA-Measured)

Interim QA baseline (pending timed full rebuild; do not resize deployments from these numbers alone). Measured 2026-11-21 on Neo4j Community 2026.08.1 (35d uptime):

| Signal | Value |
| --- | --- |
| Nodes / relationships | 1,295,209 / 3,062,391 |
| Store (`/data`) | 7.4 GiB (strings 2.9G, indexes 1.1G, propertystore 641M, relstore 128M) |
| Pod usage vs. reserved | 7m CPU / ~39 GiB RSS vs. 32 CPU / 224 GiB (heap 31g, page cache 160g; legacy NornicDB slot) |
| Graph PVC / Postgres behind it | 500 GiB (~1.5% used) / 12,363 scopes, 92.9M facts |

### Under a Standing Reducer Backlog (QA, 2026-11-28)

Captured from QA Prometheus while reducer `pending + retrying` stayed >= 8,000 (10,028 at 22:43Z, 24 in flight; note winners maintainer was degraded with a full resweep in flight, so read as a degraded system, not a healthy baseline). Latency from `eshu_dp_neo4j_query_duration_seconds` (ms; histogram tops out at 10 s):

| Window / Runtime / Operation | Samples | Mean | p50 | p95 | p99 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 100 min (single pin `sha-6c2da97fe3`) — Reducer (general) `write` | 2,080 | 4.7 | 3.5 | 23.1 | 47.5 |
| 100 min — Reducer (general) `write_group` | 10,358 | 33.6 | 8.2 | 99.0 | 245.3 |
| 100 min — Reducer (vulnerability) `write` / `write_group` | 1,136 / 3,567 | 3.4 / 6.2 | 0.8 / 4.2 | 18.6 / 11.0 | 41.7 / 24.2 |
| 100 min — Ingester `write_group` | 310 | 914.8 | 480.4 | 3,763.2 | 7,920.0 |
| 100 min — Core API `read` | 563 | 3.5 | 0.9 | 18.8 | 24.4 |
| 116 h (28 pins, 8,000+ queue held) — Reducer (general) `write_group` | 145,460 | 63.4 | 62.1 | 99.6 | 220.7 |
| 116 h — Ingester `write_group` | 4,738 | 1,017.2 | 476.2 | 4,236.1 | >=10,000 |
| 116 h — Core API / API `read` | 40,495 / 16,389 | 5.5 / 4.6 | 2.9 / 3.1 | 19.6 / 19.8 | 24.8 / 25.0 |

- Reducer writes and API reads stay at single-digit to tens of ms (p99 < 250 ms); ingester `write_group` is the slow graph path (~0.9-1.0 s mean, >=10 s p99).
- Neo4j round trips were 13.2% of reducer canonical write time over 100 min (384 s / 2,909 s; `code_calls` was 73%) and 39.4% over 116 h (9,606 s / 24,404 s; `eshu_search_document` 55%, `code_calls` 42%); for the ingester, canonical write time and Neo4j `write_group` time matched within 1%.
- Neo4j container peak working set across 31.9 days was 39.60 GiB (17.7% of 224 GiB) and peak 5 min CPU was 0.495 cores (1.5% of 32 cores).
- **Provisional sizing rule until timed rebuild lands:** Hold page cache >= 1.5x store+indexes, 32 CPU, and 500 GiB PVC until rebuild-drain peak RSS and write-path CPU are measured (linear 10x extrapolation to ~74 GiB is unproven). See [Graph Rebuild From Facts](../operate/graph-rebuild-from-facts.md).

## Telemetry

Graph-backed runtimes label backend activity with `graph_backend` on spans, metrics, logs, and optional truth metadata.

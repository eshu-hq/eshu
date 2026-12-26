# Graph Backend Operations

!!! warning "Local NornicDB mode is not currently validated — use Docker Compose with Neo4j for now"
    Neo4j is currently Eshu's only validated graph backend, used by both Helm
    deployments and local Docker Compose (`compose/docker-compose.yaml` and
    `compose/docker-compose.neo4j.yml` in
    [eshu-deploy](https://github.com/eshu-hq/eshu-deploy)). The `eshu graph`
    commands below manage the local NornicDB workspace owner, which is **not
    currently validated** until NornicDB or another embedded graph backend is
    qualified.

Use this page when you are explicitly testing or qualifying the local graph
backend behind `local_authoritative`, or inspecting the QA-measured Neo4j
sizing notes below. When built by `./scripts/install-local-binaries.sh`, local
mode embeds NornicDB in the `eshu` owner process and does not require
`nornicdb-headless`.

For install policy, use
[Graph Backend Installation](graph-backend-installation.md). For NornicDB
runtime knobs, use [NornicDB Tuning](https://github.com/eshu-hq/eshu/blob/main/docs/internal/nornicdb/nornicdb-tuning.md). For owner metadata
and locks, use [Local Eshu Service Lifecycle](local-host-lifecycle.md).

## Command Map

| Command | Purpose |
| --- | --- |
| `eshu graph start` | Start the local-authoritative service in the foreground. It owns embedded Postgres, embedded or process-mode NornicDB, the ingester, and the reducer. |
| `eshu graph status` | Print owner metadata, backend, PIDs, ports, data/log paths, version, and health. |
| `eshu graph logs` | Print the current workspace `graph-nornicdb.log`. |
| `eshu graph stop` | Stop the workspace owner and child runtimes, or safely reclaim stale metadata after lock checks. |
| `eshu graph upgrade` | Replace the managed process-mode NornicDB binary after the workspace is stopped. |
| `eshu install nornicdb` | Install a verified process-mode binary; embedded mode does not need it. |

All graph commands accept `--workspace-root` where workspace identity matters.

## Start

```bash
eshu graph start
eshu graph start --workspace-root ~/src
```

Foreground options:

- `--progress auto`, `plain`, or `quiet`
- `--logs file`, `terminal`, or `quiet`
- `--verbose`, equivalent to terminal child logs

`eshu graph start` execs the local-host supervisor in the foreground. Stop it
with Ctrl-C in that terminal or `eshu graph stop` from another terminal.

Process mode is explicit:

```bash
ESHU_NORNICDB_RUNTIME=process \
ESHU_NORNICDB_BINARY=/absolute/path/to/nornicdb-headless \
eshu graph start --workspace-root /path/to/repo
```

`ESHU_NORNICDB_BINARY` chooses the process-mode binary only; it does not switch
runtime mode by itself.

## Status And Health

Start with:

```bash
eshu graph status
```

Status reports owner metadata, backend, PID, Bolt and health ports, data
directory, log path, version, and health for the selected workspace.

For NornicDB, healthy means:

- recorded graph PID is alive
- HTTP health endpoint succeeds
- Bolt port completes protocol negotiation

A plain TCP connect is not enough; Eshu sends a Bolt handshake before treating
the graph as usable.

## Logs

```bash
eshu graph logs
```

The log path is:

```text
${ESHU_HOME}/local/workspaces/<workspace_id>/logs/graph-nornicdb.log
```

If the file does not exist, start the workspace in local-authoritative mode
first.

## Stop

```bash
eshu graph stop
```

Stop behavior:

1. If the owner process is alive, Eshu sends `SIGTERM`.
2. The owner stops child runtimes, NornicDB, and embedded Postgres.
3. If the owner is gone, Eshu acquires `owner.lock` before reclaiming stale
   metadata or stopping stale child processes.

Do not delete `owner.json`, `owner.lock`, or Postgres lock files manually while
a process may still be alive.

## Upgrade Process Mode

`eshu graph upgrade` replaces the managed process-mode binary only. It does not
change embedded NornicDB linked into the `eshu` binary.

```bash
eshu graph stop
eshu graph upgrade --from /absolute/path/to/nornicdb-headless
```

Remote artifacts need a checksum:

```bash
eshu graph upgrade \
  --from https://example.com/releases/nornicdb-headless-darwin-arm64.tar.gz \
  --sha256 <expected-sha256>
```

## Troubleshooting

| Symptom | First checks |
| --- | --- |
| `status` says no graph is running | Start `eshu graph start`; if you used `eshu watch`, confirm the active profile is `local_authoritative`. |
| Process mode cannot find NornicDB | Check `ESHU_NORNICDB_BINARY`, `${ESHU_HOME}/bin/nornicdb-headless`, then `PATH`. Each candidate must print a `NornicDB ...` version. |
| Queries report `backend_unavailable` | Run `eshu graph status` and `eshu graph logs`; restart the local owner if metadata points at a dead process. |
| Content search works but graph answers are degraded | Treat it as graph projection failure or timeout. Keep status/log output and check NornicDB tuning before changing timeouts or batch sizes. |

## Backend Migration

Switching a workspace between `nornicdb` and `neo4j` is a re-index, not an
in-place data migration:

1. Stop the local owner.
2. Change `ESHU_GRAPH_BACKEND`.
3. Re-index the workspace with the target backend.
4. Restart the local owner.

Graph schema differences belong to schema bootstrap dialects. Eshu does not
fork reducers, query handlers, or MCP tools per backend.

## Sizing (Neo4j, QA-Measured)

Interim guidance from the QA deployment at its current size, pending the
timed full rebuild (#10883). Do not resize the deployment from this section
alone; the rebuild peaks still have to confirm the headroom.

Measured 2026-11-21 (Neo4j Community 2026.08.1, pod uptime 35 days):

| Signal | Value |
| --- | --- |
| Nodes / relationships | 1,295,209 / 3,062,391 |
| Store (`/data`) | 7.4 GiB (strings 2.9G, indexes 1.1G, propertystore 641M, relstore 128M) |
| Pod usage | 7m CPU / ~39 GiB RSS |
| Pod reserved | 32 CPU / 224 GiB (request = limit; heap 31g, page cache 160g) |
| Graph PVC | 500 GiB, ~1.5% used |
| Postgres behind it | 12,363 scopes, 92.9M facts |

The reservation is the former NornicDB slot on the dedicated node, not a number
any graph measurement produced. At 7.4 GiB of store the 160g page cache is
roughly thirty times the data plus indexes, and steady-state writes average
single-digit milliseconds.

### Under a standing reducer backlog (QA, 2026-11-28)

This is a read-only capture from the QA Prometheus on 2026-11-28
22:42-22:46Z. It answers how long graph reads and writes take while the
reducer works through a full queue (#10883, criterion 2), and it records the
reducer-run peak for criterion 3. It is not the rebuild-drain peak, and it
gives no recovery time. The timed rebuild is still pending (#11119, #11286,
#10972), so criterion 3 stays open.

Conditions during the capture:

- Pin `sha-6c2da97fe3`. Both resolution engines, the ingester, core and the
  API started 2026-11-28 19:55-19:56Z. Neo4j Community 2026.08.1 has run since
  2026-10-16 20:21Z with no restart.
- The reducer queue held about 7,650 pending and 2,380 retrying items at
  22:43Z, 10,028 together, with 24 in flight.
- The supply-chain winners maintainer is degraded (#11286). The binary
  contract version is 5 and the stored version is 3. A full resweep has been
  in flight for 10,056 s, and the winners watermark is 59,467 s old. Read the
  numbers below as a degraded system, not as a healthy baseline.

A window counts as "full queue" only if pending plus retrying stayed at or
above 8,000 for all of it. The check used 30-second steps over each window.

| Window (UTC) | Pending + retrying min / avg / max | Held at 8,000+ | Engine versions |
| --- | --- | --- | --- |
| Current pin, 11-28 21:03-22:43 (100 min) | 9,020 / 9,957 / 10,102 | yes | 1 |
| 11-24 00:13 to 11-28 20:13 (116 h) | 9,598 / 10,937 / 13,743 | yes | 28 |
| Last 24 h | 5,827 / 10,733 / 12,605 | no | 5 |
| Last 7 d | 5,827 / 10,970 / 15,722 | no | 33 |

The 24 h and 7 d windows do not qualify. The total fell from 10,352 at
20:13Z to 5,827 at 20:18Z and stayed under 8,000 until 20:53Z. The cause is
NOT_CHECKED.

The 116 h window sits inside a stretch that held at 8,000+ from 11-23 22:38Z
to 11-28 20:13Z (117.6 h, sampled every 5 min). It crosses 28 deployments, so
it mixes code versions. Only the 100 min window is a single pin.

Graph operation latency comes from `eshu_dp_neo4j_query_duration_seconds`.
Samples are operations in the window. Times are milliseconds. Percentiles are
interpolated from histogram buckets that top out at 10 s, so `>=10,000` means
the top bucket.

Current pin, 100 min (full queue held):

| Runtime | Operation | Samples | Mean | p50 | p95 | p99 |
| --- | --- | --- | --- | --- | --- | --- |
| Reducer (general) | write | 2,080 | 4.7 | 3.5 | 23.1 | 47.5 |
| Reducer (general) | write_group | 10,358 | 33.6 | 8.2 | 99.0 | 245.3 |
| Reducer (vulnerability) | write | 1,136 | 3.4 | 0.8 | 18.6 | 41.7 |
| Reducer (vulnerability) | write_group | 3,567 | 6.2 | 4.2 | 11.0 | 24.2 |
| Ingester | write_group | 310 | 914.8 | 480.4 | 3,763.2 | 7,920.0 |
| Core API | read | 563 | 3.5 | 0.9 | 18.8 | 24.4 |

116 h, 28 pins (full queue held):

| Runtime | Operation | Samples | Mean | p50 | p95 | p99 |
| --- | --- | --- | --- | --- | --- | --- |
| Reducer (general) | write | 19,606 | 3.2 | 2.4 | 13.5 | 44.1 |
| Reducer (general) | write_group | 145,460 | 63.4 | 62.1 | 99.6 | 220.7 |
| Reducer (vulnerability) | write | 21,314 | 2.6 | 2.3 | 8.0 | 24.8 |
| Reducer (vulnerability) | write_group | 42,679 | 6.3 | 5.0 | 11.7 | 24.6 |
| Ingester | write_group | 4,738 | 1,017.2 | 476.2 | 4,236.1 | >=10,000 |
| Core API | read | 40,495 | 5.5 | 2.9 | 19.6 | 24.8 |
| API | read | 16,389 | 4.6 | 3.1 | 19.8 | 25.0 |

Percentiles come from histogram buckets and are interpolated within a bucket, so
treat p50 as approximate. Reducers issue writes only. Reads come from the core
API and the API. The
`probe` operation is a health check and is left out.

The 24 h and 7 d windows did not hold a full queue, so they are context, not
the criterion 2 answer:

| Window | Runtime | Operation | Samples | Mean | p50 | p95 | p99 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 24 h, 5 pins | Reducer (general) | write_group | 21,233 | 22.1 | 7.3 | 89.5 | 230.8 |
| 24 h, 5 pins | Reducer (vulnerability) | write_group | 13,917 | 6.4 | 4.7 | 9.9 | 23.8 |
| 24 h, 5 pins | Ingester | write_group | 1,561 | 798.0 | 452.8 | 2,491.0 | 5,887.6 |
| 7 d, 33 pins | Reducer (general) | write_group | 443,118 | 25.8 | 6.7 | 92.0 | 171.4 |
| 7 d, 33 pins | Reducer (vulnerability) | write_group | 316,267 | 9.8 | 5.5 | 44.3 | 92.7 |
| 7 d, 33 pins | Ingester | write_group | 7,540 | 952.9 | 469.8 | 3,747.9 | >=10,000 |

What the numbers show:

- Reducer writes and API reads average from single-digit to tens of
  milliseconds with p99 under 250 ms, while the queue stays full.
- "Single-digit milliseconds" above holds for `write` and for the
  vulnerability engine's `write_group`. The general engine's `write_group`
  averages 33.6 ms on the current pin and 63.4 ms over 116 h.
- The ingester's `write_group` is the slow graph path. Its mean is about
  0.9 s and its p99 reaches 10 s or more.
- Percentiles over several pins blend different code, so compare them with
  care. The `increase()` counts also lose each new pod's first scrape and the
  last scrape before a pod exits, so counts run slightly low.

Write share and completion over the same two windows:

| Window | Reducer canonical writes | Canonical write time | Neo4j write + write_group time | Reducer executions (succeeded / deferred / failed) |
| --- | --- | --- | --- | --- |
| 100 min | 6,095, mean 477 ms | 2,909 s | 384 s (13.2%) | 2,194 / 3,129 / 202 |
| 116 h | 37,170, mean 657 ms | 24,404 s | 9,606 s (39.4%) | 439,153 / 341,692 / 38,179 |

In the 100 min window `code_calls` is 73% of reducer canonical write time
(5,464 writes, mean 388 ms). In the 116 h window `eshu_search_document` is
55% (450 writes, mean 29.7 s) and `code_calls` is 42%.

Neo4j round trips are a minority of reducer canonical write time. Where the
rest goes (Postgres, batching, waiting for a slot) is NOT_CHECKED, so do not
read this as a finding about the graph. For the ingester the two agree:
canonical write time and Neo4j `write_group` time match within 1% (284 s and
283 s over 100 min).

The completion source is `eshu_dp_reducer_executions_total`. Over 100 min,
2,194 succeeded is 0.37 per second, while 3,129 executions ended deferred and
202 ended failed.

Neo4j container peaks (`container="neo4j"`) use 30 s samples. The memory and
CPU maxima over 116 h, 7 d and the full 31.9-day retention (91,999 samples,
one Neo4j pod) are identical, so the peak lies inside the 116 h window.

| Window | Working set max | RSS max | 5 min CPU rate, max / avg |
| --- | --- | --- | --- |
| 100 min, current pin | 42,213,523,456 B (39.31 GiB) | 41,621,487,616 B (38.76 GiB) | 0.227 / 0.097 cores |
| 116 h, 7 d, full retention | 42,519,973,888 B (39.60 GiB) | 41,941,045,248 B (39.06 GiB) | 0.495 / 0.046 cores (116 h) |
| `kubectl top`, 22:46Z | 40,254 Mi (39.31 GiB) | not reported | 169m |

The peak working set is 17.7% of the 224 GiB limit and the peak CPU is 1.5% of
the 32 cores. The 5 min rate averages out bursts shorter than five minutes.
This is the reducer-run half of criterion 3. The rebuild-drain peak is still
pending the timed run, so these numbers do not change the sizing rule below.

The queries ran against the QA Prometheus (two replicas, one answered) with
`W` set to each window and the evaluation time fixed:

```text
sum by (job, operation) (increase(eshu_dp_neo4j_query_duration_seconds_count[W]))
sum by (job, operation) (increase(eshu_dp_neo4j_query_duration_seconds_sum[W]))
histogram_quantile(q, sum by (le, operation, job)
  (increase(eshu_dp_neo4j_query_duration_seconds_bucket[W])))
sum by (domain) (increase(eshu_dp_canonical_write_duration_seconds_{count,sum}[W]))
sum by (status) (increase(eshu_dp_reducer_executions_total[W]))
max_over_time(sum(max by (status)
  (eshu_dp_queue_depth{queue="reducer",status=~"pending|retrying"}))[W:30s])
max_over_time(container_memory_working_set_bytes{container="neo4j"}[W])
max_over_time(rate(container_cpu_usage_seconds_total{container="neo4j"}[5m])[W:5m])
```

The sizing rule until the timed run lands:

- Page cache at or above 1.5x store data plus indexes as a provisional floor,
  to be confirmed against the timed run's peak RSS. The multiplier has no
  cited basis yet — neither Neo4j guidance nor an internal measurement backs
  it — so it authorizes no resize; it only holds the current reservation
  until the rebuild measures the real peak.
- Against the #10862 target (ten times one organization, about 94,000 scopes
  and 840 million facts): naive linear extrapolation gives ten times the
  current store, about 74 GiB, which would fit in the current 160g page
  cache. That arithmetic is unproven, not a capacity guarantee: store growth
  (strings and indexes dominate, 2.9G + 1.1G of 7.4 GiB) is not proven linear
  in scopes or facts. Capacity is not the reason to touch the reservation on
  this math; efficiency is, and that call waits for the rebuild's peak RSS
  and write-path CPU.
- CPU stays at 32 until the rebuild shows what the write drain actually burns.
  Idle usage rounds to zero; sizing from idle would repeat the original guess.
- The 500 GiB PVC stays. Even at ten times the store it holds six times the
  data plus room for transaction logs.

See [Graph Rebuild From Facts](../operate/graph-rebuild-from-facts.md) for the
rebuild procedure and operator measurements.

## Telemetry

Graph-backed runtimes label backend activity with `graph_backend` on spans,
metrics, logs where applicable, and optional truth metadata. Use that label plus
queue-zero and API/MCP truth checks when comparing NornicDB and Neo4j.

# Tuning Playbook

Use this page when Eshu is running but answers are stale, indexing is slow, or
graph writes are timing out. This is the operator path. Neo4j is the only
validated graph backend (used by both deployments and local Docker Compose), so
the graph sections below start with Neo4j. Measured Neo4j sizing lives in
[Graph backend operations](../reference/graph-backend-operations.md); notes for
the unvalidated NornicDB backend live in
[NornicDB Tuning](https://github.com/eshu-hq/eshu/blob/main/docs/internal/nornicdb/nornicdb-tuning.md).

## First Rule

Classify the symptom before changing timeouts, worker counts, or batch sizes.

Do not lower worker counts or force single-threaded queue drains as a shipped
fix for concurrency or graph-write problems. Use that only as a measurement
lane while you prove the real bottleneck.

## Stale Answers

Start here when API and MCP are healthy but the answer looks old.

```bash
curl -fsS -H "Authorization: Bearer $ESHU_API_KEY" \
  http://localhost:8080/api/v0/index-status
curl -fsS -H "Authorization: Bearer $ESHU_API_KEY" \
  http://localhost:8080/api/v0/status/index
curl -fsS http://localhost:8080/admin/status
```

For Kubernetes:

```bash
kubectl -n eshu logs statefulset/eshu --tail=100
kubectl -n eshu logs deployment/eshu-resolution-engine --tail=100
```

Decision path:

| Signal | Meaning | Next step |
| --- | --- | --- |
| ingester is still processing | source facts are still being emitted | wait or inspect repository access and discovery logs |
| reducer pending or retrying work is non-zero | graph/read-model truth is not fully projected | inspect resolution-engine logs and queue age |
| failed or dead-letter work is non-zero | projection needs operator attention | inspect failure class before retrying |
| all queues are clean but result is wrong | likely query truth, parser, or correlation issue | capture the exact question, repo, entity, and evidence gap |

## Slow Indexing

First find out whether the cost is repository shape, content writes, graph
writes, or queue projection.

```bash
eshu index /path/to/repo --discovery-report /tmp/eshu-discovery-advisory.json
```

Use the discovery report to decide whether `.eshuignore` or
`.eshu/discovery.json` should exclude generated, vendored, archived, or copied
third-party trees.

Do not raise global timeouts because one repository contains generated output.
Fix the repository scope first.

## Graph Write Timeout

Graph write timeouts need evidence, not a blind timeout bump.

Collect:

- failing phase and label.
- row count.
- grouped statement count.
- timeout duration.
- queue state.
- graph backend and version (Neo4j edition and version, or the local store
  build).
- Eshu commit.

On Neo4j, compare the failing write against `eshu_dp_neo4j_query_duration_seconds`
for the same runtime and operation, then work through
[Neo4j Tuning](#neo4j-tuning). On the local development store, use
[NornicDB Tuning](https://github.com/eshu-hq/eshu/blob/main/docs/internal/nornicdb/nornicdb-tuning.md). Raise
`ESHU_CANONICAL_WRITE_TIMEOUT` only for a focused correctness-validation lane
unless the evidence proves the hosted default needs to change.

## Neo4j Tuning

Neo4j performance mostly comes down to memory: the page cache holds graph data
and indexes, and the heap holds query working state.

| Setting | Where | Guidance |
| --- | --- | --- |
| Page cache (`server.memory.pagecache.size`) | Neo4j config | Size it to hold the store plus indexes with headroom. Check the store size under `/data` and the page-cache hit ratio before you change it. |
| Heap (`server.memory.heap.initial_size`, `server.memory.heap.max_size`) | Neo4j config | Set initial and max to the same value. Raise it when you see long GC pauses or out-of-memory errors on large traversals, not before. |
| Local Compose memory | Heap and page-cache overrides in `compose/docker-compose.neo4j.yml` (see [Compose test environment variables](../reference/environment-compose-tests.md)) | Defaults are 512 MiB each, enough for a handful of repositories. Raise them before indexing a large corpus on a laptop. |
| Eshu driver pool | `ESHU_NEO4J_MAX_CONNECTION_POOL_SIZE`, `ESHU_NEO4J_CONNECTION_ACQUISITION_TIMEOUT` | Raise the pool only when traces show time spent waiting for a connection. A larger pool does not fix slow queries. |
| Driver timeouts | `ESHU_NEO4J_SOCKET_CONNECT_TIMEOUT`, `ESHU_NEO4J_VERIFY_TIMEOUT`, `ESHU_NEO4J_MAX_CONNECTION_LIFETIME` | Change only for network problems between Eshu and Neo4j, such as a load balancer that drops idle connections. |

What to watch:

- `eshu_dp_neo4j_query_duration_seconds` by `job` and `operation`. Reducer
  `write` and `write_group` and API `read` are the main paths.
- Neo4j container memory and CPU next to the reducer queue depth.
- Neo4j's own query log for any statement that runs far longer than its peers.

The reference measurements in
[Graph backend operations](../reference/graph-backend-operations.md) show
reducer writes and API reads averaging from single-digit to tens of
milliseconds while a full reducer queue drains. If yours are far slower, check
memory first, then the slow statements, before touching Eshu worker counts.

After a Neo4j restore or wipe, reapply the graph schema before you rebuild;
see [Rebuild the graph from facts](graph-rebuild-from-facts.md).

## Queue Backlog

Check whether workers are busy, stuck, or retrying:

```bash
curl -fsS http://localhost:8080/admin/status
```

For Kubernetes:

```bash
kubectl -n eshu logs deployment/eshu-resolution-engine --tail=200
kubectl -n eshu logs statefulset/eshu --tail=200
```

Decision path:

| Signal | First response |
| --- | --- |
| queue depth falling | wait and keep watching oldest age |
| queue depth rising, no failures | check graph-write durations and Postgres connection pressure |
| repeated retry class | fix the owning reducer/query/storage path |
| dead letters | stop and inspect the exact failure before replay |

## Collector Fairness And Provider Backpressure

Claim-aware collectors share a fair claim-dispatch boundary. Each collector
instance carries a positive `fairness_weight` (default `1`) in its
configuration; the weighted round-robin scheduler gives a family with weight `2`
twice the claim turns of a family with weight `1`, and rotates instances inside
a family. The production claim query stays FIFO within a selected
family/instance — fairness lives in the scheduler, not the SQL.

Per-family signals (all labeled by `collector_kind` and `source_system` only):

| Signal | Metric |
| --- | --- |
| retry pressure | `eshu_dp_workflow_claim_retries_total` (by `failure_class`) |
| provider backpressure | `eshu_dp_workflow_claim_provider_throttle_total` (by `outcome`) |
| lease stall | `eshu_dp_workflow_claim_lease_age_seconds` |
| budget exhaustion | `eshu_dp_workflow_claim_attempt_budget_exhausted_total` |

Decision path:

| Signal | First response |
| --- | --- |
| one family's `retries_total` climbing while others are idle | raise that family's `fairness_weight` is the wrong move — it does not fix the upstream cause; inspect that family's `failure_class` first |
| `provider_throttle_total` rising with `outcome=retry_after_honored` | the provider is rate-limiting; let the family back off on its own claim stream. Do not slow unrelated families |
| one rate-limited family appears to crowd out others | split it into more instances of the same family (lower per-instance load) rather than reducing global worker count |
| `lease_age_seconds` trending toward the lease TTL | a family is stalling mid-claim; inspect that collector before the lease is reaped |

Do not respond to fairness or backpressure pressure by lowering worker counts,
forcing batch size to `1`, or single-threading the drain. Those hide the cause
and violate the concurrency contract. Split the workload by family or instance
instead.

## High Memory

Check whether pressure is in Eshu, Postgres, the graph backend, or generated
source inputs.

For Compose:

```bash
docker compose ps
docker stats
```

For Kubernetes:

```bash
kubectl -n eshu top pods
kubectl -n eshu describe pod -l app.kubernetes.io/instance=eshu
```

On Neo4j, compare the container's working set with the configured heap plus
page cache; a working set well above that sum points at off-heap memory, not
the page cache.

On the local development store, if it is rebuilding search indexes after
restart, confirm
`NORNICDB_SEARCH_BM25_ENABLED=false`,
`NORNICDB_SEARCH_VECTOR_ENABLED=false`,
`NORNICDB_PERSIST_SEARCH_INDEXES=false`, and
`NORNICDB_EMBEDDING_ENABLED=false` for normal Eshu graph-only runs.

## What To Record Before Changing Knobs

Record this in the PR, runbook, or evidence note:

- repository or corpus size.
- backend and backend version.
- schema/bootstrap state.
- clean-volume or warm-volume state.
- stage timing: collector complete, projection complete, queue-zero.
- queue pending, retrying, failed, and dead-letter counts.
- worker, batch, timeout, and graph backend env vars.
- relevant metrics, traces, or logs.

For performance-affecting code changes, use the versioned evidence markers
required by `scripts/verify-performance-evidence.sh`.

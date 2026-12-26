<!-- docs-catalog
title: Health Checks
description: Separates process health, runtime status, indexed-data completeness, sizing, and tuning checks for Eshu operators.
type: operate
audience: operator
entrypoint: true
landing: false
-->

# Health Checks, Telemetry, Sizing, and Tuning

Health checks answer three different questions. Keep them separate.

| Question | Signal |
| --- | --- |
| Is the process alive and initialized? | `/healthz`, `/readyz`, or MCP `GET /health` |
| Is the runtime stuck, failing, or behind? | `/admin/status` on the relevant runtime |
| Is indexed data complete enough for the question? | `GET /api/v0/index-status`, `GET /api/v0/status/index`, or repository coverage |

A green process health check does not mean indexing finished. For code graph and dead-code queries, wait for `/admin/status` to report zero shared-projection backlog before treating accepted edges as graph-visible.

## Runtime Endpoints

Long-running Go runtimes expose `GET /healthz`, `GET /readyz`, `GET /admin/status`, and `GET /metrics` (MCP also exposes `GET /health`, `POST /mcp`, or legacy `GET /sse` and `POST /mcp/message`). Failed status reads return `500` with fixed bodies (`load status report failed`, `render status report failed`, or `load runtime metrics failed`) without leaking backend errors (inspect runtime logs or API `otelhttp` spans instead); caller cancellations return `499`. See [Health, Readiness, and Runtime Admin API](../reference/health-readiness.md).

### Local Compose and Kubernetes Checks

```bash
curl -fsS http://localhost:8080/healthz
curl -fsS http://localhost:8080/readyz
curl -fsS http://localhost:8080/admin/status
curl -fsS http://localhost:8081/health
curl -fsS -H "Authorization: Bearer $ESHU_API_KEY" http://localhost:8080/api/v0/index-status
```

Compose Prometheus metrics ports: API `:19464`, Ingester `:19465`, Resolution Engine `:19466`, MCP `:19468`.

```bash
kubectl get pods,services -n eshu
kubectl logs -n eshu deployment/eshu-api --tail=50
kubectl logs -n eshu statefulset/eshu --tail=50
kubectl logs -n eshu deployment/eshu-resolution-engine --tail=50
```

If API and MCP are healthy while answers lag, classify the symptom from telemetry and status before changing timeouts, worker counts, or batch sizes (see [Default Footprint and Sizing](#default-footprint-and-sizing)). Never ship lower worker counts or single-threaded queue drains as a permanent fix for concurrency or graph-write bugs.

## Telemetry Views and Signal Order

Eshu exposes four operator views: metrics (`eshu_dp_*` data-plane metrics and `eshu_runtime_*` status gauges), traces, structured JSON logs, and `/admin/status`. Every emitted metric carries `service_name` and `service_namespace` (`"eshu"` default); filter dashboards and alerts on those labels rather than `instance` or `job`. Add `compose/docker-compose.telemetry.yml` from `$ESHU_DEPLOY_CHECKOUT` for local OTLP + Jaeger (`http://localhost:16686`).

| Symptom | First signal | Next signal |
| --- | --- | --- |
| API or MCP is slow | Request metrics | Traces and runtime logs |
| Queue backlog is rising | Queue depth and oldest-age metrics | Reducer `/admin/status` |
| One repo is slow | Ingester metrics | Discovery report and collector logs |
| Graph writes are slow | Reducer and graph-write metrics | Graph backend traces/logs |
| Replay or dead-letter looks wrong | Recovery metrics | `/admin/status` and recovery logs |
| Answers look stale or graph not converging | [Freshness and Convergence](freshness-convergence.md) | Generation, queue-age, and reducer convergence panels |

## Default Footprint and Sizing

Shipped per-pod defaults in `helm/eshu/values.yaml` (all default to 1 replica; measure your corpus before committing hardware). Neo4j is Eshu's only validated graph backend ([Graph Backend Operations](../reference/graph-backend-operations.md)); notes for unvalidated local NornicDB live in [NornicDB Tuning](https://github.com/eshu-hq/eshu/blob/main/docs/internal/nornicdb/tuning.md).

| Workload (`values.yaml` key) | CPU req / limit | Memory req / limit | Storage |
| --- | --- | --- | --- |
| HTTP API (`extractedApi`) / Core API (`api`) / MCP (`mcpServer`) / Coordinator (`workflowCoordinator`) | `500m` / `2` | `2 GiB` / `8 GiB` | none |
| Ingester (`ingester`) | `1` / `8` | `1 GiB` / `32 GiB` | `100 GiB` workspace PVC |
| Resolution engine (`resolutionEngine`) | `500m` / `8` | `1 GiB` / `32 GiB` | none |
| Scanner worker (`scannerWorker`) | `1` / `4` | `2 GiB` / `4 GiB` | none |
| Schema bootstrap (`schemaBootstrap`) | `100m` / `1` | `128 MiB` / `1 GiB` | none |
| Optional collectors | `250m` req | `512 MiB` req | none |

- **Growth drivers & external DBs:** Repo count/size drives ingester PVC, Postgres facts/content, and graph size; commit frequency drives generations and reducer queue depth; optional collectors grow facts/graph/reducer work; concurrent users/assistants drive API/MCP CPU and Neo4j read load. Postgres (`pg_trgm` required) grows with retained generations and indexes ([Postgres Operations](../reference/postgres-operations.md)); Neo4j needs page cache for hot store + indexes and heap for large traversals.
- **Laptop Docker Compose:** Runs ~10 containers (profile-gated workflow coordinator); Neo4j defaults to 512 MiB heap and 512 MiB page cache (`compose/docker-compose.neo4j.yml`). Allocate 2–4 vCPU and 8–16 GiB RAM for small-corpus evaluation, raising Neo4j memory before indexing a large corpus.

## Tuning Playbook: Stale Answers, Neo4j, Fairness, and Memory

- **Stale answers & slow indexing:** Check `GET /api/v0/index-status`, `GET /api/v0/status/index`, `GET /admin/status`, and ingester/resolution-engine logs. Wait or inspect repo access/discovery while ingester processes; inspect reducer logs, queue age, graph-write latency, and Postgres pool pressure when `pending`/`retrying` > 0; inspect exact `failure_class` before replaying `failed`/`dead_letter` items; capture exact question/repo/entity/evidence gap if queues are clean but answers look wrong. For slow indexing, capture a discovery report (`eshu index /path/to/repo --discovery-report /tmp/eshu-discovery-advisory.json`) and exclude generated, vendored, or archived trees via `.eshuignore` or `.eshu/discovery.json` before raising global timeouts.
- **Graph write timeouts & Neo4j tuning:** Collect failing phase/label, row count, grouped statement count, timeout, queue state, backend version, and Eshu commit before adjusting `ESHU_CANONICAL_WRITE_TIMEOUT` (compare against `eshu_dp_neo4j_query_duration_seconds`; QA baselines average single-digit to tens of ms). Size `server.memory.pagecache.size` to hold `/data` + indexes (check hit ratio first) and set `server.memory.heap.initial_size` == `max_size` (raise on GC pauses or traversal OOMs). Raise `ESHU_NEO4J_MAX_CONNECTION_POOL_SIZE` / `ESHU_NEO4J_CONNECTION_ACQUISITION_TIMEOUT` only when traces show connection wait; tune `ESHU_NEO4J_SOCKET_CONNECT_TIMEOUT`, `VERIFY_TIMEOUT`, and `MAX_CONNECTION_LIFETIME` only for network/LB idle drops. After a Neo4j restore or wipe, reapply schema before rebuilding ([Rebuild the Graph from Facts](graph-rebuild-from-facts.md)).
- **Collector fairness & provider backpressure:** Weighted round-robin (`fairness_weight`, default `1`) lives in the dispatcher while claim SQL stays FIFO per family/instance. Watch `eshu_dp_workflow_claim_retries_total{failure_class}`, `eshu_dp_workflow_claim_provider_throttle_total{outcome}`, `eshu_dp_workflow_claim_lease_age_seconds`, and `eshu_dp_workflow_claim_attempt_budget_exhausted_total`: on rising retries inspect `failure_class` (do not bump `fairness_weight`); on `outcome=retry_after_honored` let that family back off on its own stream; if one family crowds others, split into more instances of that family rather than cutting global workers; inspect stalling collectors when lease age approaches TTL.
- **High memory & required evidence:** Check `docker stats` or `kubectl -n eshu top pods`. On Neo4j, working set well above heap + page cache points to off-heap memory. On local NornicDB, confirm `NORNICDB_SEARCH_BM25_ENABLED=false`, `NORNICDB_SEARCH_VECTOR_ENABLED=false`, `NORNICDB_PERSIST_SEARCH_INDEXES=false`, and `NORNICDB_EMBEDDING_ENABLED=false`. Before changing knobs, record corpus size, backend/version, schema state, warm vs. clean volume, collector/projection/queue-zero timings, queue counts, env vars, and metrics/logs/traces (use `scripts/verify-performance-evidence.sh` markers for code PRs).

## Graph Backend Data Loss

On both Neo4j and local NornicDB, graph storage is rebuildable projection state (never delete Postgres unless doing a full source recollection):

1. Confirm Postgres is healthy and API/MCP fail because the graph backend cannot start.
2. Preserve graph volume/pod logs if forensic review is needed.
3. Recreate only the graph data directory or PVC.
4. Run schema bootstrap with `ESHU_GRAPH_SCHEMA_FORCE_REAPPLY=true` (required because the Postgres schema marker would otherwise skip graph DDL).
5. Rebuild projection from preserved Postgres facts ([Rebuild the Graph from Facts](graph-rebuild-from-facts.md)).
6. Verify `GET /api/v0/index-status` reports `status=healthy` and zero `pending`, `retrying`, `failed`, and `dead_letter` items.
7. Capture public-safe proof with `scripts/verify-hosted-backup-restore-proof.sh` when required for rollout or incident proof.

## Reference

- [Telemetry Overview](../reference/telemetry/index.md)
- [Metrics](../reference/telemetry/metrics.md)
- [Ingestion and Collector Metrics](../reference/telemetry/metrics-ingestion-collectors.md)
- [Reducer and Storage Metrics](../reference/telemetry/metrics-reducer-storage.md)
- [Traces](../reference/telemetry/traces.md)
- [Logs](../reference/telemetry/logs.md)
- [Postgres Operations](../reference/postgres-operations.md)
- [Graph Backend Operations](../reference/graph-backend-operations.md)
- [Operator Overview Grafana Dashboard](https://github.com/eshu-hq/eshu/blob/main/docs/dashboards/eshu-operator-overview.json) (`docs/dashboards/eshu-operator-overview.json`)

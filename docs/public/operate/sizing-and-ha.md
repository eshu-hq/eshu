<!-- docs-catalog
title: Sizing and HA Limitations
description: Stateless vs. stateful component architecture, reference sizing envelopes, Postgres and Neo4j scaling, backup boundaries, and honest 0.x HA caveats.
type: operate
audience: evaluator, operator
entrypoint: true
landing: false
-->

# Sizing and HA Limitations

Use this guide when sizing a self-hosted Eshu deployment and evaluating high
availability, failover behavior, and backup/restore boundaries. All sizing
figures below are grounded in shipped Helm defaults, local benchmarks
([Local Performance Envelope](../reference/local-performance-envelope.md)), and
measured QA baselines ([Graph Backend Operations](../reference/graph-backend-operations.md))
— measure against your own repository corpus before locking production capacity.

## Component Architecture: Stateless vs. Stateful

| Component | State model | Horizontal scaling | Coordination / lease mechanism |
| --- | --- | --- | --- |
| `eshu-api` (`Deployment`) | Stateless | Scale replicas freely for HTTP/Console read load | Separate Postgres writer/reader pools (`ESHU_POSTGRES_READ_DSN` / `ESHU_POSTGRES_READ_MEMBERS`). |
| `eshu-mcp` (`Deployment`) | Stateless | Scale replicas freely for assistant concurrency | Shares the same read-routing contract as `eshu-api`. |
| `eshu-webhook` (`Deployment`) | Stateless | Scale replicas freely for webhook intake | Verifies signatures and hands off durable triggers; never parses or writes Neo4j. |
| `eshu-scanner-worker` (`Deployment`) | Stateless | Scale replicas for CPU/memory-heavy SBOM/image scans | Claim-driven via workflow claim plane. |
| `eshu-reducer` 4 worker lanes (`Deployment`) | Stateless | Scale each disjoint lane independently on queue depth | `fact_work_items` claims via ordered `FOR NO KEY UPDATE` + scope advisory fences; optional `ESHU_POSTGRES_READ_ROUTING=lsn-fenced` standby offload. |
| `eshu-reducer` maintenance lane (`Deployment`) | Singleton-coordinated | Keep **1 steady-state replica** (`ESHU_REDUCER_WORKERS=0`, `ESHU_REDUCER_MAINTENANCE_ENABLED=true`) | `*maintgate.Gate` (`MaxConcurrent=2`, pauses when replica `replay_lag > 60s` or index build active, `60s` statement timeout). |
| `eshu-ingester` (`StatefulSet`) | Stateful (workspace PVC) | Scale horizontally via `ingester.replicas` (sharded by StatefulSet ordinal on K8s) | Mounts persistent workspace PVC (`100 GiB` default); emits facts to Postgres. |
| `eshu-workflow-coordinator` (`Deployment`) | Singleton-coordinated | **1 replica** is the tested shape (2nd replica is safe via per-instance Postgres advisory locks, without adding throughput) | Per-instance advisory locks and claim lease expiry. |
| PostgreSQL 18 (`pg_trgm`) | **Authoritative stateful store** | Vertical scale + read standbys for API/MCP/reducer offload | Single writable primary; WAL-checkpointed standby reads. |
| Neo4j 5.23+ | **Rebuildable projection store** | Vertical scale (Community) or Neo4j Enterprise/Aura cluster | Bolt driver; canonical graph writer is `eshu-reducer` / projector. |

## Reference Sizing Envelopes

| Profile | Workload shape | Suggested starting resources | Notes |
| --- | --- | --- | --- |
| Local SQLite (`eshu local`) | 1 active repo (~5k–20k files), zero Docker | 2–4 vCPU, < 250 MiB RAM | Measured on Apple M4 Pro: 4.9k-file repo indexes in `6.8s` cold / `360ms` 1-file incremental at `154 MiB` max RSS. |
| Local Docker Compose | Evaluation / small multi-repo corpus | 2–4 vCPU, 8–16 GiB RAM | Runs ~10 containers; Neo4j defaults to `512 MiB` heap + `512 MiB` page cache. |
| Small team / POC (Helm defaults) | ~10–50 repos, 1 replica per service | API/MCP/Coordinator: `500m`/`2 GiB` req (`2`/`8 GiB` lim); Ingester: `1`/`1 GiB` req (`8`/`32 GiB` lim) + `100 GiB` PVC; Reducer: `500m`/`1 GiB` req (`8`/`32 GiB` lim); Collectors: `250m`/`512 MiB` req | Shipped defaults in `helm/eshu/values.yaml`. Pair with managed Postgres + Neo4j. |
| Production / Growth (4+1 reducer lanes) | Hundreds–thousands of repos + cloud/supply-chain collectors | 4 disjoint reducer worker lanes (`reducer-vuln-impact`, `reducer-code-search`, `reducer-cloud-infra`, `reducer-correlation`) + 1 maintenance lane; Postgres primary + >= 2 read standbys; Neo4j page cache >= 1.5x store+indexes | QA baseline (12,363 scopes, 92.9M Postgres facts, 1.3M Neo4j nodes / 3.1M edges): Neo4j `/data` = `7.4 GiB`, peak RSS `39.6 GiB`, peak 5m CPU `0.5` cores. |

### PostgreSQL Connection Budget Formula

Size Postgres `max_connections` for a **simultaneous rolling restart burst**,
not steady-state active connections (default `ESHU_POSTGRES_MAX_OPEN_CONNS=30`,
plus 1 dedicated secret-lines advisory-lock connection per reducer):

```text
sum(writer-facing share of ESHU_POSTGRES_MAX_OPEN_CONNS)
  + (reducer replicas * 1)
  + reserved/admin headroom (superuser_reserved_connections, psql, eshu-admin)
  <= Postgres max_connections
```

Lower `ESHU_POSTGRES_MAX_OPEN_CONNS` on low-concurrency collectors (which hold
1–2 connections steady) before raising `max_connections` or introducing a
connection pooler. See [Postgres Operations](../reference/postgres-operations.md#burst-sizing-inequality).

## Backup and Recovery Boundaries

- **PostgreSQL (RPO/RTO critical):** Holds all authoritative facts
  (`fact_records`, 8-family LIST partitioned), queues (`fact_work_items`),
  identity/RBAC tables, and `governance_audit_events`. Run continuous WAL
  archiving (PITR) plus scheduled snapshots.
- **Neo4j (rebuildable projection):** Can be reconstructed from PostgreSQL facts
  at any time by recreating the volume, running `eshu-bootstrap-data-plane` with
  `ESHU_GRAPH_SCHEMA_FORCE_REAPPLY=true`, and running
  [Rebuild the Graph From Facts](graph-rebuild-from-facts.md). Keep Neo4j
  snapshots anyway to shorten RTO on large graphs.

## Honest 0.x HA Limitations and Caveats

Review these explicit 0.x operational boundaries before committing to strict HA
SLAs:

1. **Single-primary PostgreSQL and failover lineage latch:** Eshu supports a
   single writable Postgres primary (not active-active multi-primary). In-place
   restarts on the same cluster timeline recover automatically, but **promoting
   a standby to a new WAL timeline latches writer lineage refusal**
   (`postgres.writer.lineage` `outcome=latched`, `/readyz` fails, auth returns
   `503`) until pods are deliberately restarted. Automate pod rollout or include
   a restart step in your Postgres failover runbook.
2. **Static direct-standby fleet membership:** When using
   `ESHU_POSTGRES_READ_MEMBERS`, membership is fixed at process startup. A
   restarted or newly provisioned standby stays ineligible until API/MCP/reducer
   pods restart, and a 1-member inventory has no read redundancy (fails closed
   if that standby is lost).
3. **Neo4j Community Edition is single-instance:** Neo4j Community Edition does
   not include Raft clustering. True zero-downtime graph HA requires Neo4j
   Enterprise / AuraDB clustering over Bolt routing; with single-instance Neo4j
   Community, graph node failure incurs snapshot-restore or rebuild-from-facts
   downtime for graph-backed queries (while Postgres-backed status/content
   checks stay healthy).
4. **Single-writer and advisory-lock pause windows:** Schema bootstrap
   (advisory lock `(5318,0)`), bulk-load finalization (`(5318,1)`/`(5318,2)`),
   workflow coordinator claims, and the maintenance reducer lane use PostgreSQL
   advisory locks and bounded leases to guarantee deterministic, conflict-free
   writes. If a lock-holding node dies abruptly without TCP close, takeover
   waits for `ESHU_POSTGRES_DEAD_CLIENT_TIMEOUT` (default `1m`) or lease expiry.
5. **No active-active multi-region deployment:** Eshu 0.x is designed for
   single-region deployment (multi-AZ within one region via managed Postgres +
   clustered Neo4j). Cross-region active-active replication is not supported.
6. **Unproven scale-lab bounds:** Several absolute throughput targets
   (large-corpus `graph_rebuild_seconds`, `50K`-fact reducer bulk writes, and
   full-corpus memory budgets) remain operator-gated pending calibrated
   scale-lab baselines ([Local Performance Envelope](../reference/local-performance-envelope.md#manual-gates-and-open-evidence)).

## Related Docs

- [Health Checks, Telemetry, Sizing, and Tuning](health-checks.md)
- [Service Runtimes](../deployment/service-runtimes.md)
- [Postgres Operations](../reference/postgres-operations.md)
- [Graph Backend Operations](../reference/graph-backend-operations.md)
- [Upgrades, Migrations, and Rollback](upgrades-and-rollback.md)

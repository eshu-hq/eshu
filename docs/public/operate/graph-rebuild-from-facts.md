<!-- docs-catalog
title: Rebuild the Graph From Facts
description: The disaster-recovery procedure for backing up Postgres, restoring state, and reconstructing Eshu's graph from preserved Postgres facts.
type: operate
audience: operator
entrypoint: false
landing: false
-->

# Backup, Restore, and Rebuild the Graph from Facts

Back up Postgres. Rebuild the graph. Eshu's graph is a derived projection of Postgres rows (facts, content, queues, and scope/generation bookkeeping). Nothing in Neo4j is the sole copy of anything. Graph-backend replication and multi-region graph storage remain deferred until rebuild-from-facts misses a measured recovery time objective.

## What to Back Up and Restore Order

| Store | Back up? | Why |
| --- | --- | --- |
| Postgres (facts, queues, status, content, read models, auth/audit) | **Yes, always** | Sole authoritative copy (use managed PITR, pgBackRest/WAL-G, or `pg_dump --format=custom --no-owner`; Compose host port `15432`). |
| Secrets (API keys, auth data-encryption key, collector creds, SSO) | **Yes** | Postgres stores encrypted credentials that require the same auth data-encryption key after restore. |
| Neo4j graph | Optional | Rebuildable from Postgres facts (a backup only shortens RTO). |
| Ingester workspace PVC | No | Collectors re-clone on next sync. |

Restore order (RPO is set by Postgres backups; RTO is dominated by graph rebuild; `scripts/dev/restore-eshu-backup.sh` is a pointer only — use your DB tooling directly):
1. Stop all Eshu writers (API, MCP, ingester, projector, resolution engine, coordinator, collectors).
2. Restore Postgres (`pg_restore --clean --if-exists --no-owner` or PITR) and restore the same secrets (especially the auth data-encryption key).
3. Run schema migrations forward-only (restore into the same or newer Eshu version, never older).
4. Wipe the graph volume, force-reapply graph schema, and run the rebuild procedure below.
5. Start workers, wait for queue drain, and verify via [Health Checks](health-checks.md) and real queries.

## When to Wipe Before Rebuilding

Projection writes use `MERGE` (idempotent, never deletes). Always **wipe** (recreate the Neo4j volume/database rather than issuing delete queries; Eshu's recovery package holds no graph-write credentials) whenever the graph may hold state newer than restored Postgres or returned wrong results. Skip the wipe only if the graph is already gone or empty.

## Rebuild Procedure

Run Compose commands from `$ESHU_DEPLOY_CHECKOUT` (`COMPOSE_FILE=compose/docker-compose.yaml` or `compose/docker-compose.neo4j.yml`). On Kubernetes, scale writers to 0, recreate the Neo4j database/PVC, then scale back up.

1. **Stop graph writers (leave `postgres` running):**
   ```bash
   docker compose stop eshu mcp-server ingester resolution-engine projector \
     workflow-coordinator component-extension-collector
   ```
2. **Restore Postgres** (if applicable), then **wipe the graph** (if not already empty):
   ```bash
   docker compose rm -sf neo4j
   docker volume rm "$(docker compose config --format json | jq -r '.name')_neo4j_data"
   docker compose up -d neo4j
   ```
3. **Force-reapply graph schema (mandatory — leaving this out silently writes into an unindexed graph because `graph_schema_applications` in Postgres still reports applied):**
   ```bash
   ESHU_GRAPH_SCHEMA_FORCE_REAPPLY=true docker compose up db-migrate
   docker compose logs db-migrate | rg 'bootstrap.graph.(applied|force_reapply)'
   ```
   Confirm `graph schema applied` (not `already applied`), then unset `ESHU_GRAPH_SCHEMA_FORCE_REAPPLY` afterwards (re-running `CREATE CONSTRAINT` on a surviving graph costs minutes per constraint).
4. **Start API only (keep projection workers stopped so the safety fence does not race live reducer leases):**
   ```bash
   docker compose start eshu
   curl -fsS "http://localhost:${ESHU_HTTP_PORT:-8080}/health"
   ```
5. **Trigger rebuild (requires an all-scopes admin token, `reason`, and fresh `idempotency_key` recorded in `admin_replay_requests`):**
   ```bash
   curl -fsS -X POST "http://localhost:${ESHU_HTTP_PORT:-8080}/api/v0/admin/recover-generations" \
     -H 'content-type: application/json' -H "authorization: Bearer $ESHU_API_KEY" \
     -d '{"all_scopes":true,"reason":"graph rebuild from preserved facts","idempotency_key":"dr-rebuild-2026-08-12"}'
   ```
   With `ESHU_AUTO_GENERATE_API_KEY=true`, read the key via `docker compose exec -T eshu sh -lc 'sed -n "s/^ESHU_API_KEY=//p" /data/.eshu/.env'`. Start workers only after acceptance:
   ```bash
   docker compose start ingester projector resolution-engine mcp-server
   ```
   If refused due to a live reducer lease, keep workers stopped until expiry and retry with a new `idempotency_key`. Check `skipped_scopes` (`no_recoverable_generation`, `newest_generation_not_failed`, `no_active_generation`, `unknown_scope`; logged on `recover-generations completed`, counted in `eshu_dp_recovery_scopes_skipped_total`, audited as `recover_generations_accepted_partial` vs. `recover_generations_accepted`) and dedup-clear counters (`reducer_work_deleted`, `shared_intents_reopened`, `readiness_phases_cleared`, `generations_retired`, `shared_projection_acceptance_cleared`). Reusing an old rebuild's `idempotency_key` returns `duplicate: true` without the five counters; reusing a scoped recovery key returns `409`.
6. **Watch drain and verify:** Poll `GET /api/v0/index-status` until `pending`, `retrying`, `failed`, and `dead_letter` are all `0` and `shared_projection_intents` has zero open rows, then run a real query. On collector-off stacks, convergence is driven by reducer obligation/producer/backstop loops (not an ingester startup sweep).

### Delta-active scopes

A git repo last synced by push webhook typically has a delta active generation (changed files only; Postgres content stays complete, while a post-wipe rebuild restores only changed files until a full generation activates). Refinalize reports `delta_active_scopes` and `reindex_requests_written`:
- `reindex_requested` (git default-branch scopes): writes per-repo reindex watermarks in `repository_reindex_requests`. Run scheduled sync cycles with `ESHU_REPO_SCHEDULED_SYNC_ENABLED=true`, `ESHU_REPO_RECONCILE_INTERVAL_HOURS=0`, and `ESHU_REPO_RECONCILE_MAX_PER_CYCLE` (`10` default or `0` uncapped; `ESHU_WEBHOOK_TRIGGER_HANDOFF_ENABLED` may stay `true`), then restore settings once satisfied (`eshu_dp_collector_reconciliation_full_snapshots_total{reason="repository_reindex_requested"}`).
- `reindex_unsupported` (pinned git refs or non-git collectors): pinned refs get a full snapshot on next scheduled sync; non-git scopes need a full collection from their collector.

### Interrupted Rebuilds, Known Residual Differences, and Timing

- **Interruption:** Keep workers stopped and re-run step 5 with a new `idempotency_key` (waits up to 5m for killed leases; no second wipe needed; re-issuing mid-drain clears dedup state and lengthens drain, so wait for stall before re-issuing).
- **What the rebuild does not yet restore identically:** Fleet-wide canonical quiescence restores all owned `CALLS` (116/116), `CORRELATES_DEPLOYABLE_UNIT` (8/8), `HANDLES_ROUTE` (4/4), and `RUNS_IN` (4/4) edges in clean and interrupted runs. Measured residual differences remain small (2 missing / 3 extra nodes and 4 missing / 5 extra edges in workload-instance/platform/deployment-evidence materialization out of ~2,530 nodes / ~3,309 edges), so whole-graph byte-identical parity is not yet claimed.
- **Timing:** There is no published RTO bound. One single-sample full drain (both queues) on the 1.4 MB Compose fixture corpus (67 scopes, 3,866 facts) took `341 s` (`scripts/verify/graph-rebuild-from-facts.sh`; see [Local Performance Envelope and SLO Contract](../reference/local-performance-envelope.md#graph-rebuild-from-facts-graph_rebuild_seconds)). Size RTO by measuring your own corpus.

## Related Pages

- [Hosted Backup and Restore Proof](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/backup-restore-proof.md)
- [Health Checks and Telemetry](health-checks.md)
- [Health, Readiness, and Runtime Admin API](../reference/health-readiness.md)
- [Reconciliation Sweep](../reference/reconciliation-sweep.md#per-repository-reindex-requests)

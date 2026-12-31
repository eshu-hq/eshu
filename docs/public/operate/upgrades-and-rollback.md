<!-- docs-catalog
title: Upgrades, Migrations, and Rollback
description: How Eshu applies PostgreSQL and Neo4j schema migrations, pre-upgrade backup steps, rolling vs. non-rolling upgrade rules, and rollback constraints.
type: operate
audience: operator
entrypoint: true
landing: false
-->

# Upgrades, Migrations, and Rollback

Treat Eshu upgrades as coordinated data-plane changes: application images,
PostgreSQL schema, Neo4j constraints/indexes, and worker contracts move
together. For chart-level Helm commands and GitOps rollout manifests, see the
companion [eshu-deploy Upgrade and Rollback guide](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/upgrades-rollbacks.md).

## Schema Migration Architecture

Eshu separates schema application from long-lived workloads:

- **Embedded immutable SQL migrations:** Numbered `.sql` files in
  `go/internal/storage/postgres/migrations/` (`001_baseline.sql`,
  `002_baseline_public_only.sql`, `003+` incremental migrations) are embedded
  into the core binary. Shipped `.sql` files are immutable and verified by
  SHA-256 checksum.
- **Migration ledger (`eshu_schema_migrations`):** Records each applied file by
  `(path, variant, checksum_sha256)`. Subsequent runs skip recorded files and
  fail closed before pending DDL if an already-applied checksum drifts.
- **Schema bootstrapper (`eshu-bootstrap-data-plane`):** One-shot binary run by
  Docker Compose (`db-migrate`) or the Helm `schema-bootstrap` Job. It runs:
  1. PostgreSQL migrations under a session advisory lock (single bootstrapper at
     a time; waiting runs retry up to `ESHU_SCHEMA_BOOTSTRAP_OWNERSHIP_WAIT`,
     default `3m`). Individual lockable statements use `ESHU_SCHEMA_LOCK_TIMEOUT`
     (default `5s`) with backoff against `ESHU_SCHEMA_LOCK_RETRY_BUDGET`
     (default `3m`). `CREATE INDEX CONCURRENTLY` / `DROP INDEX CONCURRENTLY`
     statements disable `lock_timeout` so long online builds do not restart from
     zero; failed concurrent builds leave an invalid index that the next run
     drops by name before retrying.
  2. Neo4j graph constraints and indexes (retiring obsolete constraints first,
     skipping already-present objects).
  3. Fingerprint recording in PostgreSQL `graph_schema_applications`, listing
     the applied fingerprint and any compatible older writer fingerprints.
- **Offline inspection:** Inspect embedded definitions without database or graph
  access before upgrading:

  ```bash
  eshu-bootstrap-data-plane --postgres-migration-inventory
  eshu-bootstrap-data-plane --graph-schema-inventory
  ```

- **Readiness and startup fencing:** API, MCP, ingester, and resolution-engine
  pods verify `status_schema` in `/readyz` and refuse to start if the latest
  `graph_schema_applications` marker is missing or does not list their compiled
  fingerprint as compatible. Ingester and projector pods also recheck the marker
  roughly every 30 seconds on their write path.
- **One-shot seeding (`eshu-bootstrap-index`):** Used only for initial seeding
  or controlled recovery — never as a steady-state upgrade runner. It acquires
  bulk-load advisory locks and defers `content_file_secret_lines` trigger
  derivation via session settings, so it must **not** run through a
  transaction-mode connection pooler (see
  [Bootstrap Runtime Services](../deployment/service-runtimes-bootstrap.md)).

## Pre-Upgrade Checklist and Backups

1. **Pin versions and render manifests:** Pin the immutable Helm chart version
   and container image tags/digests, then run `helm template` and `helm lint`
   against your production values file.
2. **Back up PostgreSQL first (authoritative store):** Confirm a fresh
   PostgreSQL snapshot or point-in-time recovery (PITR) point before running
   `eshu-bootstrap-data-plane`. Postgres owns all facts, queues, identity/RBAC
   tables, and audit logs.
3. **Back up Neo4j for fast rollback (optional for durability):** Neo4j holds
   rebuildable projection state that can be reconstructed from Postgres facts
   ([Rebuild the Graph From Facts](graph-rebuild-from-facts.md)), but a Neo4j
   backup avoids rebuild time during a rollback.
4. **Check steady-state health and queue drain:** Verify
   `GET /api/v0/status/index` and `/admin/status` for unexpected `failed` or
   `dead_letter` items and high queue age.
5. **Inspect release notes for non-rolling fences:** Check whether the target
   release introduces:
   - a new numbered SQL migration in `go/internal/storage/postgres/migrations/`
     (especially large backfills or `CREATE INDEX CONCURRENTLY` builds that may
     require raising the `schema-bootstrap` Job `activeDeadlineSeconds` above
     the default `600s`), or
   - an incompatible graph schema marker (empty `compatible` fingerprint list)
     or non-rolling reducer contract change.

## Upgrade Procedures

### Standard Rolling Upgrade (Additive / Compatible Releases)

For releases whose migrations are additive and whose graph schema marker marks
the outgoing writer fingerprint compatible:

```bash
# 1. Validate rendered manifests
helm lint "$ESHU_DEPLOY_CHECKOUT/helm/eshu" -f values.eshu.yaml

# 2. Apply upgrade (pre-upgrade hook runs eshu-bootstrap-data-plane)
helm upgrade eshu "$ESHU_DEPLOY_CHECKOUT/helm/eshu" \
  --namespace eshu \
  -f values.eshu.yaml

# 3. Watch schema Job and workload rollouts
kubectl get jobs,pods -n eshu
kubectl rollout status deployment -n eshu --timeout=10m
```

Verify post-upgrade health across `/healthz`, `/readyz`, `/admin/status`, and
`GET /api/v0/status/index`. If a connection pooler sits in front of Postgres,
ensure it forwards session parameters such as `eshu.infra_inventory_writer`
(e.g., PgBouncer `track_extra_parameters`).

### Non-Rolling Upgrade (Incompatible Schema or Reducer Contract Cutover)

Because the Helm `schema-bootstrap` pre-upgrade hook records the new marker
while old pods are still running — and the resolution engine checks its graph
schema marker at startup only — upgrades with an empty graph-schema
compatibility list or non-overlapping reducer write contracts require stopping
writers first:

```bash
# 1. Scale writer workloads to zero
kubectl scale statefulset -l app.kubernetes.io/component=ingester --replicas=0 -n eshu
kubectl scale deployment -l app.kubernetes.io/component=resolution-engine --replicas=0 -n eshu
kubectl wait --for=delete pod -l app.kubernetes.io/component=resolution-engine --timeout=6m -n eshu

# 2. Confirm zero unexpired reducer leases before starting upgrade
psql "$ESHU_POSTGRES_DSN" -v ON_ERROR_STOP=1 -c \
  "SELECT count(*) FROM fact_work_items
   WHERE stage = 'reducer'
     AND status IN ('claimed', 'running')
     AND claim_until > clock_timestamp();"

# 3. Run helm upgrade only after the query returns 0
helm upgrade eshu "$ESHU_DEPLOY_CHECKOUT/helm/eshu" --namespace eshu -f values.eshu.yaml
```

For Docker Compose upgrades, stop long-lived writer services (and wait for any
active `eshu-bootstrap-index` run to finish), run `db-migrate`
(`eshu-bootstrap-data-plane`), then start the upgraded services.

## Rollback Rules and Constraints

PostgreSQL migrations in Eshu are **forward-only** — there is no automated
`down.sql` downgrade engine. Choose the rollback path based on what the upgrade
changed:

| Upgrade type | Rollback path | Notes |
| --- | --- | --- |
| Application-only or additive/compatible schema change | `helm history eshu -n eshu` then `helm rollback eshu <revision> -n eshu` | When the older graph fingerprint is in the marker's compatible list, `eshu-bootstrap-data-plane` skips graph DDL and older pods resume cleanly. Additive Postgres tables/columns remain harmlessly in place. |
| Forward-only Postgres contract fence or incompatible graph schema | **Stop all writers** -> restore pre-upgrade PostgreSQL backup -> restore Neo4j backup (or wipe Neo4j, set `ESHU_GRAPH_SCHEMA_FORCE_REAPPLY=true`, and rebuild from facts) -> deploy prior Helm revision -> restart writers. | Do **not** run a Helm-only rollback across a forward-only contract fence; older reducers may endlessly requeue or fail to update newer rows. |
| Neo4j-only corruption or volume loss | Keep Postgres intact -> recreate Neo4j volume -> run `eshu-bootstrap-data-plane` with `ESHU_GRAPH_SCHEMA_FORCE_REAPPLY=true` -> follow [Rebuild the Graph From Facts](graph-rebuild-from-facts.md). | No Postgres restore is required if Postgres is intact. |

Always verify after rollback that the `schema-bootstrap` Job reaches `Complete`,
all pods report `/readyz` healthy, and `GET /api/v0/status/index` reports zero
unexpected `failed` or `dead_letter` queue items.

## Related Docs

- [Bootstrap Runtime Services](../deployment/service-runtimes-bootstrap.md)
- [Service Runtimes](../deployment/service-runtimes.md)
- [Rebuild the Graph From Facts](graph-rebuild-from-facts.md)
- [Sizing and HA Limitations](sizing-and-ha.md)
- [eshu-deploy Upgrade and Rollback](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/upgrades-rollbacks.md)

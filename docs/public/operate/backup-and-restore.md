<!-- docs-catalog
title: Back up and restore Eshu
description: What to back up (Postgres is authoritative, the graph is rebuildable), how to take Postgres backups, and the order to restore in.
type: operate
audience: operator
entrypoint: false
landing: false
-->

# Back up and restore Eshu

Back up Postgres. Rebuild the graph.

Everything in Eshu's Neo4j graph is derived from rows in Postgres: facts,
content, queue state, and the scope and generation records that say which facts
are current. Postgres is the authoritative store. The graph is a projection you
can throw away and rebuild, as long as Postgres survives.

## What to back up

| Store | Back up? | Why |
| --- | --- | --- |
| Postgres (facts, queues, status, content, read models, auth and audit tables) | **Yes, always** | It is the only authoritative copy. Losing it means re-collecting every source. |
| Neo4j graph | Optional | It is rebuilt from Postgres facts. A graph backup only shortens recovery time. |
| Secrets you supply (API keys, the auth data-encryption key, collector credentials, SSO settings) | **Yes**, in your secret manager | Postgres stores some credentials encrypted with the auth data-encryption key. Without the same key, those rows can't be decrypted after a restore. |
| Ingester workspace volume (cloned repositories) | No | Collectors re-clone on the next sync. |

## Take Postgres backups

Use the backup tooling you already trust for PostgreSQL. Eshu has no special
requirements beyond a consistent snapshot of the whole database.

- **Managed Postgres** (Amazon RDS, Cloud SQL, Azure Database): turn on
  automated backups with point-in-time recovery (PITR) and set a retention
  window that matches your recovery point objective (RPO).
- **Self-managed Postgres:** use continuous WAL archiving with a tool such as
  pgBackRest or WAL-G for PITR, plus periodic base backups.
- **Small or laptop stacks:** a logical dump is enough.

```bash
# Logical dump of the Eshu database (custom format, compressed).
pg_dump --format=custom --no-owner \
  --dbname "postgresql://eshu:<password>@<host>:5432/eshu" \
  --file "eshu-$(date +%Y%m%d-%H%M%S).dump"
```

On the local Compose stack, Postgres publishes port `15432` on the host by
default, so `<host>:5432` becomes `localhost:15432`.

Test a restore on a schedule. Untested backups frequently fail during recovery.

## Restore order

Restore in this order. Each step depends on the one before it.

1. **Stop every Eshu writer.** Scale the API, MCP server, ingester, projector,
   resolution engine, workflow coordinator, and collectors to zero. Leave the
   databases running.
2. **Restore Postgres** with your backup tooling. For a logical dump:

   ```bash
   pg_restore --clean --if-exists --no-owner \
     --dbname "postgresql://eshu:<password>@<host>:5432/eshu" \
     eshu-20260101-020000.dump
   ```

3. **Restore the same secrets**, in particular the auth data-encryption key the
   backed-up database was written with.
4. **Run schema migration** so the restored database matches the Eshu version
   you are about to start. Migrations run forward only; restore into the same
   or a newer Eshu version, never an older one.
5. **Wipe and rebuild the graph from facts**, including the forced graph-schema
   reapply. Follow [Rebuild the graph from facts](graph-rebuild-from-facts.md)
   from step 3. Skipping the wipe leaves graph state your restored Postgres
   can't account for.
6. **Start the workers** and watch the queues drain, then verify with the
   [health checks](health-checks.md) and a few known questions.

`scripts/restore-eshu-backup.sh` is not a restore tool. It exits with a message
saying that Eshu ships no restore wrapper. Use your database tooling directly.

## Recovery time and recovery point

- **RPO** (how much data you can lose) is set by your Postgres backups. With
  PITR it can be minutes. Anything collected after the restore point is
  re-collected on the next sync.
- **RTO** (how long recovery takes) is dominated by the graph rebuild, which
  scales with the number of facts. There is no published bound. Measure it on
  your own corpus with `scripts/verify-graph-rebuild-from-facts.sh` before you
  promise one.

## Kubernetes notes

The Helm chart in [eshu-deploy](https://github.com/eshu-hq/eshu-deploy)
expects external Postgres and Neo4j that you operate, so backups belong to
those services, not to the chart. For a hosted restore drill and the evidence
packet it produces, see the
[hosted backup and restore proof](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/backup-restore-proof.md).

## Related pages

- [Rebuild the graph from facts](graph-rebuild-from-facts.md)
- [Sizing and resource footprint](sizing.md)
- [Health checks](health-checks.md)
- [Troubleshooting](troubleshooting.md)

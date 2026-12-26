# Postgres Tuning

Use this guide when Eshu is correct but the front half, queue claim path, or
content/search projection is slower than the repo-scale baseline. Tune from
evidence, not from worker count alone: a larger pool only helps when Postgres
has CPU, I/O, lock, and connection headroom.

## What Postgres Owns

Postgres is on the hot path before graph writes begin. It stores facts,
projection queues, content rows, search-index rows, status, recovery state, and
workflow-control state. The high-volume path is:

```text
discover/parse -> fact_records -> fact_work_items -> reducer/projector ->
content/search tables -> graph-backed query surfaces
```

The main hot tables are:

| Table | Why it matters |
| --- | --- |
| `fact_records` | Durable fact envelope store. Full-corpus runs load rows by `scope_id`, `generation_id`, and `fact_kind`; the 2026-11-17 census on #10880 counted 152 indexes on this table (149 partial, 115 on expressions), so write amplification and stale plans are visible here first. All 10 #10880 slice-4 impact-dedicated index drop migrations (`293`, `392`–`398`, `532a`–`532b`) have landed on `main`; re-read the post-drop count on the primary and read replica after deployment before acting on it. |
| `fact_work_items` | Reducer/projector queue table. Claim queries use `FOR UPDATE SKIP LOCKED`, status/visibility predicates, and reducer conflict fences. |
| `workflow_work_items` / `workflow_claims` | Collector workflow queue and lease state. The family queue-depth index backs per-family queue-depth gauges. |
| `content_files` / `content_entities` | Content projection and query rows. Trigram indexes make search useful but can be expensive during bulk local loads. |
| `eshu_search_index_documents` / `eshu_search_index_terms` | Persisted search-document and term index. Term upserts can dominate the tail when search indexing grows faster than reducer drain. |

## Pool Knobs

Runtimes that open Postgres through `internal/runtime.OpenPostgres` read the
same pool variables. That includes the write-heavy ingester, reducer,
projector, bootstrap, workflow, webhook, scanner-worker, and collector
processes. API and MCP open Postgres directly for read surfaces; Helm renders
the same environment variables for those deployments. The API/MCP binaries now
apply the shared pool caps (`ESHU_POSTGRES_MAX_OPEN_CONNS` and the idle/lifetime
values via `ConfigurePostgresPool`); they do not yet apply the
`ESHU_POSTGRES_PING_TIMEOUT` value (they ping with the ambient startup context).

| Variable | Default | Tune when |
| --- | --- | --- |
| `ESHU_POSTGRES_MAX_OPEN_CONNS` | `30` | Workers are blocked waiting for DB connections and Postgres still has connection, CPU, and I/O headroom. |
| `ESHU_POSTGRES_MAX_IDLE_CONNS` | `10` | Runtimes churn connections or repeatedly pay connection setup cost. Keep this at or below max open. |
| `ESHU_POSTGRES_CONN_MAX_LIFETIME` | `30m` | Connections must recycle for network, proxy, or server-side maintenance behavior. Do not lower it to mask slow queries. |
| `ESHU_POSTGRES_CONN_MAX_IDLE_TIME` | `10m` | Idle connections accumulate after bursty collector or reducer phases. |
| `ESHU_POSTGRES_PING_TIMEOUT` | `10s` | Startup readiness fails before the database is reachable on slower environments. |
| `ESHU_PG_MAX_CONNECTIONS` | `640` | Compose Postgres server-side `max_connections`, sized for the largest stack that shares this postgres (the remote-e2e collector fleet). Raise it (and provision RAM) before raising per-process pools or adding pool-holding services beyond the budget below. |

Kubernetes exposes the same knobs under each runtime's
`connectionTuning.postgres` block. The Helm helper renders them into the
`ESHU_POSTGRES_*` environment variables across deployments. Every runtime that
opens a pool bounds it to `ESHU_POSTGRES_MAX_OPEN_CONNS` — the API and MCP servers
apply the shared pool config too, so all pool holders count at the same per-process
cap when sizing.

Size each process against the server limit, not in isolation. PostgreSQL
documents `max_connections` as the server-wide concurrent connection cap and
notes that raising it increases allocated resources, including shared memory:
<https://www.postgresql.org/docs/current/runtime-config-connection.html>.

The reducer is the one exception: while its secret-lines repair rebuilds the
hardcoded-secret side table (#8833), it holds one extra connection from a
dedicated one-connection pool for the rebuild's advisory lock, so it opens up to
`ESHU_POSTGRES_MAX_OPEN_CONNS` + 1. The extra connection is open while the
repair holds the lock (a rebuild, about 42 s per 150,000 files) and briefly each
time it tries it: once at startup for the ping, and once per poll
(`ESHU_SECRET_LINES_REPAIR_POLL_INTERVAL`, default 30 s) while the side table is
not ready, which the pool closes right after. A ready side table opens no
connection on the poll. The check below counts the extra one.

Use this sizing check before raising pools:

```text
sum(pool-holding services * ESHU_POSTGRES_MAX_OPEN_CONNS) + reducers * 1
  + reserved/admin headroom (superuser_reserved_connections, psql, admin-status)
  <= Postgres max_connections
```

In local Compose this inequality is enforced by
`TestComposePostgresMaxConnectionsCoversPoolBudget`: the default
`ESHU_PG_MAX_CONNECTIONS` (640) must cover every pool-holding service at
`ESHU_POSTGRES_MAX_OPEN_CONNS` (30), one more per reducer, plus a 20-connection reserve, so adding a
pool-holder or raising the per-process pool without lifting the server ceiling
fails the build.

The same inequality governs the **embedded local Postgres** that `eshulocal`
starts for the `local_lightweight` and `local_authoritative` profiles. It is not
Compose and reads no `ESHU_PG_MAX_CONNECTIONS`; its ceiling is derived in
`internal/eshulocal` from the same three figures and enforced by
`TestEmbeddedPostgresMaxConnectionsCoversLocalPoolBudget`:

```text
5 pool-holding services * 30 per-process pool + 20 reserved/admin = 170
```

Five, and they are enumerated in `localPostgresPoolHolders` rather than counted:
the local supervisor starts `eshu-reducer` and `eshu-ingester` as children, each
MCP session adds one session `eshu-api`, and `eshu vuln-scan repo` attaches to a
running owner and launches a short-lived `eshu-api` plus `eshu-bootstrap-index`
against that same Postgres. The satellite `eshu-mcp-server` holds no pool — it
reads through the session API — so it is not listed. All five take the shared
30-connection default, so the worst case is concurrent rather than hypothetical.
The ceiling is `len()` of that list, so adding a holder raises it in the same
edit; a new local process that opens a pool must be added there.

If that inequality fails, reduce per-runtime pools or add a measured pooling layer
outside Eshu; do not raise every runtime just because one phase is slow. Deployed
servers add a restart-burst term: see [Connection Budget](postgres-connection-budget.md).

**Read 170 as a floor, not as the embedded server's fixed ceiling.** That figure
is what the formula yields at the *default* per-process pool. `eshulocal` derives
the embedded server's actual `max_connections` from the pool size you have
configured:

```text
max_connections = max(170, pool-holding services * ESHU_POSTGRES_MAX_OPEN_CONNS + 20)
```

So raising `ESHU_POSTGRES_MAX_OPEN_CONNS` also raises the embedded server's
`max_connections` — at `60`, the embedded server starts with `5 * 60 + 20 = 320`
rather than 170. Configuration can raise the ceiling and can never lower it below
the floor.

That holds only while the postmaster and every pool holder read the same value of
the knob, and two ordinary paths break that:

- `max_connections` is fixed when the embedded postmaster starts. Exporting a
  larger pool afterwards raises no ceiling on the server already running; it has
  to be restarted for the new value to take effect.
- `eshu vuln-scan repo` attaches to an already-running owner and starts
  `eshu-api` and `eshu-bootstrap-index` through `localsupervisor.ChildEnv`, which
  merges the invoking process's environment through unfiltered and does not carry
  this knob explicitly. `eshu mcp start` reaches that same `ChildEnv` through
  `RunAttachedMCPStdio` and diverges identically. An attached holder takes
  whatever is exported in *your* shell, which need not match what the owner
  started with.

So an owner running the authoritative profile — `eshu graph start`, or
`ESHU_QUERY_PROFILE=local_authoritative eshu watch .` — holds two pools,
`eshu-reducer` and `eshu-ingester`. Started at the default pool, with a
`vuln-scan` invoked at `ESHU_POSTGRES_MAX_OPEN_CONNS=60`, it demands at least
`2 * 30 + 2 * 60 + 20 = 200` against a server fixed at 170, and `260` once an
`eshu mcp` session attaches from that same shell and takes the 60 too.

That is the configuration to size for, and the only one where this divergence
arises: `eshu vuln-scan repo` requires the authoritative profile — it refuses to
attach to a lightweight owner, and pins the profile when it starts one itself —
so a plain `eshu watch .` never reaches the two-holder `vuln-scan` shape. Export
the knob before starting the owner, and keep it consistent across every process
that attaches to it.

## Planner Cost Knobs (`random_page_cost`)

`random_page_cost` tells the planner how expensive a random (non-sequential)
page fetch is relative to a sequential one. Postgres ships `4.0`, a
**spinning-disk** ratio: it prices a random heap visit ~4x a sequential read.
On SSD/NVMe the real ratio is close to 1, so `4.0` over-prices random access and
suppresses index plans that would win on flash storage.

### What Eshu already sets

Eshu's local Compose Postgres runs SSD-tuned (see `compose/docker-compose.yaml` and
`compose/docker-compose.neo4j.yml` under `$ESHU_DEPLOY_CHECKOUT`; the stack
moved to eshu-deploy under #8871):

| Setting | Compose value | Postgres default |
| --- | --- | --- |
| `random_page_cost` | `1.1` | `4.0` |
| `effective_io_concurrency` | `200` | `1` |

These are **not** rendered into the Helm/production values: a self-hosted
deployment points Eshu at the operator's own Postgres, and Eshu does not force
planner cost settings on storage it does not control. The B-7 golden-corpus gate
runs the whole pipeline against the Compose Postgres at `random_page_cost=1.1`
and passes, so `1.1` is correctness-safe across the corpus; the question this
section answers is only *when it is performance-safe* on your storage.

### Why it matters for Eshu's read path

Several bounded read queries fetch a capped, ordered candidate set whose ordering
matches a covering/partial index, so an ordered index scan can skip an explicit
`Sort` and terminate after the `LIMIT` -- but only if the planner *chooses* that
plan, which is cost-sensitive. The clearest measured case is the #5490
K8sResource candidate fetch
(`go/internal/query/content_reader_k8s_select_candidates.go`, migration
`077_content_entities_k8s_select_partial_index.sql`); full ladder in
(#5490):

| `random_page_cost` | Plan | Mean exec (ms) |
| --- | --- | ---: |
| `4.0` (Postgres default) | keeps `content_entities_repo_idx` + explicit `Sort` -- new index **not** chosen | 8.20 |
| `1.1` (SSD recommendation) | **naturally** picks the ordered `Index Scan`, no `Sort` | 1.85 |

Same query, same data, byte-identical result set -- only the plan changes.

### No-regression spot-check (representative shapes, SSD)

To confirm the knob does not regress other query shapes, three representative
shapes were measured on a throwaway `postgres:16` seeded with the #5490
worst-case partition (18,000 `content_entities` rows, 6,000 K8sResource in one
repo), Apple M4 Pro / SSD, 5 warm `EXPLAIN ANALYZE` runs each:

| Query shape | `4.0` plan / mean | `1.1` plan / mean | Effect |
| --- | --- | --- | --- |
| K8sResource ordered candidate fetch (`LIMIT 5001`) | `Sort` / ~9.8 ms | partial-index `Index Scan`, no `Sort` / ~0.8 ms | ~12x faster (index adopted) |
| Function ordered paginated scan (`LIMIT 200`, no partial index) | `Incremental Sort` / ~0.84 ms | `Incremental Sort` (same) / ~0.80 ms | unchanged -- no regression |
| Primary-key point lookup (control) | `pkey Index Scan` / ~0.030 ms | `pkey Index Scan` / ~0.033 ms | unchanged -- `rpc`-insensitive |

On SSD, `1.1` unlocked the index-adoption win on the one shape that could use it
and left the others' plans and timings unchanged -- no regression across the
three shapes. This is a same-machine *relative* SSD result, not a portable
wall-clock target: `random_page_cost` re-plans **every** query, and its effect is
fundamentally storage-dependent, so it must be validated on the operator's own
hardware before being applied as a server setting.

### Operator guidance

- **SSD / NVMe local storage, warm cache** (the common modern deployment):
  lowering `random_page_cost` toward `1.1` matches what Eshu's own Compose
  already runs and unlocks ordered-index plans like the K8sResource fetch above.
  This is the Postgres project's own documented SSD recommendation
  (<https://www.postgresql.org/docs/current/runtime-config-query.html#GUC-RANDOM-PAGE-COST>).
- **Spinning disk, cold cache, or high-latency network/EBS-style storage**: do
  **not** lower it blindly. `1.1` tells the planner random and sequential reads
  cost nearly the same; if they do not, an ordered scan performing thousands of
  random single-row heap fetches (for example the <=5,001-row K8sResource cap)
  can be strictly worse -- seconds of I/O -- than the sort-once plan. Leave the
  default, or measure on the real hardware first.
- **Prove it on your storage before committing.** Validate with a bounded
  before/after on a representative statement (see [Run Evidence](#run-evidence)
  and [Hot-Path Checks](#hot-path-checks)):

  ```sql
  SET random_page_cost = 1.1;   -- session-local; compare EXPLAIN ANALYZE
  RESET random_page_cost;       -- back to the server default
  ```

  Apply it as a server setting (or per-role) only after the before/after shows a
  win with no regression on your own storage and cache state.

## Run Evidence

Capture these facts for every tuning run so before/after comparisons survive:

| Evidence | Why |
| --- | --- |
| Eshu commit, graph backend, Postgres version, schema bootstrap state | Makes runs comparable. |
| Runtime worker knobs and Postgres pool knobs | Separates application concurrency from DB concurrency. |
| Queue depth and oldest age at fixed intervals | Shows whether backlogs drain or only move between stages. |
| Stage timings for parse, fact commit, reducer claim, reducer run, content write, search index write, and graph write | Prevents optimizing the wrong phase. |
| `pg_stat_statements` top queries by total time, mean time, p95 if available, rows, and calls | Identifies query shape and plan drift. |
| Table and index stats for hot tables | Separates slow SQL from bloat, stale stats, and write amplification. |
| Autovacuum/analyze timestamps and dead tuple counts | High-churn queue tables need fresh stats. |

PostgreSQL's `pg_stat_statements` module tracks planning and execution
statistics for normalized SQL statements:
<https://www.postgresql.org/docs/current/pgstatstatements.html>. The default
Compose stacks enable it. Enable it in every other performance environment, then
reset statistics immediately before a bounded proof run. For the server
settings, the report script, and a 24 hour capture recipe, see
[Postgres Diagnostics](postgres-diagnostics.md).

## Eshu Metrics To Watch

Start with Eshu telemetry before opening database internals:

| Metric | Read it as |
| --- | --- |
| `eshu_dp_queue_depth` | Current queue depth by queue and status. |
| `eshu_dp_queue_oldest_age_seconds` | Freshness risk. A bounded depth with rising oldest age still means work is stuck. |
| `eshu_dp_queue_source_depth` | Which source system is filling a queue. |
| `eshu_dp_queue_source_oldest_age_seconds` | Which source system is aging. |
| `eshu_dp_queue_claim_duration_seconds` | Reducer/projector claim-path pressure. Compare to the reducer claim-latency gate. |
| `eshu_dp_reducer_run_duration_seconds` | Handler/store/graph work after a claim succeeds. |
| `eshu_dp_projector_stage_duration_seconds` | Projection stage cost, including `content_write`. |
| `eshu_dp_search_index_write_duration_seconds` | Persisted search-document and term write cost. |
| `eshu_dp_canonical_write_duration_seconds` | Graph/content canonical write latency. |
| `eshu_dp_active_generations{age_bucket="stuck"}` | Operator alarm for generations that activated but did not complete. |

Queue depth alone is not a worker-count diagnosis. If oldest age rises while
workers are active, inspect claim latency, lock waits, slow statements, and hot
table stats before increasing workers.

## Hot-Path Checks

Use bounded read-only diagnostics during a run. Replace table names only when
the bottleneck moved.

```sql
SELECT
  stage,
  status,
  count(*) AS rows,
  EXTRACT(EPOCH FROM (now() - min(COALESCE(visible_at, created_at)))) AS oldest_age_seconds
FROM fact_work_items
WHERE status IN ('pending', 'retrying', 'claimed', 'running')
GROUP BY stage, status
ORDER BY stage, status;
```

```sql
SELECT
  schemaname,
  relname,
  n_live_tup,
  n_dead_tup,
  last_autovacuum,
  last_autoanalyze,
  vacuum_count,
  autovacuum_count,
  analyze_count,
  autoanalyze_count
FROM pg_stat_user_tables
WHERE relname IN (
  'fact_records',
  'fact_work_items',
  'workflow_work_items',
  'workflow_claims',
  'content_files',
  'content_entities',
  'eshu_search_index_documents',
  'eshu_search_index_terms'
)
ORDER BY relname;
```

```sql
SELECT
  relname,
  indexrelname,
  idx_scan,
  idx_tup_read,
  idx_tup_fetch
FROM pg_stat_user_indexes
WHERE relname IN ('fact_records', 'fact_work_items', 'eshu_search_index_terms')
ORDER BY relname, idx_scan DESC, indexrelname;
```

PostgreSQL exposes table and index statistics through cumulative statistics
views such as `pg_stat_all_tables`, `pg_stat_user_tables`,
`pg_stat_all_indexes`, and `pg_stat_user_indexes`:
<https://www.postgresql.org/docs/current/monitoring-stats.html>.

## When To Suspect Postgres

Suspect Postgres when:

- fact commit or content/search write stage time grows while parser throughput
  is steady;
- queue oldest age rises while claim workers are active and graph write latency
  is not the long pole;
- `pg_stat_statements` shows the same Eshu query family consuming most total
  execution time across the run;
- hot tables show high dead tuple counts or no recent analyze after a large
  ingest/reducer wave;
- index scans suddenly drop or row estimates are clearly wrong after a data
  shape change;
- pool wait is visible in traces/logs and Postgres still has server headroom.

Routine vacuuming and analyze keep table space and planner statistics healthy;
PostgreSQL's maintenance documentation is the source of truth for server-level
autovacuum behavior:
<https://www.postgresql.org/docs/current/routine-vacuuming.html>.

`fact_records` carries its own autovacuum triggers (migration 279):
`autovacuum_vacuum_scale_factor = 0.02` and
`autovacuum_vacuum_insert_scale_factor = 0.05`. The server defaults scale to
20% of the table, which on a table of about 100M rows leaves tens of millions of
dead row versions before a vacuum starts and makes index probes visit heap pages
that hold no visible row. Check `pg_class.reloptions` for the table to confirm
the setting, and `pg_stat_user_tables` (`n_dead_tup`, `last_autovacuum`) to see
vacuum keeping up.

Plan for the first vacuum after the setting lands. It scans the pages that hold
dead rows and every index, so it can take hours on a large table on a busy or
CPU-throttled primary, and it competes for I/O and the autovacuum cost limit,
which running workers share. A superuser or a role with `pg_read_all_stats`
reads `pg_stat_progress_vacuum` for the live state; for any other role the
columns from `relid` on are NULL (see the roll-time check below). The log line
and `last_autovacuum` appear only at the end.

- Applying the same `ALTER TABLE` again, or any other DDL that takes
    `SHARE UPDATE EXCLUSIVE` on `fact_records`, does not wait for a running
    ordinary autovacuum. After `deadlock_timeout` PostgreSQL cancels it, and a new
    worker restarts from block 0. An anti-wraparound vacuum, a manual
    `VACUUM` or `ANALYZE`, or any session holding a conflicting lock (a
    concurrent index build is one) makes the statement wait instead. Both
    `ALTER TABLE ... SET (autovacuum_*)` and `CREATE INDEX CONCURRENTLY` take
    `SHARE UPDATE EXCLUSIVE`, so before a roll that carries either on
    `fact_records`, check for a running autovacuum:

    ```sql
    SELECT l.pid, a.backend_type, a.state
    FROM pg_locks l JOIN pg_stat_activity a USING (pid)
    WHERE l.relation = 'fact_records'::regclass
      AND l.mode = 'ShareUpdateExclusiveLock'
      AND l.granted;
    ```

    What the rows show depends on the role. A superuser or a role with
    `pg_read_all_stats` sees `backend_type = 'autovacuum worker'`. A table owner
    without those rights sees the pid with `backend_type` and `state` NULL, and
    `pg_stat_progress_vacuum` filtered by the table returns no rows (measured by a
    reviewer on PostgreSQL 18.6 with a scratch table, as a non-superuser owner).
    So read the result this way:

    - Any granted row on `fact_records` whose pid is not your own session, and not
      a known migration or `CREATE INDEX` session, means a hidden backend holds the
      lock, most likely an autovacuum worker. Treat a NULL-typed row as "vacuum
      running", and do not read an empty filtered `pg_stat_progress_vacuum`
      result as "no vacuum".
    - A hidden pid also listed in the unfiltered `pg_stat_progress_vacuum` is a
      vacuum; one in `pg_stat_progress_analyze` is an ANALYZE (`last_autoanalyze`).
    - Confirm with `last_autovacuum` and `autovacuum_count` before and after. A
      completed vacuum moves both; a cancelled one moves neither.
    - The same pid holding the row shows the worker is running, not that the
      vacuum is advancing: a reviewer saw it hold the row through the ANALYZE
      after `autovacuum_count` moved. Without `pg_read_all_stats` a pass's end
      shows only in `last_autovacuum`, `autovacuum_count` and, past 10 minutes,
      the log line.

    A worker means the roll cancels that vacuum and it restarts from block 0.
    PostgreSQL's maintenance documentation: "If a process
    attempts to acquire a lock that conflicts with the `SHARE UPDATE EXCLUSIVE`
    lock held by autovacuum, lock acquisition will interrupt the autovacuum."

    Roll cases, reviewer-measured on scratch tables (naptime 1 s). The read is
    point-in-time, so rerun it right before the roll:

    - The row can outlive the vacuum through its ANALYZE, so do not wait for it
      to clear; a roll then cancels only the ANALYZE. The log still says
      "canceling autovacuum task" for a vacuum, so trust `autovacuum_count`.
    - With the migration 274 index build in the roll, the build holds the lock and no
      vacuum runs until it ends (`skipping vacuum ... lock not available` each
      naptime; a session lock stood in for the build).

- On a deployment with a read replica and `hot_standby_feedback` off, vacuum
  cleanup records can conflict with replica queries and cancel them. API and MCP
  reads may then return `503`; see
  [Postgres read routing](../deployment/postgres-read-routing.md) and watch
  `pg_stat_database_conflicts` on the replica.
- Cancelling the worker with `pg_cancel_backend` does not stop autovacuum for
  long: the triggers are still exceeded and a new worker starts within one
  `autovacuum_naptime`. To stop it, first read `n_dead_tup` and
  `n_ins_since_vacuum` for the table.

    - Resetting the two storage parameters with `ALTER TABLE fact_records RESET
      (...)` stops the running vacuum only while both counters are below the
      server's default triggers (20% of the table for dead rows, and the default
      insert trigger). Past either default trigger the RESET cancels the worker
      and a new one starts within a naptime, because the restored defaults are
      already exceeded. The ledger no longer matches `reloptions` after a RESET.
    - Past the default triggers, stop it with `ALTER TABLE fact_records SET
      (autovacuum_enabled = false)`, which works in both cases. Undo it with
      `RESET (autovacuum_enabled)` before the roll that carries migration 279:
      279 sets only the two scale factors, so it does not touch
      `autovacuum_enabled`, and a stop that is never undone leaves autovacuum off
      on the table. Until it is undone the table gets no ordinary autovacuum and
      dead rows keep growing, and the undo starts a vacuum within a naptime if a
      trigger is still exceeded, so schedule it. The setting does not disable
      anti-wraparound vacuums: PostgreSQL's documentation says the table "will
      not be autovacuumed, except to prevent transaction ID wraparound". Record the
      change: `reloptions` carries it while it is in place.
    - A reviewer measured these on PostgreSQL 18.6 scratch tables as a
      non-superuser owner, not on `fact_records`: `SET (autovacuum_enabled =
      false)` succeeded and no worker ran 4 s later; migration 279's `SET` left
      that setting in `reloptions`; `RESET (autovacuum_enabled)` brought a worker
      back in about 1 s at a 1 s naptime; an anti-wraparound worker still ran
      with the setting false.

- About ten times as many passes on the dead-row path (0.20 to 0.02 of the
  table; 10.3 hours between runs against about 103, one hour of rates). A pass
  can skip index vacuuming (`index scans: 0`), and one under
  `log_autovacuum_min_duration` (10 minutes by default) writes no log line, so
  read `autovacuum_count` too. Read `n_dead_tup` and `n_ins_since_vacuum` before the roll: once either
  is past its trigger, a vacuum starts within a naptime of the roll.
- A physical replication slot retains WAL while its replica lags. Watch the
  slot's `wal_status` and retained WAL during the first vacuum and agree a stop
  value before it starts.

## What Not To Do

- Do not reduce workers, force batch size `1`, or serialize queue drains as a
  permanent fix for lock conflicts or non-idempotent writes.
- Do not raise `ESHU_POSTGRES_MAX_OPEN_CONNS` beyond Postgres server headroom.
- Do not disable search indexing or trigram indexes to claim a speedup unless
  the run explicitly measures that feature-off profile and the issue says the
  feature may be excluded.
- Do not compare a cold Docker rebuild against a warm runtime run.
- Do not wait hours for an open-ended performance run. State the time bound,
  collect enough evidence, stop, and pivot to the measured bottleneck.

## Related Docs

- [Runtime And Storage Environment](environment-runtime-storage.md)
- [Reducer Claim-Latency Gate](reducer-claim-latency-gate.md)
- [Telemetry Metrics](telemetry/metrics.md)
- [Reducer And Storage Metrics](telemetry/metrics-reducer-storage.md)
- [Profiling And Concurrency](https://github.com/eshu-hq/eshu/blob/main/docs/internal/testing/profiling-and-concurrency.md)
- [NornicDB Tuning](https://github.com/eshu-hq/eshu/blob/main/docs/internal/nornicdb/nornicdb-tuning.md)

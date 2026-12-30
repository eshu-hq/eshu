# Postgres Operations

Use this guide to configure PostgreSQL read routing and LSN-fenced standby offload, size connection budgets, tune planner costs and hot-table autovacuum, bound dead-client locks, and investigate Postgres bottlenecks from evidence. For server-side `pg_stat_statements` capture recipes, see [Postgres Diagnostics](postgres-diagnostics.md).

## Hot Tables

Postgres sits on the hot path before graph writes begin: `discover/parse -> fact_records -> fact_work_items -> reducer/projector -> content/search tables -> graph-backed query surfaces`.

| Table | Role |
| --- | --- |
| `fact_records` | Durable fact envelope store loaded by `scope_id`, `generation_id`, and `fact_kind`. Carries per-table autovacuum triggers (`autovacuum_vacuum_scale_factor = 0.02`, `autovacuum_vacuum_insert_scale_factor = 0.05`, migration 279). |
| `fact_work_items` | Reducer/projector queue table (`FOR UPDATE SKIP LOCKED`, visibility predicates, reducer conflict fences). |
| `workflow_work_items` / `workflow_claims` | Collector workflow queue and lease state. |
| `content_files` / `content_entities` | Content projection and query rows (trigram indexes are expensive during bulk local loads). |
| `eshu_search_index_documents` / `eshu_search_index_terms` | Persisted search-document and term index. |

## Pool Knobs and Connection Budgets

Runtimes opening Postgres via `internal/runtime.OpenPostgres` (ingester, reducer, projector, bootstrap, coordinator, collectors, webhook intake) and API/MCP (via `ConfigurePostgresPool`) share the same per-process pool caps (API/MCP ping with the ambient startup context rather than `ESHU_POSTGRES_PING_TIMEOUT`). Kubernetes exposes these under `connectionTuning.postgres`.

| Variable | Default | Tune when |
| --- | --- | --- |
| `ESHU_POSTGRES_MAX_OPEN_CONNS` | `30` (min `2`) | Workers wait for DB connections and Postgres has connection, CPU, and I/O headroom (total across writer + reader pools per API/MCP process). |
| `ESHU_POSTGRES_MAX_IDLE_CONNS` | `10` | Runtimes churn connections; keep at or below max open (total across writer + reader pools). |
| `ESHU_POSTGRES_READ_MAX_OPEN_CONNS` | half of total | Explicit reader open allocation; writer gets the remainder. |
| `ESHU_POSTGRES_READ_MAX_IDLE_CONNS` | half (or >=4/member) | Reader idle allocation; with direct members, at least 4 per member within total budget (lower explicit value fails startup). |
| `ESHU_POSTGRES_CONN_MAX_LIFETIME` | `30m` | Connections must recycle for proxy or server maintenance (never lower to mask slow queries). |
| `ESHU_POSTGRES_CONN_MAX_IDLE_TIME` | `10m` | Idle connections accumulate after bursty phases. |
| `ESHU_POSTGRES_PING_TIMEOUT` | `10s` | Startup readiness fails on slower environments. |
| `ESHU_POSTGRES_DEAD_CLIENT_TIMEOUT` | `1m` | Silent clients hold locks too long (`0` disables; whole seconds `6s`..`1h`). |

### Burst Sizing Inequality

Size Postgres by the sum of configured pool maxima, not steady-state active backends. Pools open lazily, so a simultaneous rolling restart can exhaust `max_connections` (`SQLSTATE 53300`) even when steady state has spare slots. Each reducer adds 1 extra connection from a dedicated one-connection pool for its secret-lines rebuild advisory lock (startup ping, not-ready polls at `ESHU_SECRET_LINES_REPAIR_POLL_INTERVAL`, and rebuilds).

```text
sum(writer-facing share of ESHU_POSTGRES_MAX_OPEN_CONNS)
  + reducers * 1 (secret-lines lock pool)
  + reserved/admin headroom (superuser_reserved_connections, psql, eshu-admin status)
  <= Postgres max_connections
```

- **Writer-facing share:** Full cap for single-pool processes; writer half for reader/writer-split processes (omitted `ESHU_POSTGRES_READ_MAX_OPEN_CONNS` defaults to half). Under `SamePrimary`, size split processes at the full cap.
- **Local Compose:** Server-side `max_connections` defaults to `640` and is verified by `TestComposePostgresMaxConnectionsCoversPoolBudget` against every pool-holding service (`30` each + 1 per reducer + `20` reserved).
- **Embedded local Postgres (`eshulocal`):** Derives `max_connections = max(170, 5 * ESHU_POSTGRES_MAX_OPEN_CONNS + 20)` across 5 holders (`eshu-reducer`, `eshu-ingester`, session `eshu-api`, and `eshu vuln-scan repo`'s `eshu-api` + `eshu-bootstrap-index`; `eshu-mcp-server` holds no pool). `max_connections` is fixed at postmaster start, so export `ESHU_POSTGRES_MAX_OPEN_CONNS` before starting the local owner and keep it consistent across attached commands (`eshu vuln-scan repo`, `eshu mcp start`).

### Deployed Census and Remedies

Run read-only checks to audit a deployed fleet:

```console
$ psql -tc "SHOW max_connections; SHOW superuser_reserved_connections;"
$ psql -c "SELECT count(*) FROM pg_stat_activity WHERE backend_type = 'client backend';"
$ kubectl get deploy,sts -o json | python3 -c \
    "import json,sys; [print(i['metadata']['name'], i['spec'].get('replicas')) \
    for i in json.load(sys.stdin)['items'] \
    if any('DSN' in (e.get('name') or '') \
    for c in i['spec']['template']['spec']['containers'] for e in c.get('env', []))]"
```

If configured maxima exceed server capacity (for example, 32 processes summing to ~873 worst-case primary connections against a 97 non-superuser budget), apply remedies in order and prove the fix through a simultaneous rolling restart with zero `53300` errors: (1) lower per-workload `ESHU_POSTGRES_MAX_OPEN_CONNS` to measured peak need (collectors holding 1-2 connections steady do not need `30`), (2) raise server `max_connections` after checking RAM (`work_mem` per active sort; requires primary and replica restarts), or (3) add a measured pooling layer (such as PgBouncer in transaction mode) tested under a real restart burst — partition lease claim/release require extended-protocol query execution (`default_query_exec_mode=simple_protocol` fails closed). Do not stagger restarts or serialize pool fill to mask a budget deficit.

## PostgreSQL Read Routing

API and MCP use two logical PostgreSQL connections: a writer for authoritative control and mutations, and a guarded reader for business queries. Collectors and ingesters keep writer-only paths; reducers write to the primary and can optionally offload bounded heavy supply-chain reads to a standby when `ESHU_POSTGRES_READ_ROUTING=lsn-fenced`. Neo4j routing is unchanged.

### Routing, Role Boundary, and Fleet Settings

| Setting | Meaning |
| --- | --- |
| `ESHU_POSTGRES_DSN` | Writer DSN (`ESHU_CONTENT_STORE_DSN` is the legacy fallback). |
| `ESHU_POSTGRES_PRODUCER_DSN` | Separate producer credential for the in-repo vulnerability-intelligence public advisory path; requires a producer role contract and never falls back to the writer. |
| `ESHU_POSTGRES_READ_DSN` | Optional reader DSN (omitted or identical creates a private read-only session pool alongside the writer on the same database). |
| `ESHU_POSTGRES_READ_TOPOLOGY` | Explicit `primary` (separate SELECT-only reader login on primary) or `standby` (physical replica) when the role boundary is enabled; asserts routing independently of DSN string equality while still checking the connected backend. |
| `ESHU_POSTGRES_READ_MEMBERS` | Optional nonempty credential-free JSON inventory of direct physical readers (`[{"id":"read-0","host":"reader-0.example","port":5432}]`); omit for legacy reader Service path. |
| `ESHU_POSTGRES_READ_ROUTING` | Optional reducer reader routing mode (`off`, `lsn-fenced`; default `off`). |
| `ESHU_POSTGRES_READ_LSN_WAIT_TIMEOUT` | Bounded WAL replay catchup wait for `lsn-fenced` (default `250ms`, positive and at most `500ms`); falls back to primary past this wait. |
| `ESHU_POSTGRES_READ_STANDBY_STATEMENT_TIMEOUT` | Per-statement timeout inside `lsn-fenced` standby read transactions (default and max `15s`). |
| `ESHU_POSTGRES_EXPECTED_SYSTEM_ID` | Optional independently supplied physical cluster identity. |
| `ESHU_POSTGRES_ROLE_CONTRACT_JSON` / `ESHU_POSTGRES_ROLE_BOUNDARY_REQUIRED` | Enables per-connection role/login/database/policy-revision/privilege attestation (requires distinct reader credential + explicit `ESHU_POSTGRES_READ_TOPOLOGY`). Setting `ESHU_POSTGRES_ROLE_BOUNDARY_REQUIRED=true` fails before dial on an empty contract Secret; roll out the contract Secret, restart pods to attest, then enable the flag. |

- **Native pgx host lists (no member inventory):** Both DSNs accept pgx host lists (`host=reader-a,reader-b port=5432,5432 dbname=eshu user=reader sslmode=verify-full`). Reader host order is randomized per new physical connection (pooled connections stay attached; requests are not round-robin balanced) sharing one reader pool budget. Writer candidates must reach the same accepted writable primary incarnation (not multi-primary).
- **Direct reader fleet (`ESHU_POSTGRES_READ_MEMBERS`):** Each `host` (DNS, IPv4, or bare IPv6 without brackets/port; numeric `port` separate) must reach its physical standby directly, not a load-balanced Service or proxy; single-host `ESHU_POSTGRES_READ_DSN` supplies shared database, credentials, and explicit TLS with no fallback. Reader budget divides across members with >=4 open and >=4 idle connections per member (2 members with default 10 idle -> 8 reader, 2 writer; startup rejects insufficient totals or explicit reader idle < 4/member). Membership is fixed at startup: unreachable members are ineligible; role, cluster, DB, or direct-address mismatch fails startup; adding/readmitting requires restart; a 1-member inventory has no redundancy and fails closed on standby loss. A 4-connection snapshot set pins to one member; on fleet connection loss during an unscoped code-topic investigation, Eshu retries the *whole* read once on a fresh snapshot while the deadline allows (shared round-robin + capacity; never retries individual SQL or falls back to writer). Startup divides remaining replay window across eligible untried members (last receives remainder; with default 2s window and 2 readers, degraded failover can exceed 1s).

### Read/Write Ownership, Checkpoints, and Status Snapshots

Business content, status, freshness, incident, infrastructure, supply-chain, semantic-search, and read-only admin/audit inspection reads (including read-only POST routes) use the reader port. Login, revocation, permissions, token usage, provider config, governance audit appends, mutations, recovery, and startup work remain on the writer.

Authentication runs before checkpointing. Authorized business dispatches capture a WAL insertion point after required committed writes, return the writer connection, verify the borrowed reader's role and identity, and wait for replay to reach that checkpoint. Repeatable-read snapshots fence once and hold their connection until commit, rollback, or cancel. Streaming replication is asynchronous (visibility is guaranteed through the captured checkpoint, not concurrent writes); future mixed mutation/read paths must re-capture after commit.

Status full and filtered reads run one 5-second bounded snapshot after the request checkpoint, releasing the reader transaction before live activity and serialization (failures error rather than returning partial snapshots). Each status snapshot first runs `SET LOCAL jit = off` to avoid JIT compile overhead (ends at commit/rollback; failures record `stage="transaction_control"` non-`ok` on `eshu_dp_postgres_reader_stage_duration_seconds`; `postgres.status_snapshot` span carries `jit=off`). Readiness uses one guarded query without opening a snapshot transaction.

### Failure Semantics, Permissions, Readiness, and Lineage

- **Fail-closed & privileges:** Lagged, unreachable, or wrong-topology readers fail closed (never silently fall back to writer). Reader connections enforce `default_transaction_read_only=on`. Both writer and reader roles require `EXECUTE` on `pg_catalog.pg_control_system()` (grant explicitly; do not grant `pg_monitor`).
- **Trace identity:** Sampled requests emit `postgres.reader_query_start` before guarded business SQL with borrowed backend PID, TCP peer address, and per-`Access` sequence (no SQL/creds); pair with pod identity and `pg_stat_activity.backend_start` for cancellation proof (missing event or `postgres.backend.identity=unavailable` disqualifies a claim).
- **HTTP `503` vs `500`:** Replay, borrow, or identity timeouts — or writer checkpoint query/topology failures — return retryable HTTP `503` `backend_unavailable` with fixed message and `Retry-After: 2` (`error.details.retry_after_seconds`; no Go/driver error text). Non-timeout failures (auth/TLS, refused, permission denied on `pg_control_system()`, client disconnect) return HTTP `500` with no `Retry-After`. Permanent `503`s (unconfigured graph backend/checkpoint) omit `Retry-After`. The reader fence inherits the request deadline (`503` with `outcome="deadline"` on `reader_borrow`, `reader_identity`, or `reader_replay`). Distinguish causes via `eshu_dp_postgres_reader_stage_duration_seconds{role="reader"}`: `reader_replay`+`deadline` = replica lag (check `hot_standby_feedback`/`max_standby_streaming_delay`), `reader_borrow`+`deadline` = pool wait/dial timeout, `outcome="error"` = `500` misconfiguration. See [HTTP API](http-api.md#postgresql-reader-fence-failures).
- **Probes & lineage:** `/readyz` checks both pools and fenced status schema (`/healthz` stays dependency-free); `/metrics` sets `eshu_runtime_status_snapshot_available 0` when status fails; fleet mode emits `eshu_dp_postgres_reader_member_qualified{member_ordinal}` (alert on a singleton as no read redundancy). Same-cluster primary restarts recover in place when system ID, database, and timeline are unchanged and flushed WAL >= high-water mark. Promoted primaries (new timeline) or older-snapshot restores latch refusal until deliberate restart (`auth` `503` `failure_class=topology`, `/readyz` fails, log `postgres.writer.lineage` `outcome=accepted|latched` + `reason`). A restarted standby in `ESHU_POSTGRES_READ_MEMBERS` stays ineligible until process restart.
- **Reducer stale-reader startup retry:** Reducers defer opening supply-chain-impact winners stale-reader access until after the status server listens, pacing open attempts ~250ms apart for up to 5 minutes while `/readyz` reports `winners_stale_access` not-ready and logs `winners stale access waiting for reader`. Past the bound it exits with wrapped `supply chain impact winners stale access`; it never falls back to primary and fails fast on non-unavailable errors.

### Shared-Snapshot Export Qualification

Code-topic investigation (and change-planning routes reading it) runs a 16-term search across 4 probes sharing an exported snapshot (`pg_export_snapshot()` + 3 `SET TRANSACTION SNAPSHOT`). Because unpatched PostgreSQL 18 builds before 18.7 carry upstream snapshot-export defects (`ef89c839cdc8`/`74c9832ca610`, `ca99016f939d`/`3977cde272bc`; 18.6 predates both), Eshu refuses shared-snapshot export by default across all reader topologies unless:

- `server_version_num >= 180007` on major 18, **or**
- `ESHU_POSTGRES_READ_SNAPSHOT_EXPORT_BUILDS` declares an exact `current_setting('server_version')` match (`[{"server_version":"18.6 (eshu-pg 18.6-r2)","evidence":"sha256:<digest>"}]`, `evidence` <=256 chars; empty/missing/duplicate/malformed JSON fails startup; build patched images with `--with-extra-version` because bare `18.6` logs WARN `postgres.reader.snapshot_export_declaration`).

Qualification runs on the existing identity query before `BEGIN` (no business SQL runs; fleet mode skips unqualified members). Refusals return permanent HTTP `503` `backend_unavailable` with `error.details.reason: "snapshot_export_unqualified"` and no `Retry-After` (ordinary fenced reads and single snapshots keep working). For local Compose below 18.7, inspect `SELECT current_setting('server_version')` and, only if accepting local risk, declare that exact string on `eshu` and `mcp-server` via `docker-compose.override.yaml`. At 3 AM check: (1) `eshu_dp_postgres_reader_snapshot_export_qualified`, (2) `eshu_dp_postgres_reader_snapshot_export_denials_total{reason}` (`no_declaration`, `undeclared_build`), (3) logs `postgres.reader.snapshot_export_qualification` and un-rate-limited WARN `postgres.reader.snapshot_export_denied` (silence by upgrading/declaring, not filtering), and (4) `postgres.query` span (`db.operation=investigate_code_topic`, `code_topic.execution_mode=denied`, `code_topic.denial_reason=snapshot_export_unqualified`). Upgrading the package does not repair already-corrupted hint bits or visibility state.

### LSN-Fenced Standby Read Routing for Reducer Reads

With `ESHU_POSTGRES_READ_ROUTING=lsn-fenced` and a distinct standby `ESHU_POSTGRES_READ_DSN` (or `ESHU_POSTGRES_READ_MEMBERS`), bounded heavy supply-chain reducer reads (`ListActiveSupplyChainImpactFactsWithStats`, `FoldPythonReachabilityFiles`, `SupplyChainImpactFanOutStore` holder lookups) run through `(*Access).ReadAtOrAfterLSN` while maintenance sweeps stay on primary:

1. **LSN fence:** Single-generation reads use `scope_generations.committed_lsn`; multi-scope reads use `pg_current_wal_lsn()`.
2. **Bounded catchup:** Borrows a standby (or fleet member), verifies `pg_is_in_recovery()`, and polls `pg_last_wal_replay_lsn() >= minLSN` up to `ESHU_POSTGRES_READ_LSN_WAIT_TIMEOUT` (default `250ms`, max `500ms`).
3. **Bounded read-only tx:** Runs `READ ONLY REPEATABLE READ` with `SET LOCAL default_transaction_read_only = on` and `SET LOCAL statement_timeout` <= `ESHU_POSTGRES_READ_STANDBY_STATEMENT_TIMEOUT` (default/max `15s`).
4. **Transparent primary fallback:** Retries once on primary for lag (`fallback_lsn_lag`), hot-standby recovery/serialization conflict (`SQLSTATE 40001`, `fallback_40001`), or standby transport/recovery/timeout error (`fallback_error`). Deterministic application errors do not retry.

Monitor `eshu_dp_postgres_reader_lsn_fenced_decisions_total{decision}` (`standby_hit`, `fallback_lsn_lag`, `fallback_40001`, `fallback_error`, `disabled`) and `eshu_dp_postgres_reader_lsn_fenced_wait_duration_seconds`.

### Aurora and Scaling Limits

Two-role settings can represent Aurora's writer/reader endpoint shape, but do not qualify Aurora identity, failover, promotion, proxy routing, or timeline lineage without backend validation (Aurora reader endpoints balance new connections, not individual queries; see [Aurora reader](https://docs.aws.amazon.com/AmazonRDS/latest/AuroraUserGuide/Aurora.Endpoints.Reader.html) and [cluster](https://docs.aws.amazon.com/AmazonRDS/latest/AuroraUserGuide/Aurora.Endpoints.Cluster.html) endpoint docs). Replicas still replay writes and need full storage; start at primary resource size and reduce only after measuring latency, replay lag, and pool wait on representative workloads.

## Dead-Client Lock Bound

When a client host or network dies without closing its TCP socket, PostgreSQL keeps the session and its locks until OS TCP keepalives expire (often hours). `idle_in_transaction_session_timeout` does not fire when a client dies mid-pipeline (`state = active`, wait event `ClientRead`).

For timeout `T` (`ESHU_POSTGRES_DEAD_CLIENT_TIMEOUT`, default `1m`), every new connection on `runtime.OpenPostgres*` and API/MCP pools sends startup parameters with no extra round trip (DSN parameters or `options` win):

| Setting | Formula | At `1m` |
| --- | --- | --- |
| `tcp_keepalives_interval` | `T / 6` (whole seconds) | `10 s` |
| `tcp_keepalives_count` | `3` | `3` |
| `tcp_keepalives_idle` | `T - 3 * interval` | `30 s` |
| `tcp_user_timeout` | `T` | `60000 ms` |

`transaction_timeout` is intentionally not used because it requires PostgreSQL 17+ and terminates legitimate long backfills, sweeps, and index builds. TCP keepalives + `tcp_user_timeout` (PostgreSQL 12+) terminate only silent clients.

- **Signals:** Pools log `postgres.session.dead_client_bound` at startup. Terminated sessions log `could not receive data from client: Connection timed out` (and `unexpected EOF on client connection with an open transaction`), roll back, release locks, and increment `pg_stat_database.sessions_abandoned` (PostgreSQL 14+). Queue work retries normally.
- **Limits:** Does not fire for live stuck/deadlocked processes (they answer keepalives), has no effect on Unix-domain sockets, logs `setsockopt(TCP_USER_TIMEOUT) not supported` on macOS/BSD/Windows while keepalives still work, and may be refused by strict poolers (set to `0` and configure keepalives on the pooler). Pools opened by `eshu-api` custom connectors, `eshu-admin` credential commands, and short-lived local supervisor pools are not covered; set parameters in their DSNs if remote.

### Lock Holders Bounded Across Client Reads

- **Session advisory locks:** Reducer backfills (package manifest, security alert key, supply-chain supports), schema bootstrap (whole DB), secret-lines bulk load/run fence/deferred writer, search-index reindex, advisory rollup sweep.
- **Transaction advisory locks:** Partition lease claim/release, graph node owner gates, deferred maintenance and generation commit/barrier, projector Ack journal gate and changed-since link slots, reducer activation rendezvous and claim conflict keys, supply-chain impact writer/Go evidence fence/winners sweeps, current-state stores (Kubernetes, PagerDuty, observability, cloud posture/DNS, Terraform catalog), infra inventory/config artifacts/asset keys, platform graph and package registry identity, workflow open targets and slot progress, identity bootstrap/MFA reset, retention sweeps/status summary, content search index finalizer.
- **Row and table locks:** Repository retirement fence/purge (`EXCLUSIVE` on `fact_work_items` plus `ingestion_scopes`), projector/reducer claim/Ack/fail/replay, admin reopen/refinalize, generation/evidence retention, workflow/webhook/freshness claims, identity/policy/suppression mutations.

## Planner Cost Knobs (`random_page_cost`)

Postgres defaults `random_page_cost` to `4.0` (spinning disk), which can suppress ordered partial-index scans on SSD/NVMe. Local Compose sets `random_page_cost = 1.1` and `effective_io_concurrency = 200`; Helm leaves server planner settings to the operator. On SSD (`postgres:16`, 18,000 `content_entities` rows with 6,000 `K8sResource` rows), lowering `random_page_cost` from `4.0` to `1.1` switched the ordered `K8sResource` candidate fetch (`LIMIT 5001`) from `content_entities_repo_idx` + `Sort` (8.20-9.8 ms) to the partial-index `Index Scan` with no `Sort` (0.8-1.85 ms), leaving Function paginated scans (`Incremental Sort`) and primary-key lookups unchanged. Test `SET random_page_cost = 1.1` in a session with `EXPLAIN ANALYZE` on warm-cache SSD/NVMe before adopting server-wide; do not lower blindly on spinning disk, cold cache, or high-latency EBS/network storage.

## Metrics, Hot-Path Checks, and Run Evidence

For every tuning run, record Eshu commit, graph backend, Postgres version, schema bootstrap state, worker and pool knobs, periodic queue depth and oldest age, stage timings, `pg_stat_statements` top queries, hot-table stats, and autovacuum/dead-tuple counts.

Watch these Eshu metrics first: `eshu_dp_queue_depth`, `eshu_dp_queue_oldest_age_seconds`, `eshu_dp_queue_source_depth`, `eshu_dp_queue_source_oldest_age_seconds`, `eshu_dp_queue_claim_duration_seconds`, `eshu_dp_reducer_run_duration_seconds`, `eshu_dp_projector_stage_duration_seconds`, `eshu_dp_search_index_write_duration_seconds`, `eshu_dp_canonical_write_duration_seconds`, and `eshu_dp_active_generations{age_bucket="stuck"}`.

Bounded read-only SQL checks:

```sql
SELECT stage, status, count(*) AS rows,
       EXTRACT(EPOCH FROM (now() - min(COALESCE(visible_at, created_at)))) AS oldest_age_seconds
FROM fact_work_items
WHERE status IN ('pending', 'retrying', 'claimed', 'running')
GROUP BY stage, status ORDER BY stage, status;

SELECT schemaname, relname, n_live_tup, n_dead_tup,
       last_autovacuum, last_autoanalyze, autovacuum_count, autoanalyze_count
FROM pg_stat_user_tables
WHERE relname IN ('fact_records', 'fact_work_items', 'workflow_work_items',
  'workflow_claims', 'content_files', 'content_entities',
  'eshu_search_index_documents', 'eshu_search_index_terms')
ORDER BY relname;

SELECT relname, indexrelname, idx_scan, idx_tup_read, idx_tup_fetch
FROM pg_stat_user_indexes
WHERE relname IN ('fact_records', 'fact_work_items', 'eshu_search_index_terms')
ORDER BY relname, idx_scan DESC, indexrelname;
```

## `fact_records` Autovacuum and DDL Rollout Care

Migration 279 sets `autovacuum_vacuum_scale_factor = 0.02` and `autovacuum_vacuum_insert_scale_factor = 0.05` on `fact_records` (~10x more frequent passes than the 20% default, avoiding tens of millions of dead tuples on 100M-row tables). Plan for the first vacuum after rollout: it scans dead pages and all indexes, competes for I/O and autovacuum cost limits, and can retain WAL on physical replication slots if replicas lag. On replicas with `hot_standby_feedback = off`, vacuum cleanup can cancel replica queries (API/MCP `503`); watch `pg_stat_database_conflicts`.

DDL taking `SHARE UPDATE EXCLUSIVE` (`ALTER TABLE ... SET (autovacuum_*)`, `CREATE INDEX CONCURRENTLY`) cancels a running ordinary autovacuum after `deadlock_timeout`, restarting it from block 0. Check before DDL rolls:

```sql
SELECT l.pid, a.backend_type, a.state
FROM pg_locks l JOIN pg_stat_activity a USING (pid)
WHERE l.relation = 'fact_records'::regclass
  AND l.mode = 'ShareUpdateExclusiveLock' AND l.granted;
```

Without `pg_read_all_stats` or superuser rights, `backend_type`/`state` appear `NULL` and filtered `pg_stat_progress_vacuum` returns no rows; treat any granted row for another pid as a running vacuum/analyze, verify via unfiltered `pg_stat_progress_vacuum`/`pg_stat_progress_analyze`, and confirm completion through `last_autovacuum` and `autovacuum_count`. To pause autovacuum past default triggers during an incident, use `ALTER TABLE fact_records SET (autovacuum_enabled = false)` (never disables anti-wraparound vacuums) and restore with `RESET (autovacuum_enabled)` afterward — migration 279 does not re-enable it.

## What Not to Do

- Do not reduce workers, force batch size `1`, or serialize queue drains to mask lock conflicts or non-idempotent writes.
- Do not raise `ESHU_POSTGRES_MAX_OPEN_CONNS` past server headroom.
- Do not disable search or trigram indexes to claim a speedup unless measuring a documented feature-off profile.
- Do not compare a cold Docker rebuild against a warm run, or run open-ended benchmarks without a time bound.

## Related Docs

- [Postgres Diagnostics](postgres-diagnostics.md)
- [Environment Variables and Configuration](environment-variables.md)
- [Reducer Claim-Latency Gate](reducer-claim-latency-gate.md)
- [Reducer and Storage Metrics](telemetry/metrics-reducer-storage.md)

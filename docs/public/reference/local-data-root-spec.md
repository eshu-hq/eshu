# Local Eshu Service Data Root and Lifecycle

This page defines the on-disk layout, workspace identity, startup admission, clean shutdown, crash recovery, and attach lifecycle for the single-process local Eshu workspace owner (`eshu graph start`, `eshu watch`, workspace-local `eshu mcp start`).

!!! warning "Embedded NornicDB local mode is not currently validated"
    Local `local_authoritative` mode runs embedded NornicDB, which is not currently validated for routine local development. Use [Docker Compose](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md) with Neo4j until an embedded graph backend is qualified.

## Data Root and Workspace Identity

Default data root: `${ESHU_HOME}/local/workspaces/<workspace_id>/`. Default `ESHU_HOME`: macOS `~/Library/Application Support/eshu`, Linux `${XDG_DATA_HOME:-~/.local/share}/eshu`, Windows `%LOCALAPPDATA%\eshu` (layout helpers compile on Windows, but workspace ownership and embedded Postgres startup return explicit unsupported errors; local runtime targets macOS and Linux).

Workspace root resolution order: (1) `--workspace-root`, (2) nearest ancestor with `.eshu.yaml`, (3) nearest ancestor with `.git`, (4) current working directory. `workspace_id` is the first 20 bytes (lowercase hex) of SHA-256 over the symlink-resolved, `/`-normalized root (lowercased on case-insensitive filesystems).

```text
${ESHU_HOME}/local/workspaces/<workspace_id>/
  VERSION
  owner.lock
  owner.json
  postgres/{data,runtime,binaries}/
  graph/nornicdb/
  logs/{graph-nornicdb.log,postgres.log}
  cache/{embedded-postgres,repos}/

${ESHU_HOME}/local/codegraph/<common_dir_id>/<worktree_id>/
  graph.sqlite
  graph.sqlite-wal
  graph.sqlite-shm
```

- **Embedded SQLite local code-graph (`eshu local`):** Zero-Docker, single-machine code-graph caches live under `${ESHU_HOME}/local/codegraph/<common_dir_id>/<worktree_id>/graph.sqlite` (never inside the git working tree). `common_dir_id` is the first 20 bytes (lowercase hex) of SHA-256 over the normalized `git --git-common-dir` path, and `worktree_id` is the first 20 bytes of SHA-256 over `<normalized_common_dir>\x00<normalized_worktree_root>`, isolating sibling worktrees while grouping them under one repository key. The SQLite DB uses WAL mode, tracks its schema version in `PRAGMA user_version` (fail-closed rebuild on mismatch), is strictly a rebuildable cache, and refuses network filesystems (NFS/SMB/CIFS/SSHFS).

- **Embedded Postgres v2:** Downloads PostgreSQL 18.6.1 bundles into `cache/embedded-postgres/<entry>/<asset>/` (with sibling `.complete` markers; survives resets). `postgres/binaries/` is preserved untouched for legacy v1 downgrade compatibility. Binds loopback TCP only (`127.0.0.1:<port>`, recorded in `owner.json` as `"tcp://127.0.0.1:<port>"`; legacy Unix-socket records still reclaim). Live server logs sit under `postgres/runtime/`; `logs/postgres.log` gets the redacted shutdown tail.
- **Rebuildable stores:** Before a `local_authoritative` owner starts, Eshu clears `postgres/data`, `postgres/runtime`, `graph/nornicdb`, and `cache/repos` and rebuilds them from source (recreating `graph/nornicdb/eshu-credentials.json`). Never treat these as durable user data.
- **`VERSION` gate:** Created on empty roots; must match current binary version (refuses non-empty roots lacking `VERSION` or carrying a mismatched version).
- **`owner.json` (`0600`, written atomically, removed on clean stop):** Records owner identity (`pid`, `started_at`, `hostname`, `workspace_id`, `version`, `socket_path`), Postgres runtime (`postgres_pid`, `postgres_port`, `postgres_data_dir`, `postgres_socket_dir`, `postgres_socket_path`), `profile`, graph runtime (`graph_backend`, `graph_address`, `graph_pid`, `graph_bolt_port`, `graph_http_port`, `graph_data_dir`, `graph_socket_path`, `graph_version`), and sensitive `graph_username`/`graph_password` (protected by `0600` permissions).
- **Filesystem limits:** Single-UID local filesystems with reliable `flock(LOCK_EX | LOCK_NB)` only (NFS/SMB unsupported; host-level disk encryption required for encryption at rest).

## Lifecycle: Startup, Shutdown, Recovery, and Attach

### Normal Startup

1. Acquire non-blocking `owner.lock` (fails immediately if held; never races a competing owner).
2. Validate `VERSION` and validate/reclaim stale `owner.json` (lock-first).
3. If no `owner.json` remains but `postmaster.pid` is live, verify PID liveness, socket health, and recorded Postgres port before stopping the ownerless process.
4. Reset rebuildable stores for `local_authoritative`.
5. Start embedded Postgres and wait for loopback TCP readiness.
6. For `local_authoritative` (skipped on `local_lightweight`), start embedded NornicDB (or explicit process mode) and wait for loopback HTTP `/health` + Bolt handshake.
7. Write `owner.json`, start local service socket and watcher/index pipeline, and serve CLI/MCP attach traffic.

In `local_authoritative`, `eshu-ingester --watch` may exit cleanly after finishing collection; the supervisor logs this allowed exit and keeps Postgres, NornicDB, and `eshu-reducer` running so queues drain and reads stay served.

### Clean Shutdown and Signals

`SIGINT` and `SIGTERM` trigger graceful shutdown; `SIGKILL` triggers crash recovery on next start. Shutdown order: (1) stop intake, (2) cancel watcher, (3) stop child runtimes and wait for exit (durable Postgres queue retains canceled projector work for lease-expiry reclaim), (4) quiesce and stop NornicDB (if present), (5) flush and stop embedded Postgres (Postgres always outlives its writers), (6) remove `owner.json`, (7) release `owner.lock`.

### Crash Recovery

On restart: (1) WAL-recover Postgres, (2) if `owner.json` names a live `graph_pid`, attempt clean stop before reclaiming, (3) detect stale records and verify lock + PID + socket + protocol before stopping ownerless `postmaster.pid`, (4) reclaim ownership only after liveness/stop checks succeed, (5) rebuild derived local caches as needed. Graph health requires live `graph_pid`, HTTP `/health`, and loopback Bolt connect.

### Attach Model and Concurrency

Commands like stdio `eshu mcp start` attach to a healthy workspace owner rather than starting a competing ingester. If no owner exists, stdio `eshu mcp start` starts an ephemeral self-hosted owner defaulting to `local_authoritative` (pass `--profile local_lightweight` or `ESHU_QUERY_PROFILE=local_lightweight` for Postgres-only; `eshu index` keeps `local_lightweight`), emits a self-hosted notice, and stops cleanly when stdio closes. Local query concurrency is bounded by one global worker pool per owner (excess calls queue briefly or fail fast with `error.code=overloaded`).

## Verification

```bash
cd go
go test ./internal/eshulocal -run 'TestResolveWorkspaceRoot|TestBuildLayoutUsesStableWorkspaceIDForSymlinks|TestOwnerRecordRoundTrip|TestPrepareWorkspace|TestValidateOrReclaimOwner|TestEnsureLayoutVersion' -count=1
go test ./cmd/eshu -run 'TestResetLocalAuthoritativeStatePreservesPostgresBinariesAndLogs|TestRunGraphStartExecsAuthoritativeLocalHost|TestGraphStop|TestRuntimeConfigFromOwnerRecordDefaultsAuthoritativeBackendToNornicDB' -count=1
```

## Related Docs

- [Graph Backend Installation and Operations](graph-backend-operations.md)
- [Environment Variables and Configuration](environment-variables.md)
- [Local Binaries](../run-locally/index.md#local-binaries-unvalidated)

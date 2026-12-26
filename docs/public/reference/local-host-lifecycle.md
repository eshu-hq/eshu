# Local Eshu Service Lifecycle

!!! warning "Embedded NornicDB local mode is not currently validated"
    This page documents the internal lifecycle of the single-process local Eshu
    owner (`eshu graph start` / workspace-local `eshu mcp start`), which uses
    embedded NornicDB for `local_authoritative`. Because embedded NornicDB is
    not currently validated, use
    [Docker Compose](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md)
    with Neo4j for local development until an embedded graph backend is
    qualified.

This document defines the intended shutdown and recovery sequence for the
local Eshu service.

## Normal Startup

1. acquire `owner.lock`
2. validate `VERSION`
3. validate or reclaim stale service record
4. if no owner record remains but the workspace Postgres data directory still
   has a live `postmaster.pid`, verify PID liveness, socket health, and the
   recorded Postgres port before stopping that ownerless process
5. start embedded Postgres and wait until it accepts local connections
6. if profile is `local_authoritative`, start embedded NornicDB and wait until
   its recorded loopback health and Bolt endpoints accept connections
7. start local service socket
8. start watcher / index pipeline
9. begin serving CLI and MCP attach traffic

Step 6 is skipped entirely on `local_lightweight`. Embedded NornicDB is the
default local-authoritative graph runtime; process mode is an explicit testing
override documented in `graph-backend-installation.md` and
`graph-backend-operations.md`.

In `local_authoritative`, `eshu-ingester --watch` may exit cleanly after it has
finished the current collection stream. That is not a service shutdown signal:
the local Eshu service keeps Postgres, NornicDB, and `eshu-reducer` alive so
queued projection/reduction work can drain and attached CLI/MCP reads can keep
using the service. The supervisor logs that allowed child exit so operators can
distinguish intentional collection completion from service teardown.

## Clean Shutdown

1. stop accepting new work
2. drain or cancel watcher intake
3. request child runtimes to stop and wait for them to exit cleanly
4. allow durable queues to retain any canceled in-flight projector work so a
   later local start can reclaim and retry it once the queue lease expires
5. if profile is `local_authoritative`, signal the graph backend to stop
   accepting new writes and wait for quiesce
6. flush and stop the graph backend runtime (if present)
7. flush and stop embedded Postgres
8. remove service record or mark shutdown complete
9. release `owner.lock`

Ordering note: Postgres outlives the child runtimes that write to it. The
current local-lightweight host requests a clean child shutdown first and then
stops Postgres only after those children have exited. If a projector batch is
canceled during shutdown, the durable Postgres queue remains the recovery point
for a subsequent local start after lease-based reclaim.

## Crash Recovery

On restart:

1. recover Postgres via normal WAL replay
2. if a graph backend PID is recorded in `owner.json`, probe its health;
   if still alive but the Eshu service is dead, attempt a clean internal stop
   through the recorded PID before reclaiming
3. detect stale service records
4. if `owner.json` was already removed but `postmaster.pid` remains live in the
   workspace Postgres data directory, stop it only after `owner.lock` is held
   and PID, socket, and Postgres protocol probes all agree
5. reclaim ownership only after lock acquisition, liveness checks, and
   any graph-backend stop step above has succeeded
6. rebuild any derived local caches if necessary

For the current NornicDB-backed path, graph health is loopback-TCP based:

- `graph_pid` must still be alive
- `graph_http_port` must answer `GET /health`
- `graph_bolt_port` must still accept loopback TCP connections

## Concurrency Note

MCP stdio requests should be multiplexable, but the runtime must enforce bounded
concurrency rather than unbounded fan-out under heavy client load.

Initial target:

- one bounded global query worker pool per local Eshu service
- requests beyond the pool limit queue briefly or fail fast with
  `error.code=overloaded`

## Attach Model

The long-running local Eshu service manages the workspace and watcher lifecycle.
Other commands such as `eshu mcp start` in stdio mode should attach to that
service rather than trying to start competing ingesters for the same workspace.

If `eshu mcp start` runs in stdio mode and no healthy service exists for the
workspace, it may start an ephemeral local Eshu service for that workspace. That
self-hosted owner defaults to the `local_authoritative` profile (embedded
Postgres + NornicDB + reducer + ingester) so graph-backed MCP questions are
answerable on a fresh install; `eshu mcp start --profile local_lightweight` (or
`ESHU_QUERY_PROFILE=local_lightweight`) opts back into the Postgres-only owner.
Watch-mode owners started by the lightweight indexer (`eshu index`) keep the
`local_lightweight` default. In that mode it must:

- acquire normal workspace ownership
- start the same embedded Postgres and watcher lifecycle needed for its scope
- emit an operator-visible note that it is running in self-hosted local mode
- cleanly stop and release ownership when the stdio session ends

## Signal Handling

- `SIGINT`
  - graceful stop path
- `SIGTERM`
  - graceful stop path
- `SIGKILL`
  - crash-recovery path on next start

# cmd/reducer

`cmd/reducer` builds the `eshu-reducer` binary. It is a thin entrypoint: all
runtime wiring lives in [`go/internal/app/reducer`](../../internal/app/reducer/README.md),
and this package only decides whether to print a version or start that runtime.

The reducer is the long-running worker that drains the reducer queue in
Postgres and writes cross-domain results to the graph and to read models. The
[resolution engine service page](../../../docs/public/services/resolution-engine.md)
describes what it does for operators.

## What `main.go` does

| Step | Code | Behavior |
| --- | --- | --- |
| Version probe | `runMain` calls `buildinfo.PrintVersionFlag(args, stdout, "eshu-reducer")` | `--version` or `-v` as the only argument prints the build version and exits `0` before any store or telemetry setup. A write error on stdout exits `1`. |
| Run | `runMain` calls `appreducer.Run(ctx)` with `context.Background()` | Any other arguments are ignored. Startup and runtime failures are logged with `slog.Error("reducer failed", "error", err)` and the process exits `1`. |
| Exit | `main` | Exits with the code from `runMain` when it is non-zero. |

`runMain` takes the run function as a parameter so `main_test.go` can cover the
version path, the stdout write error, and error propagation without starting a
runtime.

## Where it fits

```mermaid
flowchart LR
  ingester["eshu-ingester\n(facts + source-local projection)"] --> queue[("Postgres\nreducer queue")]
  queue --> reducer["eshu-reducer\n(this binary)"]
  reducer --> graph[("Neo4j")]
  reducer --> pg[("Postgres\nread models, phase state")]
```

## Where the runtime lives

`appreducer.Run` boots telemetry, opens Postgres and Neo4j, builds the
reducer service with its domain handlers, mounts the hosted admin and status
server, and manages startup and shutdown of background maintenance loops. The
package documentation in `go/internal/app/reducer` owns that contract:

| Subpackage | Responsibility |
| --- | --- |
| `graph/` | Neo4j session adapters, write backpressure, canonical graph writers |
| `handlers/` | Domain handler groups and read-model projectors |
| `maintenance/` | Retention, liveness, backfill, and sweeper loops |
| `telemetry/` | Observable gauges and snapshot refreshers |
| `ifa/` | Build-tagged fault-injection decorator |

Domain logic (handlers, queue claim, retry) lives in `go/internal/reducer`.

## Configuration

The reducer reads its settings from `ESHU_*` environment variables parsed in
`go/internal/app/reducer` (`config.go` and neighbours). This package defines
none of its own. Use these references instead of a copy here:

- [Reducer and projection variables](../../../docs/public/reference/env-registry/reducer-and-projection.md)
  (generated from the env registry)
- [Resolution engine service page](../../../docs/public/services/resolution-engine.md)
  for retry, backoff, and handler-timeout behavior

## Operations

- [OPERATIONS.md](OPERATIONS.md): telemetry, scaling, runtime invariants, and
  the runbook for retiring leftover name-only Workload nodes.
- [background-maintenance.md](background-maintenance.md): the background loops
  that start beside the queue drain, what disables them, and shutdown bounds.
- [Telemetry overview](../../../docs/public/reference/telemetry/index.md)

## Related docs

- [Service runtimes](../../../docs/public/deployment/service-runtimes.md#resolution-engine-lane-topology-41)
- [`go/internal/reducer`](../../internal/reducer/README.md): handler and queue
  domain logic

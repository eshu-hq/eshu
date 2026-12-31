# stack — isolated conformance runtime stack

`go/tools/internal/conformance/stack` provides the runtime lifecycle primitives
used by `go/tools/internal/conformance/runner` and `go/tools/cmd/eshu-conformance`.

## Responsibilities

- **Isolated Docker stacks (`stack.go`)**: Allocates free local TCP ports on
  `127.0.0.1:0`, launches fresh `postgres:18-alpine` (overridable via
  `POSTGRES_IMAGE`) and `neo4j:5-community` (overridable via `NEO4J_IMAGE`)
  containers with unique names, verifies Postgres SQL and Neo4j Bolt readiness,
  supports in-place Neo4j container restarts, and guarantees `docker rm -f`
  cleanup on close unless `Keep` is enabled.
- **No-Docker mode (`stack.go`)**: Connects to caller-provided Postgres DSN and
  Neo4j Bolt URI/credentials without invoking Docker.
- **Direct Go schema bootstrap (`schema.go`)**: Applies Postgres DDL via
  `postgres.ApplyBootstrap` and Neo4j DDL via
  `graph.EnsureSchemaWithBackendStrict` directly in Go.
- **Host binary builder (`binaries.go`)**: Compiles `ingester` and `reducer`
  (standard, determinism-teeth, and fault-injection variants) once per run with
  `CGO_ENABLED=1` and `-std=gnu17`.
- **Managed processes (`process.go`)**: Starts, logs, signals (`SIGKILL` or
  graceful `SIGTERM`), and tails background service logs.
- **Canonical graph reader (`graph_reader.go`)**: Streams nodes and edges from
  Neo4j over Bolt into `graphdump.Canonicalize` and produces SHA-256 digests
  plus unified diffs on mismatch.
- **Queue drain & fault helpers (`drain.go`)**: Polls `fact_work_items`,
  `shared_projection_intents`, and `cross_scope_completion_events` for clean or
  terminal drains, reads sorted dead-letter records, waits for active claims,
  counts retries, and redelivers succeeded reducer rows.

## Telemetry

This package is a local and CI test harness; it emits no production runtime
metrics or spans. Service processes it launches retain their standard
structured logs in per-cell log files.

## Testing

```bash
cd go/tools && go test -race ./internal/conformance/stack/... -count=1
```

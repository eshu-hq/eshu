# E2E Backing Stack Lifecycle

`go/tools/internal/e2e/stack` provides isolated Postgres and Neo4j lifecycle
management for `eshu-e2e`.

## Ownership

- Ephemeral port allocation (`ReserveFreePort`) and Docker container startup
  and cleanup (`stack.go`).
- Host-side Postgres SQL (`SELECT 1`), Neo4j Bolt (`VerifyConnectivity`), and
  HTTP readiness probes (`ready.go`).

## Dependencies

- `github.com/jackc/pgx/v5/stdlib` for host-side Postgres SQL readiness.
- `github.com/neo4j/neo4j-go-driver/v5/neo4j` for host-side Bolt readiness.
- Host `docker` CLI when running in managed container mode.

## Operations and Failure Modes

- Managed containers are uniquely named `eshu-e2e-pg-<pid>-<rand>` and
  `eshu-e2e-neo4j-<pid>-<rand>` and bound exclusively to `127.0.0.1`.
- Partial startup failures immediately remove any already-launched container
  unless `Keep` is set.
- `NoDocker` mode fails closed if `PostgresDSN` or `Neo4jURI` is missing.

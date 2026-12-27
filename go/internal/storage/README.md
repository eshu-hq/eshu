# Storage

`storage` contains the concrete persistence adapters for Eshu. This directory
is a navigation root, not a Go package — each child has its own rich
`README.md`.

Postgres stores facts, queue state, content, status, and recovery data.
The Cypher subpackage defines backend-neutral graph write contracts behind
the `Executor` seam. Neo4j and NornicDB compatibility must stay behind that
seam and documented dialect adapters.

## Layout

```mermaid
flowchart TB
  callers[projector / reducer / query] --> cypher[storage/cypher\n Statement, Plan, Executor seam]
  cypher --> neo4j_driver[neo4j-go-driver]
  cypher --> nornicdb_driver[NornicDB driver]
  callers --> postgres[storage/postgres\n facts, queue, status, content, recovery, decisions]
  postgres --> pgx[pgx]
```

| Subdirectory | Owns |
| --- | --- |
| `cypher/` | Backend-neutral Cypher write contracts, `Executor` seam, canonical writers, statement builders, instrumentation |
| `postgres/` | Facts, queue, status, content, recovery, decisions — all Postgres-backed durable state |

## Per-package documentation convention

Every Go package directory under `go/internal/storage/` carries two files:
`doc.go` and `README.md`. Open the child READMEs for full
flow diagrams and operational notes.

## Dependencies

This directory has no Go source of its own. Per-adapter dependencies are
documented in `storage/cypher/README.md` and `storage/postgres/README.md`.

## Telemetry

Adapter-specific telemetry is documented in each subpackage README. The
shared contract lives in `internal/telemetry`.

## Related docs

- `docs/public/architecture.md`
- `docs/internal/nornicdb/tuning.md`
- `docs/internal/gates/backend-conformance.md`

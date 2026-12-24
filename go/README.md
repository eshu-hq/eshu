# Go Runtime

The Go module owns the Eshu runtime: CLI, API, MCP server, ingester, reducer,
workflow coordinator, local owner mode, storage adapters, parser support, and
query surfaces.

Use [Local Testing](../docs/public/reference/local-testing.md) for the focused
gate that matches the surface you touched. The root README and local runbooks
show install paths for users; this directory is for maintainers working on the
runtime.

## Where to read next

This directory is the Go module root. Two children carry the actual code
and the rich documentation:

- `go/cmd/` — every Eshu binary, with per-binary `README.md` and
  `doc.go`.
- `go/internal/` — every internal package, with per-package `README.md` and
  `doc.go`.

Open `go/cmd/README.md` for the binary-to-runtime map and
`go/internal/README.md` for the internal-package layout diagram and the
where-to-start-by-intent table.

## Pipeline at a glance

```mermaid
flowchart LR
  source[git source] --> collector
  collector --> parser
  parser --> facts[(facts)]
  facts --> projector
  projector --> reducer
  projector --> cypher
  reducer --> cypher
  cypher --> graph[(Neo4j graph)]
  facts --> postgres[(postgres)]
  coreapi[eshu-core-api] --> graph
  coreapi --> postgres
  api[eshu-api satellite] -->|forwards reads| coreapi
  mcp[eshu-mcp-server satellite] -->|HTTP tool calls| coreapi
```

`eshu-core-api` (`cmd/core-api`) is the read API that opens Postgres and
Neo4j. The MCP server ships from the `eshu-mcp` repository as
`eshu-mcp-server`; it registers the 219 read-only tools defined in
`internal/mcp` (`ReadOnlyTools`, pinned by `TestReadOnlyTools`) and sends each
tool call to the core read API over HTTP through `-core-base-url`. In local
workspace mode the supervisor starts a per-session read API
(`cmd/eshu-local-api`, or `eshu-core-api` on Neo4j) and points the MCP server
at it.

The parser registry (`internal/parser`) covers 20 programming languages
(TypeScript and TSX count once) plus infrastructure and configuration formats;
`docs/public/languages/support-maturity.md` is the per-language matrix.

## Per-package documentation convention

Every Go package directory under `go/` carries two docs with separate jobs:

- `doc.go` for the godoc contract.
- `README.md` for the architectural and operational lens humans read.

The `eshu-folder-doc-keeper` skill at `.agents/skills/` defines the
writing standards. The drift checker at
`scripts/check-docs-stale.sh` warns when source moves under a stale
README/doc.go pair. The slop gate at `scripts/verify-doc-claims.sh`
confirms every backticked Go identifier appears in source and every
file:line cite resolves correctly.

## Dependencies

This is the Go module root, not a Go package. Internal package boundaries
are documented under `go/internal/*/README.md` and
`go/internal/*/doc.go`.

## Telemetry

The runtime telemetry contract is owned by `internal/telemetry`. All
runtime-affecting packages route metrics, spans, and structured logs
through that contract.

## Related docs

- `docs/public/architecture.md`
- `docs/public/deployment/service-runtimes.md`
- `docs/public/reference/local-testing.md`

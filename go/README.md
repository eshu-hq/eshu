# Go Runtime

The Go module owns the core Eshu runtime binaries and packages: CLI, headless
`core-api`, ingester, reducer, workflow coordinator, local owner mode, storage
adapters, parser support, and pure API/MCP wire-contract metadata. Standalone
`eshu-api` (HTTP query, auth, Ask Eshu, OpenAPI) and `eshu-mcp-server` ship
from their satellite repositories.

Use [Local Testing](../docs/public/reference/local-testing.md) for the focused
gate that matches the surface you touched. The root README and local runbooks
show install paths for users; this directory is for maintainers working on the
runtime.

## SDK & External Contract Boundary

[`github.com/eshu-hq/eshu-sdk/*`](https://github.com/eshu-hq/eshu-sdk) is the
sole canonical Go SDK for external collectors, thin clients, and satellites
(see [SDK Compatibility](../docs/public/extend/index.md#sdk-compatibility-eshu-hqeshu-sdk)). The
in-repo `sdk/go/*` modules (`sdk/go/apicontract`, `sdk/go/collector`,
`sdk/go/factschema`) are **legacy + in-tree gate input only** — not a live
mirror of `eshu-sdk` — and new external consumers must not pin them.

## Where to read next

This directory is the Go module root. Three children carry the actual code
and documentation:

- `go/cmd/` — every Eshu binary, with per-binary `README.md` and
  `doc.go`.
- `go/internal/` — every internal package (including `go/internal/conformance`),
  with per-package `README.md` and `doc.go`.
- `go/pkg/` — shared importable data-plane helpers (`go/pkg/log` for canonical
  `slog` attribute constructors backed by `go/internal/telemetry`).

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
  coreapi[eshu-core-api] --> postgres
  api[eshu-api satellite] --> graph
  api --> postgres
  mcp[eshu-mcp-server satellite] -->|HTTP tool calls| api
```

`eshu-core-api` (`cmd/core-api`) is the headless core daemon opening bounded
Postgres only: it runs admin bootstrap seeding, background OIDC session
refresh, probes (`/health`, `/readyz`, `/metrics`), and optional internal
commit-claim intake (`:8089`), with no Neo4j driver and no HTTP query mux.
Standalone `eshu-api` (from the `eshu-api` repository) serves all HTTP query
and auth routes directly against Postgres and Neo4j. `eshu-mcp-server` (from the `eshu-mcp` repository) serves the read-only MCP
tool catalog (mirrored as 219 tools in `internal/apicontract/toolcatalog`,
`ReadOnlyTools`, pinned by `TestReadOnlyTools`, for CLI and audit/gate checks)
and routes HTTP tool calls to `eshu-api` via `-core-base-url`. In local workspace mode,
the supervisor starts standalone `eshu-api` (never retired
`cmd/eshu-local-api`) and points `eshu-mcp-server` at it.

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

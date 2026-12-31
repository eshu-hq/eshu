# Go Runtime

The Go module owns the 7 pure-Go core Eshu runtime binaries (`eshu-admin`,
`eshu-ingester`, `eshu-bootstrap-index`, `eshu-reducer`,
`eshu-collector-component-extension`, `eshu-derived-planner`, and
`eshu-bootstrap-data-plane`) and internal packages: ingestion, source-local
projection, cross-source reduction, bootstrap runners, derived planning,
component extension hosting, storage adapters, and pure API/MCP wire-contract
metadata.

User-facing query, discovery, analysis, onboarding, security-scan, and report
CLI commands ship from the standalone `eshu-hq/eshu-cli` repository. Standalone
`eshu-api` (`eshu-hq/eshu-api`), `eshu-mcp-server` (`eshu-hq/eshu-mcp`),
`eshu-parser` (`eshu-hq/eshu-parser`), and `eshu-collector-git`
(`eshu-hq/eshu-collector-git`) also ship from their satellite repositories.

Use [Local Testing](../docs/public/reference/local-testing.md) for the focused
gate that matches the surface you touched. The root README and local runbooks
show install paths for users; this directory is for maintainers working on the
runtime.

## SDK & External Satellite Boundary

- [`github.com/eshu-hq/eshu-sdk/*`](https://github.com/eshu-hq/eshu-sdk) is the
  sole canonical Go SDK for external collectors, thin clients, and satellites
  (see [SDK Compatibility](../docs/public/extend/index.md#sdk-compatibility-eshu-hqeshu-sdk)).
  This repository does not ship an in-tree `sdk/go/` module tree.
- Source-code parsing and Git repository collection live out of tree in
  `eshu-hq/eshu-parser` and `eshu-hq/eshu-collector-git`, invoked by core
  `eshu-ingester`, `eshu-bootstrap-index`, and `eshu-collector-git` over the
  satellite protocol. See
  [Language Support Maturity](../docs/public/languages/support-maturity.md) for
  the per-language support matrix.
- Standalone `eshu-api` (`eshu-hq/eshu-api`) serves all HTTP query, auth,
  Ask Eshu, and OpenAPI routes directly against Postgres and Neo4j.
- Standalone `eshu-mcp-server` (`eshu-hq/eshu-mcp`) serves the read-only MCP
  tool catalog (mirrored as 221 tools in `internal/runtime/apicontract/toolcatalog`,
  `ReadOnlyTools`, pinned by `TestReadOnlyTools`, for CLI and audit/gate
  checks) and routes HTTP tool calls to `eshu-api`.

## Where to read next

This directory is the Go module root. Four children carry the code and
documentation:

- `go/cmd/` — shipped Eshu runtime binaries, verifier gates, and E2E test
  mocks, each with its own `README.md` and `doc.go`.
- `go/internal/` — internal runtime packages, each with its own `README.md`
  and `doc.go`.
- `go/tools/` — the nested tools module (`go/tools/cmd/` and
  `go/tools/internal/`, including `go/tools/internal/devcmd/` for repository
  developer and CI helper binaries that are never shipped as runtime
  services), each package with its own `README.md` and `doc.go`.
- `go/pkg/` — shared importable data-plane helpers (`go/pkg/log` for canonical
  `slog` attribute constructors backed by `go/internal/telemetry`).

Open `go/cmd/README.md` for the binary-to-runtime map and
`go/internal/README.md` for the internal-package layout diagram and the
where-to-start-by-intent table.

## Pipeline at a glance

```mermaid
flowchart LR
  source[git source] --> gitsat[eshu-collector-git + eshu-parser satellites]
  gitsat --> ingester[eshu-ingester]
  ingester --> facts[(facts)]
  facts --> projector
  projector --> reducer
  projector --> cypher
  reducer --> cypher
  cypher --> graph[(Neo4j graph)]
  facts --> postgres[(postgres)]
  api[eshu-api satellite] --> graph
  api --> postgres
  mcp[eshu-mcp-server satellite] -->|HTTP tool calls| api
```

`eshu-ingester` (`cmd/ingester`) is the core image's default command
(`CMD ["eshu-ingester"]`) and hosts source-local projection alongside the
optional commit-claim (`:8089`) and webhook intake listeners. Standalone
`eshu-api` (`eshu-hq/eshu-api`) owns all HTTP query, auth/session lifecycle,
Ask Eshu, and OpenAPI routes against Postgres and Neo4j; `eshu-admin`
(`cmd/eshu-admin`) is the core operator CLI, while user-facing CLI commands
ship from `eshu-cli` and zero-Docker local SQLite MCP ships from `eshu-local`.

## Per-package documentation convention

Every Go package directory under `go/cmd/`, `go/internal/`, `go/tools/cmd/`, and `go/tools/internal/` carries two docs
with separate jobs:

- `doc.go` for the godoc contract (`go doc ./<pkg>`).
- `README.md` for the architectural and operational lens humans read.

`scripts/verify/package-docs.sh` enforces that changed packages carry both
files, and `scripts/verify/check-docs-stale.sh` warns when source moves under a stale
`README.md`/`doc.go` pair.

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

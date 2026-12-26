# localmcp

## Purpose

Temporary core stdio-only JSON-RPC 2.0 MCP adapter and git-hook installer for
zero-Docker single-machine embedded SQLite code-graph workflows (`eshu local`).

## Ownership boundary

Owns stdio JSON-RPC framing (`ServeStdio` over `QueryExecutor` and optional
`AutoIndexer`), tool surface advertisement (`core_router` default, `router`,
and `full` which advertises all 8 domain tools plus `find_tool`/`call_tool`),
`shape=structured` response rendering, hard 64 KiB response byte-budget
enforcement, git `post-commit`/`post-checkout` hook installation, and client
config snippets (`claude`, `codex`, `antigravity`). Opens no HTTP or socket
listener and proxies no hosted tool.

## Dependencies

Strictly bounded by an import-allowlist invariant test: standard library,
`go/internal/storage/localgraph`, `go/internal/localgraphquery`,
`go/internal/apicontract`, `go/internal/apicontract/resultshape`,
`go/internal/buildinfo`, and `go/internal/eshulocal`. Must remain
`CGO_ENABLED=0` pure Go.

## Telemetry

Writes structured `slog` records exclusively to `stderr` (never `stdout`) and
exposes query latency and response budget-cut counters.

## Gotchas / invariants

- Recorded temporary exception to `#13258` in
  `docs/internal/design/eshu-ecosystem-repository-migration.md`; retires once
  `eshu-mcp` serves the local SQLite backend directly.
- `stdout` carries newline-delimited JSON-RPC 2.0 messages only.

## Related docs

- `docs/internal/design/local-sqlite-code-graph-and-agent-ux.md`
- `docs/internal/design/eshu-ecosystem-repository-migration.md`

# ownership MCP tool package

Owns the `resolve_resource_owners` MCP tool definition and route adapter for
`POST /api/v0/ownership/resolve` (issue #12463).

## Ownership and boundaries

- `tools.go` — declares `Tools()` returning `resolve_resource_owners` with a
  bounded `resources` array schema (`maxItems: 100`, no `minItems` per MCP
  router schema validation; `>= 1` is enforced by the HTTP handler) plus
  optional `limit` (1..100, default 100) and `offset` (>= 0, default 0)
  paging the `resources` array.
- `routes.go` — declares `Route()` mapping `resolve_resource_owners` to
  `POST /api/v0/ownership/resolve` with the JSON body `{"resources": [...]}`; `limit` and `offset` are
  forwarded only when supplied (an explicit 0 reaches the handler, which
  rejects it with 400).
- Root `go/internal/mcp` appends `ownershipTools()...` at the end of
  `ReadOnlyTools()` and dispatches through `adaptChildRoute(ownershiptools.Route)`.

## Telemetry

MCP dispatch metrics (`eshu_dp_mcp_tool_calls_total`,
`eshu_dp_mcp_tool_duration_seconds`) are emitted by root `internal/mcp`
dispatch; backend tracing is emitted by `go/internal/query/ownership`
(`query.ownership_resolve`).

# MCP observability asset route selection

## Purpose

Owns tool definitions and pure internal-request selection for the three fleet
observability MCP tools (#12237):

- `list_observability_dashboards` (`GET /api/v0/observability/dashboards`)
- `list_observability_rules` (`GET /api/v0/observability/rules`)
- `list_observability_signals` (`GET /api/v0/observability/signals`)

## Ownership boundary

Owns family membership, tool input schemas, and pure argument-to-request
translation. Root `internal/mcp` owns global registration order, dispatch,
authorization, timeouts, envelopes, and telemetry.
`internal/query/observability/assets` owns query execution, validation, keyset
pagination, graph bindings, and fail-closed scope grants.

## Exported surface

- `Tools() []toolcontract.ToolDefinition` returns the three fleet observability
  tool definitions in deterministic registration order.
- `Route(toolName string, args routecontract.Arguments) (routecontract.Request, bool)`
  selects the internal HTTP GET request for tools owned by this package and
  returns `handled=false` for every other tool name.

See `doc.go` for the godoc contract.

## Dependencies

- `internal/mcp/contract/route` for decoded arguments and internal requests.
- `internal/mcp/contract/tool` for tool definitions.

## Telemetry

None. Route selection builds in-memory values only; transport and HTTP handler
telemetry remain in `internal/mcp` and `internal/query/observability/assets`.

## Gotchas / invariants

- All 11 filter keys (`q`, `provider`, `state`, `severity`, `namespace`,
  `service_name`, `scope_id`, `asset_kind`, `workload_id`, `repo_id`,
  `pagerduty_service_id`) plus `cursor` are forwarded only when non-empty so
  omitted parameters are not sent as empty filter values.
- `limit` defaults to `50` via `routecontract.Arguments.IntOr`; the HTTP
  handler enforces the `1..200` bound.
- `Route` returns a fresh query map on every call.

## Verification

From `go/`, run:

```bash
go test -race -count=1 ./internal/mcp/observability/assets/...
go vet ./internal/mcp/observability/assets/...
```

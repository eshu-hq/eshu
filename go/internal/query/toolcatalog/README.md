# Tool catalog

## Purpose

`toolcatalog` is core's read-only view of the MCP tool surface the eshu-mcp
satellite serves, plus the in-process dispatch Ask Eshu uses to run those
tools against the query HTTP handlers directly.

## Ownership boundary

The eshu-mcp satellite owns the MCP transport, tool registration, and
dispatch truth. This package owns only the committed
`tools.generated.json` snapshot (tool names, descriptions, input schemas,
and the HTTP route each tool resolves to) and a thin resolver/runner over
it. When the satellite's surface changes, the snapshot must be recaptured
from the satellite's registry in the same change that bumps the satellite
pin; the capability inventory reconciles these names against the surface
inventory artifact.

`RunReadOnlyTool` dispatches one bounded (30s) synchronous in-process
request through the caller's authenticated handler and parses the canonical
`{data, truth, error}` envelope. Response budgets, result shaping, the
`fields` presentation filter, and transport auth stay with the satellite
and are deliberately not reproduced here.

## Exported surface

- `ReadOnlyTools`, `Names`, `Lookup` — the advertised definitions.
- `Resolve` — tool name + arguments to the inner HTTP `Request`.
- `RunReadOnlyTool` — execute one tool against an `http.Handler`.
- `ToolDefinition`, `ToolAnnotations` — the published tool-definition shape.

## Dependencies

`internal/query/querycontract` for the response envelope; otherwise the
standard library. The artifact is embedded, so no filesystem or network
read happens at runtime.

## Telemetry

None of its own. Inner reads emit through the query handlers they reach,
and the Ask engine records its own tool-call spans around the runner.
No-Observability-Change: eshu_dp_mcp_transport_auth_denied_total

## Gotchas

- Route building is generic: path placeholders, recorded query keys, and
  recorded body keys are filled from same-named (or capture-mapped)
  arguments. A satellite tool whose route needs derived argument reshaping
  beyond that must recapture the artifact with the mapping recorded.
- Query/body defaults are mostly the handlers' own: when an argument is
  absent the key is omitted unless a constant was captured for it.

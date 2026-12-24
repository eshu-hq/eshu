# MCP result shape

## Purpose

`resultshape` names the two wire layouts of an MCP `tools/call` result.

- `Dual` (default): text summary, the envelope again as an embedded resource,
  and `structuredContent`.
- `Structured`: one text summary and `structuredContent`, so a tool result's
  payload crosses the wire once.

## Ownership boundary

This package owns the value, `Parse`, and `OrDual`. The eshu-mcp satellite
renders results in the chosen shape; core consumers (`internal/cli/mcpsetup`,
`cmd/golden-corpus-gate`) only name the shape when configuring or probing
that satellite. This package moved from `internal/mcp/result/shape` when the
in-tree MCP transport retired to the satellite (#13258).

## Exported surface

- `Mode`, `Dual`, `Structured`
- `Parse`, `OrDual`

## Dependencies

Standard library only.

## Telemetry

None. The satellite labels its response-budget instruments with the shape.

## Gotchas

- `Parse` does not trim. Callers that accept padded input trim first.
- `OrDual` returns `Structured` only for exactly `Structured`; the zero value
  and any unrecognized `Mode` become `Dual`.

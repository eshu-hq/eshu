# MCP tools/list paging

## Purpose

`paging` splits a `tools/list` result into bounded pages.

## Ownership boundary

It owns the page limits and the cursor encoding. The caller chooses which tools
are listed and in what order, and maps `ErrInvalidCursor` to JSON-RPC `-32602`.

## Exported surface

- `List` returns the page that the request params select.
- `MaxTools`, `MaxBytes`, `Page`, `ErrInvalidCursor`.

See `doc.go` for the godoc contract.

## Dependencies

Only `internal/mcp/contract/tool`.

## Telemetry

None here. `internal/mcp` logs rejected params and served pages.

## Gotchas / invariants

A page always holds at least one tool, so one definition larger than
`MaxBytes` goes out alone. The cursor is an offset: it is not valid across a
changed registry or surface.

## Related docs

- [MCP package](../README.md)
- [MCP reference](../../../../docs/public/reference/mcp-reference.md)

# MCP tools/list paging

## Purpose

`paging` splits a `tools/list` result into bounded pages, and re-mints the
canonical `pagination` block of a tool reply the response budget trimmed.

## Ownership boundary

It owns the page limits and the cursor encoding. The caller chooses which tools
are listed and in what order, and maps `ErrInvalidCursor` to JSON-RPC `-32602`.

## Exported surface

- `List` returns the page that the request params select.
- `MaxTools`, `MaxBytes`, `Page`, `ErrInvalidCursor`.
- `Trimmed` rebuilds a trimmed page's `pagination` block: `has_more` holds,
  the total is a lower bound, and `next_args` is the continuation that resumes
  at the first dropped row (absent when the caller withholds it), so a budget
  page never hands out the handler's stale continuation (#12746).

See `doc.go` for the godoc contract.

## Dependencies

`internal/mcp/contract/tool` and `internal/query/pagination`.

## Telemetry

None here. `internal/mcp` logs rejected params and served pages.

## Gotchas / invariants

A page always holds at least one tool, so one definition larger than
`MaxBytes` goes out alone. The cursor is an offset: it is not valid across a
changed registry or surface.

## Related docs

- [MCP package](../README.md)
- [MCP reference](../../../../docs/public/reference/mcp-reference.md)

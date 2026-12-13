# MCP tool annotations

## Purpose

`annotation` builds the MCP annotations Eshu advertises on its tools.

## Ownership boundary

It owns the four read-only hints and the title spelling. Tool membership,
order, schemas, and the `tools/list` transport stay with `internal/mcp` and the
registration packages.

## Exported surface

- `ApplyReadOnly` annotates a freshly built definition slice.
- `Title` turns a snake_case tool name into its title.

See `doc.go` for the godoc contract.

## Dependencies

Only `internal/mcp/contract/tool`.

## Telemetry

None. MCP transport telemetry remains in `internal/mcp`.

## Gotchas / invariants

Annotations are client hints, not authorization. A tool that writes must not be
passed to `ApplyReadOnly`. Add an entry to the spelling table in `title.go`
when a new name carries an acronym.

## Related docs

- [MCP package](../README.md)
- [MCP reference](../../../../docs/public/reference/mcp-reference.md)

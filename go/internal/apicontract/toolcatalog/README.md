# Tool catalog

## Purpose

`toolcatalog` provides core's read-only snapshot of the MCP tool definitions
served by the `eshu-mcp` satellite.

## Ownership boundary

The `eshu-mcp` satellite owns MCP transport, tool registration, and request
dispatch. This package owns only the embedded `tools.generated.json` snapshot
and the read-only catalog accessor used by `capability-inventory`, CLI MCP
setup checks, and offline contract tests. It performs no HTTP or in-process
tool dispatch.

When the satellite's read-only tool surface changes, recapture
`tools.generated.json` from the satellite registry in the same change that
updates the satellite pin so the capability inventory and surface tests stay
aligned.

## Exported surface

- `ReadOnlyTools` — returns every advertised `ToolDefinition` in snapshot order.
- `ToolDefinition` — published MCP tool name, description, input schema,
  optional annotations, and optional output schema.
- `ToolAnnotations` — optional MCP tool behavior hints (client metadata only,
  never an authorization control).

## Dependencies

Standard library only (`embed`, `encoding/json`, `fmt`, `sync`). The snapshot
is embedded at build time, so no filesystem or network read happens at runtime.

## Telemetry

None. The package parses embedded static JSON in memory.

## Gotchas

- `ReadOnlyTools` panics if the embedded `tools.generated.json` snapshot is
  malformed or contains duplicate tool names; package unit tests pin snapshot
  integrity at build time.

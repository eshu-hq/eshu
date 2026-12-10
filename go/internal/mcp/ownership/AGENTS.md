# ownership MCP tool contributor guide

Scope: `go/internal/mcp/ownership/`. Inherits root `AGENTS.md`.

## Invariants

- Do not add files to parent `go/internal/mcp/` (dirgate file-count cap).
- Keep filename stutter out of this directory (never prefix files with
  `ownership_`).
- Never emit `minItems` in `InputSchema` (`go/internal/mcp/router/validate.go`
  rejects `minItems`); keep `maxItems: 100` and let `POST /api/v0/ownership/resolve`
  enforce the lower bound (`>= 1`).
- Keep `Tools()` appended at the end of `ReadOnlyTools()` in
  `go/internal/mcp/types.go` so earlier tool registration index pins do not shift.

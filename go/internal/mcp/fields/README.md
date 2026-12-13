# internal/mcp/fields

The `fields` tool argument.

- `Inject` adds the property to every tool input schema. `mcp.ReadOnlyTools`
  and `router.Tools` call it.
- `Split` removes the argument before route selection, so no HTTP route ever
  receives it (several decode their bodies with unknown fields rejected).
- Projection rules and limits live in `internal/query/fields`.
- `Hint` is the narrowing text on truncated and budget-paged responses.

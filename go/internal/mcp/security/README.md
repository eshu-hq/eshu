# MCP Security Tools (`go/internal/mcp/security`)

Defines `list_toxic_exposure_combinations` (`Tools`) and its verbatim query
mapping (`Route`) to `GET /api/v0/security/toxic-combinations`.

## Contract

- Optional query parameters (`account`, `environment`, `min_factors`,
  `severity`, `limit`, `offset`) are forwarded verbatim when non-nil so invalid
  bounds or types fail cleanly at the HTTP handler (`400 Bad Request`).
- `nil` optional arguments are skipped.
- Keeps `internal/mcp` free of handler or graph dependencies.

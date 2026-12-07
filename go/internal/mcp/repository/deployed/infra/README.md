# Package infra (MCP `repository/deployed/infra`)

Defines and routes the `trace_repo_to_infrastructure` MCP tool to `GET /api/v0/repositories/{repo_id}/deployed-infrastructure`.

## Contract

- `Tools()` returns `[trace_repo_to_infrastructure]` appended at the tail of `mcp.ReadOnlyTools()`, requiring `repo_id` and accepting optional filters `provider`, `account_id`, `region`, `resource_type`, `environment`, `include_dns`, `limit`, and `cursor`.
- `Route()` forwards every present filter argument verbatim (never coercing or dropping wrong-typed or non-integral values) so the HTTP handler validates bounds and cursors consistently.

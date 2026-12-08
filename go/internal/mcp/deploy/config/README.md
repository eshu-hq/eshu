# mcp/deploy/config

`config` (`mcp/deploy/config`) owns the `list_deployment_config_inventory` read-only MCP
tool and maps arguments untouched to `POST /api/v0/deployment-config/query`.

| Tool | HTTP Method | Target |
| --- | --- | --- |
| `list_deployment_config_inventory` | `POST` | `/api/v0/deployment-config/query` |

Unknown fields are blocked both by `additionalProperties: false` on the JSON
schema and by the strict HTTP handler decoder (`internal/query/deploy/config`).

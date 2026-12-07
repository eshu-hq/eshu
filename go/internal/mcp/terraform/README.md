# mcp/terraform

Owns the MCP tool definitions and pure HTTP route selection for the Terraform
provider and module catalog (`#12225`):

| Tool | HTTP Route |
|---|---|
| `list_terraform_providers` | `GET /api/v0/terraform/providers` |
| `list_terraform_modules` | `GET /api/v0/terraform/modules` |

## Verification

```bash
GOTOOLCHAIN=go1.26.11 go -C go test -race -count=1 ./internal/mcp/terraform/...
```

# query/terraform/catalog

Serves the Terraform provider and module catalog HTTP read surfaces (`#12225`):

- `GET /api/v0/terraform/providers` (`terraform_catalog.providers.list`, MCP `list_terraform_providers`)
- `GET /api/v0/terraform/modules` (`terraform_catalog.modules.list`, MCP `list_terraform_modules`)

## Ownership

- `capability.go`: capability IDs and profile support ceilings.
- `request.go` & `cursor.go`: query-parameter validation, source normalization,
  and opaque base64url keyset cursors.
- `relationships.go`: active `USES_MODULE` `resolved_relationships` matching
  and strict scoped-grant redaction of internal `resolved_repo_id` values.
- `handler.go` & `handler_tracing.go`: HTTP handlers, truth envelopes,
  `excluded_from_comparison` / `partial_reasons`, span tracing
  (`query.terraform.providers`, `query.terraform.modules`), and
  `eshu_dp_terraform_catalog_query_duration_seconds` metrics.

## Verification

```bash
GOTOOLCHAIN=go1.26.11 go -C go test -race -count=1 ./internal/query/terraform/catalog/...
```

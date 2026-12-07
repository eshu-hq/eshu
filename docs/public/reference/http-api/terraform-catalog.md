# Terraform Provider And Module Catalog Routes

`GET /api/v0/terraform/providers` (`list_terraform_providers` over MCP) and
`GET /api/v0/terraform/modules` (`list_terraform_modules` over MCP) read
active-generation rows projected by the `terraform_catalog_projection` reducer
domain into `terraform_provider_declarations` and
`terraform_module_declarations`.

## `GET /api/v0/terraform/providers`

- **Query parameters:** `provider_source` (canonicalized, for example
  `hashicorp/aws` or `registry.terraform.io/hashicorp/aws`), `repo_id`,
  `source_kind` (`lockfile`, `required_providers`, `provider_block`,
  `applied_state`), `version_below` (`X`, `X.Y`, or `X.Y.Z`), `major_below`
  (non-negative integer, mutually exclusive with `version_below`), `group_by`
  (`none`, `provider_source`, `version`, `repo`), `limit` (default 50, max
  200), and `cursor`.
- **Version comparisons:** only `exact` and sufficiently precise `partial`
  declarations match `version_below` or `major_below`; `range`, `unresolved`
  (including `applied_state` bindings), and shorter `partial` rows are counted
  in `excluded_from_comparison` and named in `partial_reasons`.
- **Scoped tokens:** empty grants answer 200 with `truth.basis=no_backend_read`
  without querying PostgreSQL; non-empty grants restrict rows to granted
  `repo_id` or `scope_id` values before `LIMIT` and grouping.

## `GET /api/v0/terraform/modules`

- **Query parameters:** `source`, `source_kind` (`registry`, `git`, `local`),
  `version_below`, `repo_id`, `group_by` (`none`, `source`, `source_version`,
  `repo`), `limit` (default 50, max 200), and `cursor`.
- **Internal repository resolution:** joins active `resolved_relationships`
  (`relationship_type = 'USES_MODULE'` on active `relationship_generations`) to
  populate `resolved_repo_id` and computes active `consumer_count`. Under scoped
  grants, any ungranted internal `resolved_repo_id` is redacted to an empty
  string.

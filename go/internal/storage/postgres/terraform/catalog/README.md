# postgres/terraform/catalog

PostgreSQL write and read adapters for the Terraform provider and module catalog
(`terraform_provider_declarations` and `terraform_module_declarations`,
migration `452_terraform_catalog_declarations.sql`).

## Ownership

| Type | Port / Role | Purpose |
|---|---|---|
| `Writer` | Reducer projection write store | Transactionally replaces one `(scope_id, generation_id)` slice of provider and module declarations via delete + chunked upsert. |
| `Reader` | Query read-only store (`db.Queryer` / `db.ReadStore`) | Serves filtered, keyset-paginated, active-generation provider and module lists, `excluded_from_comparison` counts, `group_by` rollups, consumer counts, and active `USES_MODULE` `resolved_relationships` lookups. |

## Invariants

- **Active-generation join:** every read joins `ingestion_scopes`
  (`s.active_generation_id = d.generation_id`) and `scope_generations`
  (`sg.status = 'active'`) so superseded or pending generations never leak.
- **Generation and scope cleanup contract:** both `terraform_provider_declarations`
  and `terraform_module_declarations` declare `ON DELETE CASCADE` foreign keys to
  `ingestion_scopes(scope_id)` (for scope retirement) and carry dedicated
  generation-leading indexes (`terraform_provider_declarations_generation_idx` and
  `terraform_module_declarations_generation_idx`). `Writer.ReplaceScopeGeneration`
  requires an existing `ingestion_scopes` row and records rows against the target
  `generation_id`, and `PruneSupersededGenerations` explicitly deletes superseded
  catalog rows via those generation indexes without sequential scans.
- **Strict scoped-grant enforcement:** when `Scoped` is true and both
  `AllowedRepoIDs` and `AllowedScopeIDs` are empty, `Reader` returns an empty
  result without querying PostgreSQL. Otherwise rows are restricted to
  granted `repo_id` or `scope_id` values before `LIMIT` and aggregation.
- **Null-safe version comparisons:** `version_below` / `major_below` only match
  rows with `spec_kind IN ('exact', 'partial')` and non-null version components
  sufficient for the bound; `range`, `unresolved`, and under-specified `partial`
  rows are excluded and counted by `CountExcludedProviders` /
  `CountExcludedModules`.
- **Unresolved-interpolation write/read exclusion:** `Writer.ReplaceScopeGeneration`
  replaces the `(scope_id, generation_id)` slice atomically and skips any
  module row carrying raw `${` or `{{` interpolation tokens in `source`,
  `normalized_source`, or `raw_version`. Every module read (`ListModules`
  ungrouped and grouped, `CountExcludedModules`, `ListModuleConsumerCounts`)
  excludes `d.normalized_source NOT LIKE '%${%' AND d.source NOT LIKE '%${%'
  AND d.raw_version NOT LIKE '%${%'`.
- **Query telemetry labels:** every query stamps `db.WithQuerySummary` onto the
  context (`terraform_catalog.*`).

## Verification

```bash
GOTOOLCHAIN=go1.26.12 go -C go test -race -count=1 ./internal/storage/postgres/terraform/catalog/...
```

# reducer/terraform/catalog

Implements `DomainTerraformCatalogProjection` (`terraform_catalog_projection`,
`WorkerLaneCorrelation`).

## Ownership

- `normalize.go`: semver constraint classification (`exact`, `partial`,
  `range`, `unresolved` with NULL version columns for ranges and unresolved
  expressions), canonical Terraform provider source normalization, and module
  source classification (`registry`, `git`, `local`) and normalization.
- `extract.go`: deterministic extraction and primary-key deduplication from
  active `file` facts (`parsed_file_data`) and active
  `terraform_state_provider_binding` facts.
- `handler.go`: `Handler` and `Definition()` wiring `load.FactLoader`,
  `Store` (`storage/postgres/terraform/catalog.Writer`), optional `tfstatebackend.Resolver`,
  telemetry counter `eshu_dp_terraform_catalog_declarations_projected_total`,
  and structured completion logs.

## Invariants

- Unparseable expressions, blank versions, git branch refs, and ranges keep
  `version_major`, `version_minor`, and `version_patch` nil so `version_below`
  and `major_below` never misclassify them.
- `applied_state` bindings are deduplicated per `(provider_source,
  provider_name, provider_alias)` per state snapshot scope so high-resource
  states remain bounded; owning `repo_id` resolves via `tfstatebackend.Resolver`
  with empty-string scope-level fallback on `ErrNoConfigRepoOwnsBackend` or
  `ErrAmbiguousBackendOwner` while transient DB errors bubble up for retry.
- Every execution writes atomically via `Store.ReplaceScopeGeneration`, making
  retries and retractions idempotent.
- Malformed `terraform_state_provider_binding` facts (missing required
  `resource_address` / `provider_address` or unsupported schema major) return a
  wrapped `*factdecode.FactDecodeError` (`input_invalid`, non-retryable) before
  any store write so the reducer queue dead-letters the intent rather than
  silently dropping applied providers.
- `extractModules` skips fixture directories (`examples/`, `example/`,
  `testdata/`, `fixtures/`, `__fixtures__/`); `ClassifyModuleSource` strips
  URL userinfo (`user:token@`) from scheme-bearing git URLs before checking
  placeholders (and `sanitizeModuleSource` strips userinfo from persisted
  `source` so credentials are never stored), rejects unresolved
  template/interpolation expressions in module source paths, hosts, or subdirs
  as well as include-dependent Terragrunt helpers
  (`${get_parent_terragrunt_dir()}`, `${path_relative_to_include()}`), clears
  interpolated `?ref=` / `?version=` query pins (and `version` fields) to
  unresolved empty strings while preserving clean query parameters (such as
  `depth=1`), normalizes calling-file helpers (`${path.module}`,
  `${get_terragrunt_dir()}`) to `./...` / `.`, and normalizes repo-root helpers
  (`${get_repo_root()}`, `${path.root}`) to repo-root form (for example
  `modules/vpc`) so persisted rows never retain raw `${...}` tokens or
  fabricated calling-file paths.

## Verification

```bash
GOTOOLCHAIN=go1.26.12 go -C go test -race -count=1 ./internal/reducer/terraform/catalog/...
```

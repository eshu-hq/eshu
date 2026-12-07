# Terraform catalog projection projector intents

## Purpose

This package recognizes Terraform provider and module declarations in parsed
`file` facts (`terraform_lock_providers`, `terraform_providers`,
`terraform_blocks`, `terraform_modules`) as well as
`terraform_state_provider_binding` facts for one scope generation, and emits a
`DomainTerraformCatalogProjection` reducer intent (`#12225`).

## Ownership boundary

This package owns only the trigger selection and `ReducerIntent` value. Root
`internal/projector/runtime` owns lookup construction, call order, queue writes,
and telemetry. `go/internal/reducer/terraform/catalog` owns extraction, semver
normalization, and transactional PostgreSQL replacement.

## Exported surface

- `BuildTerraformCatalogProjectionReducerIntent` builds the
  `terraform_catalog_projection` intent anchored to the earliest qualifying
  `file` or `terraform_state_provider_binding` fact for the scope generation.

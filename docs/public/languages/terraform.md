# Terraform Parser

This page tracks the checked-in Go parser contract in the current repository state.
Canonical implementation: `go/internal/parser/registry.go` plus the entrypoint and tests listed below.

## Parser Contract
- Language: `terraform`
- Family: `iac`
- Parser: `DefaultEngine (hcl)`
- Entrypoint: `go/internal/parser/hcl_language.go`
- Fixture repo: `tests/fixtures/ecosystems/terraform_comprehensive/`
- Unit test suite: `go/internal/parser/engine_infra_test.go`
- Integration validation: compose-backed fixture verification (see [Local Testing Runbook](../reference/local-testing.md))

## Capability Checklist
| Capability | ID | Status | Extracted Bucket/Key | Required Fields | Graph Surface | Unit Coverage | Integration Coverage | Rationale |
|-----------|----|--------|------------------------|-----------------|---------------|---------------|----------------------|-----------|
| Resource blocks | `resource-blocks` | supported | `terraform_resources` | `name, line_number, resource_type, resource_name` | `node:TerraformResource` | `go/internal/parser/hcl/hcl_terraform_test.go::TestDefaultEngineParsePathHCLTerraformResourceMultiplicityMetadata` | Compose-backed fixture verification | Resource rows now preserve raw `count` and `for_each` expressions when present, alongside the block identity fields. |
| Variable blocks | `variable-blocks` | supported | `terraform_variables` | `name, line_number` | `node:TerraformVariable` | `go/internal/parser/engine_infra_test.go::TestDefaultEngineParsePathHCLTerraform` | Compose-backed fixture verification | - |
| Output blocks | `output-blocks` | supported | `terraform_outputs` | `name, line_number` | `node:TerraformOutput` | `go/internal/parser/engine_infra_test.go::TestDefaultEngineParsePathHCLTerraform` | Compose-backed fixture verification | - |
| Module blocks | `module-blocks` | supported | `terraform_modules` | `name, line_number` | `node:TerraformModule` | `go/internal/parser/engine_infra_test.go::TestDefaultEngineParsePathHCLTerraform` | Compose-backed fixture verification | - |
| Data source blocks | `data-source-blocks` | supported | `terraform_data_sources` | `name, line_number` | `node:TerraformDataSource` | `go/internal/parser/engine_infra_test.go::TestDefaultEngineParsePathHCLTerraform` | Compose-backed fixture verification | - |
| `terraform {}` block metadata | `terraform-block-metadata` | supported | `terraform_blocks` | `name, line_number, required_providers` | `node:TerraformBlock` | `go/internal/parser/hcl/hcl_terraform_test.go::TestDefaultEngineParsePathHCLTerraformBlockMetadata` | Compose-backed fixture verification | The native HCL parser materializes a standalone `terraform {}` block row per block (`parseTerraformBlockRow`) carrying `required_providers`, `required_provider_sources`, `required_provider_count`, and per-block `required_provider_versions` (`map[string]string`) when version constraints are declared. |
| Provider blocks | `provider-blocks` | supported | `terraform_providers` | `name, line_number` | `node:TerraformProvider` | `go/internal/parser/engine_infra_test.go::TestDefaultEngineParsePathHCLTerraform` | Compose-backed fixture verification | - |
| Locals blocks | `locals-blocks` | supported | `terraform_locals` | `name, line_number, value` | `node:TerraformLocal` | `go/internal/parser/engine_infra_test.go::TestDefaultEngineParsePathHCLTerraform` | Compose-backed fixture verification | - |
| Cognito `lambda_config` references | `cognito-lambda-config-references` | supported | `terraform_resources` (`attribute_references`) | `name, line_number, resource_type, attribute_references` | parse evidence on `node:TerraformResource` rows | `go/internal/parser/hcl/terraform_resource_references_test.go` | Compose-backed fixture verification | Parse and evidence scope only: static traversals inside the first `lambda_config` block of an `aws_cognito_user_pool` resource are captured as dot-path keys (for example `lambda_config.user_migration`). No reference resolution or graph edge is claimed at parse time. |

## Current Truth
- The current Go runtime ships the documented Terraform parser surface, including first-class `terraform {}` block entities and provider-schema-backed relationship extraction.
- The first-class `terraform_blocks` surface (`parseTerraformBlockRow` in `go/internal/parser/hcl/parser.go`) persists a standalone `terraform {}` entity per block and captures per-block `required_provider_versions` (`map[string]string`, omitted when no provider in that block declares a `version`) alongside `required_providers`, `required_provider_sources`, and `required_provider_count`. Multiple `terraform {}` blocks in one file keep their own `required_providers` metadata instead of duplicating across blocks.
- Packer HCL2 files (`*.pkr.hcl` and `*.pkrvars.hcl`) dispatch to `go/internal/parser/packer` before Terraform block extraction runs, so Packer variables and locals never fall through into `terraform_variables` or `terraform_locals`. Packer extracts base AMI metadata, Ansible and shell provisioners, baked runtime declarations (`iac_runtime_evidence`), package dependencies, and metadata-only Vault/SSM/SecretsManager/env `secret_reference` rows with `source_cache_withheld: true`.
- The packaged Terraform provider schemas remain in core (`go/internal/terraformschema`)
  because the Go runtime uses them for schema-driven relationship extraction, while
  static resource category and service classification resolves via the shared pure-Go
  `github.com/eshu-hq/eshu-sdk/parsercontract/terraform/resource` package.
- An `aws_cognito_user_pool` resource's `lambda_config` block contributes an
  `attribute_references` map on its `terraform_resources` row
  (`go/internal/parser/hcl/terraform_resource_references.go`). Each key is a
  dot path such as `lambda_config.user_migration`, and each value is the
  static reference text (for example `module.user_migration_lambda.arn` or
  `aws_lambda_function.fn.arn`, with literal index keys allowed). Only pure
  traversals are captured. Function calls, conditionals, and interpolated
  templates are skipped, repeated `lambda_config` blocks keep the first
  block, and labeled nested blocks are ignored. The map sits beside the
  drift walk, so the same paths stay in `unknown_attributes`. This is parse
  evidence for later correlation, not a resolved reference and not a query
  result.
- Terraform entities are not returned as source-code dead-code candidates.
  The code dead-code analysis reports HCL as `non_code_iac_evidence`; Terraform
  liveness belongs to infrastructure evidence, relationship evidence, state or
  plan comparison, and repository-context surfaces.
- A `backend` block's `path` attribute is captured under `row["state_path"]`
  (`go/internal/parser/hcl/terraform_backend.go`) — a dedicated key, separate
  from `row["path"]`, which already carries the source `.tf` file's own path
  for every backend row. A bare `backend "local" {}` block with no `path`
  attribute at all is parsed the same way as one with an explicit `path`;
  Terraform's own default (`"terraform.tfstate"`, relative to the backend
  block's directory, not the process's working directory — see
  https://developer.hashicorp.com/terraform/language/backend/local) is applied
  downstream by the config-vs-state drift ownership resolver, not by the
  parser itself. A `path` that is present but a dynamic expression (a
  `var.*`/`local.*` reference, interpolation, or function call) that does not
  resolve to an exact literal is reported as a warning rather than defaulted
  or guessed.
- A `data "terraform_remote_state"` block (`go/internal/parser/hcl/terraform_backend.go`)
  captures literal-only `backend` and a curated non-secret `remote_state_config`
  locator subset (`bucket`, `container_name`, `dynamodb_table`, `key`, `path`,
  `prefix`, `region`, `storage_account_name`, `workspace_key_prefix`) on its
  `terraform_data_sources` row so cross-stack remote-state resolution can match
  target `:TerraformBackend` nodes when state attributes are redacted.
  `remote_state_config` holds literal values only. A sibling
  `remote_state_locator` map holds the same allowlisted keys whether literal
  or interpolated (raw expression text), each with an `<attr>_is_literal`
  flag, so an interpolated bucket such as `"${var.aws_profile}-terraform-state"`
  is distinguishable from an absent one. Sensitive and non-allowlisted keys
  (`role_arn`, `access_key`, `secret_key`, `token`, `profile`, and others) are
  never captured in either map.
- A remote-state read resolves to its owning repository by exact literal
  `(backend, bucket, key)` first. When either side's bucket is not a literal,
  it falls back to the one repository, other than the reader's own, whose S3
  backend declares the same literal `key`. Two or more such repositories fail
  closed as ambiguous, and two literal buckets that disagree never match. The
  owner side comes from the active canonical backend rows, so a bucket set
  from a variable default or local counts as literal. The deferred
  relationship backfill records a match as a `READS_CONFIG_FROM` edge
  (`evidence_type: terraform_remote_state`, `source_tool: terraform`) under
  the reader repository's active generation. It runs after each repository
  activates, so the edge appears whichever repository is ingested first. The
  tfstate cross-stack lookup applies the same rule to redacted state reads and
  marks those edges `resolution_mode: unique_key_fallback`.

## Dead-code Support

Terraform/HCL dead-code support is `non_code_iac_evidence`. The parser
extracts Terraform blocks, resources, modules, providers, backends, imports,
moved blocks, removed blocks, checks, and lockfile providers for graph and
query evidence, but the code dead-code endpoint does not treat those entities
as cleanup candidates.

Exact cleanup-safe Terraform liveness remains blocked by Terraform plan/state
availability, module reference graph resolution, workspace and variable
selection, dynamic block expansion, and Terragrunt runtime include resolution.

## Framework And Library Support

Supported today:

- Terraform is infrastructure evidence, not application-framework reachability.
- Resources, modules, variables, outputs, providers, data sources, `terraform {}`
  blocks, backends, imports, moved/removed blocks, checks, lockfile providers,
  and provider-schema-backed relationships are modeled.

Not claimed today:

- Terraform plan/state liveness, module reference graph resolution, workspace
  and variable selection, dynamic block expansion, and application framework
  behavior behind managed resources are not modeled as source-code reachability.

## Known Limitations
- `count` and `for_each` meta-arguments are captured on resource rows, but are not expanded to model multiple resource instances
- `dynamic` blocks within resources are not traversed for nested attribute extraction
- Cross-file variable references (`var.name`, `module.name.output`) are not resolved at parse time. Terraform-state backend discovery later recovers only the exact same-module `var.*` / `local.*` literal subset needed to build safe state candidates.
- Terragrunt's own `remote_state { backend = "local" }` block is not covered
  by the local-backend default-path resolution described above. Terragrunt
  renders that block into a generated `backend "local" { ... }` inside its
  per-unit `.terragrunt-cache` working directory rather than the
  `terragrunt.hcl` file's own directory, and Eshu's static parser never runs
  Terragrunt, so it has no way to observe that generated working directory.
  Applying the same default here would mean guessing a path Eshu cannot see,
  so it is left unresolved rather than guessed
  (`go/internal/tfstate/terragrunt_candidate.go`'s
  `terragruntRemoteStateLocalCandidate` continues to require an explicit,
  literal, absolute `path`).

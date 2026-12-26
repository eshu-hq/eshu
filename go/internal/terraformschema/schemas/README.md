# Packaged Terraform Provider Schemas

Gzipped Terraform provider schemas loaded by `internal/terraformschema` and
the satellite Terraform-state collector at runtime. `terraformschema` classifies
resources and infers identity keys; the Terraform-state collector uses the
same bundle to trust schema-backed resource and data-source attributes. Files
are committed to git so the runtime is self-contained.

## Naming

`<provider>-<version>.json.gz` — for example `aws-5.100.0.json.gz`,
`google-6.50.0.json.gz`. Exactly one version per provider lives here; the
packaging step removes older versions when it rewrites a file.

## How it is loaded

`terraformschema.DefaultSchemaDir()` resolves to this directory by default
(or honors `ESHU_TERRAFORM_SCHEMA_DIR`). `LoadProviderSchema` accepts both
`.json` and `.json.gz`; the runtime always uses the gzipped form.

## Refresh cadence and lock-file discipline

- **Automated cadence:** `.github/workflows/refresh-terraform-schemas.yml` runs
  quarterly (1st of January, April, July, and October at 07:00 UTC) and opens
  or updates a reviewable PR on `automation/terraform-schema-refresh` whenever
  packaged schema files change. Operators can also trigger an on-demand refresh
  for one or all providers via `workflow_dispatch` (optional `provider` input).
- **`.terraform.lock.hcl` discipline:** lock files under
  `terraform_providers/<provider>/.terraform.lock.hcl` are gitignored and
  resolved transiently by `terraform init` during refresh. The resolved
  provider version is extracted by `scripts/package_terraform_schemas.sh` and
  baked directly into the committed `<provider>-<version>.json.gz` filename, so
  version provenance is tracked in git without committing ephemeral lock files.

## How it is regenerated

1. `scripts/generate_terraform_provider_schema.sh [provider]` runs
   `terraform providers schema -json` against `terraform_providers/<provider>/`
   and writes raw JSON to top-level `schemas/` (gitignored).
2. `scripts/package_terraform_schemas.sh [provider]` reads the resolved
   version from the transient `.terraform.lock.hcl`, gzips the raw JSON, and
   writes `<provider>-<version>.json.gz` here, removing prior versions.

After regenerating, run
`cd go && go test ./internal/terraformschema ./internal/relationships -count=1`.

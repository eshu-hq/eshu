# Terraform Provider Support

Eshu uses packaged Terraform provider schemas to extract infrastructure
relationship evidence without hand-writing an extractor for every resource type.

## Runtime Contract

Schema assets live under `go/internal/terraformschema/schemas/*.json.gz`.
Runtime ownership is split across:

- `go/internal/terraformschema` for schema loading and identity-key inference
  (`schema.go`)
- `github.com/eshu-hq/eshu-sdk/parsercontract/terraform/resource` for static
  resource service and category classification
- `go/internal/relationships` for schema-driven relationship extraction
- `go/internal/parser/hcl` for writing `provider`, `resource_service`, and
  `resource_category` onto Terraform resource rows

Schemas are runtime inputs: they register extractors, infer resource identity
keys, classify service families, and emit relationship evidence through the
normal reducer-owned flow.

## Current Packaged Set

The checked-in bundle contains 21 providers and 6,236 resource types (one
committed schema version per provider). Providers with zero resource types stay
valid Terraform providers without adding schema-driven relationship evidence.

| Provider | Version | Resource types |
| --- | --- | --- |
| AWS | 5.100.0 | 1,526 |
| AzureRM | 4.66.0 | 1,124 |
| Google | 6.50.0 | 1,096 |
| Alibaba Cloud | 1.273.0 | 1,125 |
| Oracle Cloud | 6.37.0 | 813 |
| Cloudflare | 5.18.0 | 215 |
| Kubernetes | 2.38.0 | 82 |
| Helm | 2.17.0 | 1 |
| GitHub | 6.11.1 | 85 |
| Grafana | 3.25.9 | 75 |
| PagerDuty | 3.32.1 | 51 |
| RabbitMQ | 1.10.1 | 11 |
| MySQL | 3.0.91 | 10 |
| Random | 3.8.1 | 10 |
| TLS | 4.2.1 | 4 |
| Time | 0.13.1 | 4 |
| Local | 2.7.0 | 2 |
| Archive | 2.7.1 | 1 |
| Null | 3.2.4 | 1 |
| HTTP | 3.5.0 | 0 |
| External | 2.3.5 | 0 |

## Extraction And Service Categories

For each Terraform resource, Eshu infers:

- **Resource identity** from known fields (`name`, `function_name`, `bucket`,
  `cluster_name`, `queue_name`, `topic_name`) and sorted `*_name` or
  `*_identifier` fallbacks (`InferIdentityKeys`). Resources without a safe
  name-like attribute are skipped by the schema-driven extractor. Data sources
  are not registered as relationship evidence.
- **Service category** from
  `github.com/eshu-hq/eshu-sdk/parsercontract/terraform/resource` using
  broad labels (`compute`, `storage`, `data`, `networking`, `messaging`,
  `security`, `cicd`, `monitoring`, `governance`, `infrastructure`).
- **Repository candidates** when an identity matches indexed repo aliases.

### Category Matching Rules

1. Exact overrides in `resourceClassifications` run before prefix stripping
   (for example `pagerduty_service` classifies as PagerDuty `monitoring` rather
   than generic `service` networking).
2. Otherwise strip the provider prefix (`aws_cloudwatch_event_rule` →
   `cloudwatch_event_rule`) and try the longest matching prefix in
   `serviceCategories` (`cloudwatch_event_rule` → `messaging`, while other
   `aws_cloudwatch_*` map to `monitoring`).
3. If no prefix matches, fall back to the first service token and category
   `infrastructure`.

When editing `parsercontract/terraform/resource`, prefer existing broad
category labels across providers, choose the longest stable service prefix that
avoids collisions, add collision tests, and avoid renaming existing category
strings without a migration plan.

## Adding A Provider

Use this flow when a provider is not yet packaged under
`go/internal/terraformschema/schemas/`:

1. Add `terraform_providers/<provider>/versions.tf`:

   ```hcl title="terraform_providers/datadog/versions.tf"
   terraform {
     required_providers {
       datadog = {
         source  = "datadog/datadog"
         version = "~> 3.0"
       }
     }
   }

   provider "datadog" {}
   ```

   Keep the provider block empty when the provider exposes its schema without
   credentials; if credentials are required just to read the schema, stop and
   decide whether it belongs in the committed set.
2. Generate `schemas/<provider>.json` and package
   `go/internal/terraformschema/schemas/<provider>-<version>.json.gz`:

   ```bash
   ./scripts/generate_terraform_provider_schema.sh datadog
   ./scripts/package_terraform_schemas.sh datadog
   ```

   The generator runs `terraform init` and `terraform providers schema -json`.
   The packager reads the resolved version from `.terraform.lock.hcl`, gzips
   the schema, writes the runtime asset, and removes older packaged schemas for
   that provider.
3. Update `github.com/eshu-hq/eshu-sdk/parsercontract/terraform/resource` only
   when the default `infrastructure` category is too generic (or add an exact
   `resourceClassifications` entry if a suffix collides).
4. Run schema and relationship tests, then update the packaged set table above.

## Updating Provider Versions

Provider updates are data changes that can affect runtime extraction:

1. Edit `terraform_providers/<provider>/versions.tf`.
2. Regenerate and package:

   ```bash
   ./scripts/generate_terraform_provider_schema.sh aws
   ./scripts/package_terraform_schemas.sh aws
   ```

3. Review the diff against this checklist:

| Change | Why it matters |
| --- | --- |
| Added resource types | New schema-driven evidence can appear after reindexing. |
| Removed resource types | Existing Terraform files may stop producing evidence for those types. |
| Renamed resource types | Old indexed evidence remains until affected repositories are reindexed. |
| Attribute shape changes | `InferIdentityKeys` only uses known string attributes and sorted `*_name`/`*_identifier` fallbacks. |
| Category drift | New services default to `infrastructure` until `parsercontract/terraform/resource` is updated. |

4. Run verification tests and update the packaged set table above. Rollback is
   a normal git revert unless the runtime loader contract changed.

### Refresh Cadence And Lockfile Discipline

- **Refresh procedure:** run `scripts/generate_terraform_provider_schema.sh` and
  `scripts/package_terraform_schemas.sh` whenever bundled provider majors or
  minors advance, then verify with the Go test commands below.
- **`.terraform.lock.hcl` discipline:** `terraform_providers/.gitignore` ignores
  `**/.terraform.lock.hcl` as a transient `terraform init` artifact resolved
  during refresh. Do not commit `.terraform.lock.hcl`; the resolved provider
  version is recorded in the committed filename
  `go/internal/terraformschema/schemas/<provider>-<version>.json.gz`.

## Verification

```bash
cd go
go test ./internal/terraformschema ./internal/relationships -count=1
```

If parser resource classification changed, also run:

```bash
cd go
go test ./internal/parser ./internal/parser/hcl -run 'HCL|Terraform' -count=1
```

If identity-key behavior changes, add or update identity tests before changing
`identityKeyPatterns` in `schema.go`.

## Related Docs

- [Relationship Mapping](../reference/relationship-mapping.md)
- [Supported Versions And Boundaries](../reference/supported-versions-and-boundaries.md)

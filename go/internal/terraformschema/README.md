# Terraformschema

## Purpose

`terraformschema` loads packaged Terraform provider schemas and classifies
resource types into ESHU-facing service and category labels. It is the
schema data layer that `internal/relationships` uses to bootstrap schema-driven
Terraform extractors, and the source of identity-key inference for stable
resource name matching.

This package owns provider schema parsing, identity-key inference, and the
curated service-to-category table. It never touches the graph, queue, or
reducer directly.

## Where this fits in the pipeline

```mermaid
flowchart LR
  A["schemas/*.json.gz\npackaged provider schemas"] --> B["LoadProviderSchema\n(schema.go)"]
  B --> C["ProviderSchemaInfo\nResourceTypes map"]
  C --> D["InferIdentityKeys\nper resource type"]
  C --> E["ClassifyResourceService\nClassifyResourceCategory"]
  D & E --> F["schema extractor bootstrap\nrelationships package"]
  F --> G["schema-driven\nEvidenceFact emission"]
```

## Internal flow

```mermaid
flowchart TB
  A["LoadProviderSchema /\nLoadProviderSchemaFromFS"] --> B{"file exists?"}
  B -- no --> C["return nil, nil"]
  B -- yes: .gz suffix --> D["gzip.NewReader\njson.NewDecoder"]
  B -- yes: plain --> E["json.NewDecoder"]
  D & E --> ERR{"decode ok?"}
  ERR -- no --> FAIL["return nil, wrapped err"]
  ERR -- yes --> F["schemaDocument\nProviderSchemas map"]
  F --> G["iterate providerKeys\n(sorted)"]
  G --> H["merge metadata\nnested block attributes"]
  H --> I["ProviderSchemaInfo\nResourceTypes\nProviderResourceTypes"]
  I --> J["InferIdentityKeys\nidentityKeyPatterns → fallback"]
  I --> K["ClassifyResourceService\nstrip prefix → longest match\nin serviceCategories"]
  K --> L["ClassifyResourceCategory\nservice → category"]
```

## Lifecycle / workflow

`LoadProviderSchema` and `LoadProviderSchemaFromFS` read a single provider
schema from disk or an `fs.FS` (such as `EmbeddedSchemasFS()`). If the path
ends in `.gz` the loader wraps the stream in `gzip.NewReader` before decoding;
otherwise it decodes plain JSON. Missing files or documents with no provider
schemas return `(nil, nil)` — unreadable, corrupt gzip, or malformed JSON
schemas return a wrapped error so callers can surface or log corruption rather
than silently dropping schemas.

After decoding, the loader iterates sorted `providerKeys` to produce
deterministic output. For each provider it copies the resource attribute map
and merges any nested block listed in `nestedIdentityBlocks` (currently only
`metadata`) so that Kubernetes-style `metadata.name` lookups resolve at the
top level. The result is a `ProviderSchemaInfo` containing the flat
`ResourceTypes` map and the per-provider `ProviderResourceTypes` map.

`InferIdentityKeys` walks `identityKeyPatterns` in priority order (`name`,
`function_name`, `bucket`, etc.) looking for a string-typed attribute. If none
matches, it falls back to any attribute ending in `_name` or `_identifier`,
sorted for stable output. The returned keys are used by the relationships
package to extract candidate names from Terraform resource blocks.

`ClassifyResourceService` first checks exact resource classifications for
provider-specific resources whose suffix would collide with generic families
(for example `pagerduty_service`). Without an exact override, it strips the
provider prefix from a resource type (e.g. `aws_rds_cluster` → `rds_cluster`)
then performs a longest-prefix match in the `serviceCategories` table in
`categories.go`. `ClassifyResourceCategory` follows the same exact-override
then service-category lookup path to return the broad category string
(`compute`, `storage`, `data`, `networking`, `messaging`, `security`, `cicd`,
`monitoring`, `governance`).

`DefaultSchemaDir` resolves the packaged `schemas/` directory relative to
`paths.go` using `runtime.Caller`. An explicit `ESHU_TERRAFORM_SCHEMA_DIR`
environment override wins for focused tests and container runs that mount a
schema bundle outside the source tree.

## Exported surface

- `LoadProviderSchema(schemaPath string)` — read and normalize one provider
  schema file from disk; returns `(nil, nil)` when absent or empty and a
  wrapped error on read, decompression, or JSON decode failure (`schema.go`)
- `LoadProviderSchemaFromFS(fsys fs.FS, name string)` — read and normalize one
  provider schema entry from an `fs.FS` (such as `EmbeddedSchemasFS()`);
  returns `(nil, nil)` when absent or empty and a wrapped error on open,
  decompression, or JSON decode failure (`schema.go`)
- `InferIdentityKeys(attributes)` — infer stable resource identity keys from
  a resource's attribute map; returns `[]string` in priority order
  (`schema.go:138`)
- `ClassifyResourceCategory(resourceType string)` — return the broad
  infrastructure category for a resource type (`schema.go:165`)
- `ClassifyResourceService(resourceType string)` — return the provider service
  family for a resource type, using the longest known category prefix
  (`schema.go:181`)
- `DefaultSchemaDir()` — return the canonical packaged schema directory;
  respects ESHU_TERRAFORM_SCHEMA_DIR override (`paths.go:12`)
- `EmbeddedSchemasFS()` — return the same `schemas/*.json.gz` bundle through
  `go:embed` so containerized runtime binaries can populate provider-attribute
  coverage without a source-tree path (`embed.go:28`)
- `AttributeSchema` — holds the raw JSON type field for one resource attribute
  (`schema.go:41`)
- `ProviderSchemaInfo` — normalized loader output: `ProviderKey`,
  `ProviderName`, `ProviderKeys`, `FormatVersion`, `ResourceTypes`,
  `ProviderResourceTypes`; `ResourceCount()` method returns the total
  resource type count (`schema.go:67`)

## Dependencies

Standard library only: `cmp`, `compress/gzip`, `embed`, `encoding/json`,
`errors`, `fmt`, `io`, `io/fs`, `maps`, `os`, `path/filepath`, `runtime`,
`sort`, `strings`. No ESHU-internal packages are imported.

## Telemetry

None. Schema loading is a startup-time operation; callers in
`internal/relationships` own any call-site instrumentation.

## Operational notes

- `LoadProviderSchema` and `LoadProviderSchemaFromFS` return `(nil, nil)` when
  the file does not exist or has no provider schemas, and return a wrapped
  error when the file cannot be read, decompressed, or decoded. Callers must
  handle missing schemas gracefully and surface decode errors explicitly.
- Gzip detection is by `.gz` suffix only. Files without the suffix are decoded
  as plain JSON regardless of their on-disk encoding. Do not rename gzipped
  schema files to remove the suffix.
- `DefaultSchemaDir` uses `runtime.Caller(0)` to locate the file. This works
  in normal builds but may return an empty string if the binary was built
  without debug symbols in some cross-compilation scenarios. Always provide
  an explicit path via ESHU_TERRAFORM_SCHEMA_DIR when running in containers
  that do not embed the source tree.
- Adding a new provider requires generating a fresh schema file with
  `terraform providers schema -json`, gzipping it, and placing it in
  `schemas/`. See `schemas/README.md` and
  `scripts/generate_terraform_provider_schema.sh`.
- `nestedIdentityBlocks` contains only `metadata` today. Adding a new entry
  causes all provider resource types that have that block to have its
  attributes merged into the top-level attribute map. This is a global change;
  verify that no existing identity key inference is disrupted.

## Extension points

- **Add a new provider** → place a `<provider>-<version>.json.gz` in
  `schemas/` and call RegisterSchemaDrivenTerraformExtractors in the
  relationships package. No code changes to this package are needed.
- **Add a new service category mapping** → add entries to `serviceCategories`
  in `categories.go`. Use the longest unambiguous prefix for the resource type
  service part. If a provider-specific resource would collide with a generic
  suffix such as `service`, add an exact entry to `resourceClassifications`
  instead. Run `go test ./internal/terraformschema -count=1`.
- **Add a new identity key pattern** → append to `identityKeyPatterns` in
  `schema.go`. Patterns are tried in order; put higher-confidence patterns
  earlier. Run the identity inference tests to verify no regressions.

## Gotchas / invariants

- `LoadProviderSchema` merges nested block attributes only from blocks listed
  in `nestedIdentityBlocks`. Attributes in other block types (e.g. `timeouts`,
  `tags_all`) are not promoted to the top level.
- `ClassifyResourceService` checks exact classifications before stripping the
  provider prefix. Resource types without an exact match and without an
  underscore return an empty service string, and `ClassifyResourceCategory`
  falls back to `"infrastructure"`.
- `ProviderSchemaInfo.ResourceTypes` is a flat merge across all providers in
  the schema file. When two providers define the same resource type string,
  the last-sorted provider's attributes win. In practice, each schema file
  contains exactly one provider.
- The `identityKeyPatterns` fallback to `*_name` / `*_identifier` suffix
  matching is sorted alphabetically for stable test output, not by semantic
  priority. If multiple fallback attributes exist for a resource type, the
  alphabetically first one wins.

## Related docs

- `docs/public/architecture.md` — ownership table
- `go/internal/terraformschema/schemas/README.md` — schema generation and
  packaging instructions
- `scripts/generate_terraform_provider_schema.sh` — schema generation script
- `scripts/package_terraform_schemas.sh` — gzip packaging script
- `go/internal/relationships/README.md` — consumer of this package

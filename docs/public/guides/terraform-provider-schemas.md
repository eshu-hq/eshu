# Terraform Provider Support

Eshu uses packaged Terraform provider schemas to extract infrastructure
relationship evidence without hand-writing an extractor for every resource type.
The schemas, the packaging tooling, and the resolver all live in the
[`github.com/eshu-hq/eshu-sdk/terraformschema`](https://github.com/eshu-hq/eshu-sdk/tree/main/terraformschema)
module. Eshu core pins a release of that module in `go/go.mod` and keeps no
copy of the schema bundles.

## Runtime Contract

Ownership is split across:

- `github.com/eshu-hq/eshu-sdk/terraformschema` for the embedded bundles, the
  `(provider source, major version, resource type)` resolver, sensitive and
  write-only attribute flags, and identity-key inference
- `github.com/eshu-hq/eshu-sdk/parsercontract/terraform/resource` for static
  resource service and category classification
- `go/internal/relationships/tfconfig` for reading resource blocks and
  same-file `required_providers` from raw Terraform and OpenTofu files
  (`.tf`, `.tofu`, `.tf.json`, `.tofu.json`) with the pure-Go `hcl/v2` parser
- `go/internal/relationships` for schema-driven relationship extraction

A file fact whose parser output carries `parsed_file_data.terraform_resources`
is read from that bucket. A raw content fact is parsed with `hcl/v2`. Both feed
one decision path, so the two facts the collector emits for one file produce
the same evidence. Comments are ignored, CRLF line endings are handled, and an
interpolated value such as `"${var.env}-api"` is never used as a literal
identity.

## Multi-Major Resolution

Each resource is resolved against the provider major its configuration pins:

| Pin found for the resource's provider | Resolution |
| --- | --- |
| An exact locked version (`terraform_lock_providers` on the same fact) | `exact` lookup in that major |
| A `required_providers` constraint that admits one major (`~> 5.0`, `5.100.0`) | `exact` lookup in that major |
| No single-major pin (`>= 5.0`, or no constraint) | `union_fallback` over every bundled major |

An exact lookup never borrows from a sibling major. A type that exists only in
AWS v5 resolves on a v5 pin, is `not_found` on a v6 pin (no evidence), and
resolves through the union when unpinned.

Pins are read from the same file only. A pin declared in a sibling
`versions.tf` or `.terraform.lock.hcl` is not joined across files yet, so most
resources resolve through the union. Evidence details record
`schema_resolution_mode` (`exact` or `union_fallback`),
`schema_provider_source`, and `schema_bundle_versions` (the bundle versions
that answered, comma-separated).

## Packaged Set

`eshu-sdk/terraformschema` v0.1.0 embeds 33 bundles for 29 providers and
10,818 resource types; its `schemas/index.json` is the source of truth for the
exact list. AWS (v5, v6), Cloudflare (v4, v5), Helm (v2, v3), and Kubernetes
(v2, v3) ship more than one major.

## Extraction And Service Categories

For each Terraform resource, Eshu infers:

- **Resource identity** from the resolved schema's identity keys (`name`,
  `function_name`, `bucket`, and other preferred names, then sorted `*_name`
  or `*_identifier` attributes). The value is read from the resource block's
  top level, then from its `metadata` block. A sensitive or write-only
  attribute is never an identity key. When no identity key has a literal
  value, a non-generic resource name is used at a lower confidence; generic
  names such as `main` and `this` produce no evidence.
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

## Adding Or Refreshing A Provider

Provider bundles are added and refreshed in `eshu-sdk`, not in this
repository. Follow the module README there: each major is pinned under
`eshu-sdk/terraformschema/terraform_providers/<namespace>.<type>.v<major>/versions.tf`
and packaged with the
[`eshu-sdk` schema generation and packaging tooling](https://github.com/eshu-hq/eshu-sdk/tree/main/scripts).
The quarterly refresh workflow also runs there. Eshu picks up a new bundle set
when the `github.com/eshu-hq/eshu-sdk/terraformschema` pin in `go/go.mod` is
bumped.

## Operator Override

`ESHU_TERRAFORM_SCHEMA_DIR` replaces the embedded bundles with a directory on
disk: either a bundle set with its `index.json`, or legacy
`<provider>-<version>.json[.gz]` files whose major comes from the file name.

The override fails closed. A missing or corrupt directory logs one `ERROR`
(`terraform provider schema registry failed to load`) and disables
schema-driven Terraform evidence. It does not fall back to the embedded
bundles, because answers from a different schema set than the operator chose
would be wrong without saying so.

## Verification

```bash
cd go
go test ./internal/relationships/... -count=1
```

## Related Docs

- [Relationship Mapping](../reference/relationship-mapping.md)
- [Supported Versions And Boundaries](../reference/supported-versions-and-boundaries.md)

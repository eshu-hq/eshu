# tfconfig

Reads the identity-relevant view of Terraform and OpenTofu configuration
(resource blocks, literal identity attributes, and same-file provider pins) so
`go/internal/relationships` can resolve each resource against the right
provider schema major (issue #13418).

## Pipeline position

```mermaid
flowchart LR
    C[content fact: raw .tf / .tofu / .tf.json / .tofu.json] -->|Parse| F[File]
    P[file fact: parsed_file_data terraform_resources] -->|FromParsedFileData| F
    F -->|PinFor| R[terraformschema Registry.Resolve]
    R --> E[relationships schema-driven evidence]
```

For lock-free inputs, both paths produce equal `File` values for the same
source so the two facts the collector emits for one file reach one decision
path in `relationships`. Lock-file provider rows (`terraform_lock_providers`)
ride structured `file` facts only, so a lock-pinned `file` fact resolves
`exact` while the raw `content` fact falls back to inline constraints or
`union_fallback`.

## Exported surface

- `IsConfigPath(path)` (`parse.go`) — true for `.tf`, `.tofu`, `.tf.json`, and
  `.tofu.json`, case-insensitive. Variable files, Terragrunt files, and lock
  files are not configuration files here.
- `Parse(path, src)` (`parse.go`) — native HCL or HCL JSON (by the `.json`
  suffix) through `github.com/hashicorp/hcl/v2`. A syntax error returns a
  wrapped `hcl.Diagnostics` error and an empty `File`.
- `FromParsedFileData(parsed)` (`parsed.go`) — decodes `terraform_resources`,
  `terraform_blocks` (`required_provider_sources` CSV and
  `required_provider_versions`), and `terraform_lock_providers`; `ok` is false
  when `terraform_resources` is absent. Malformed rows are skipped.
- `File`, `Resource`, `ProviderRequirement` (`file.go`) — the shared view.
  `Resource.Literals` keeps top-level and `metadata.<name>` literal strings only.
- `File.PinFor(res)`, `Pin`, `MajorFrom` (`file.go`) — provider source and
  major: exact locked version, then a single-major constraint
  (`terraformschema.ParseMajorVersion`), else `0` for a union lookup.

## Dependencies

- `github.com/hashicorp/hcl/v2` and `github.com/zclconf/go-cty` — pure-Go
  parsing; no CGO.
- `github.com/eshu-hq/eshu-sdk/terraformschema` — `ParseMajorVersion` and
  `NormalizeProviderSource` for pin precedence and lock-source matching.

## Telemetry

None. The package is pure; `relationships` logs parse failures and tallies
them in `DiscoveryStats.TerraformSchema.ParseErrors`.

## Gotchas / invariants

- A value is literal only when it has no variable reference, evaluates without
  an evaluation context, is known, non-null, and a `cty.String`. Interpolated
  strings such as `"${var.env}-api"` and function calls are dynamic.
- Comments (`#`, `//`, `/* */`, and JSON `"//"` keys) never contribute values.
- Nested blocks other than `metadata` are not read for identity, matching the
  parser's identity paths; the meta-arguments `count`, `for_each`,
  `provider`, and `depends_on` are skipped on both inputs.
- Pins come from the same file only. A sibling `versions.tf` or
  `.terraform.lock.hcl` is not joined, so such resources resolve as a union.
- Every `Parse` call builds its own parser state; nothing is cached.

## Related docs

- `go/internal/relationships/README.md` — schema-driven Terraform evidence
- `docs/public/guides/terraform-provider-schemas.md` — operator contract

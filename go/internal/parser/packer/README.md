# Packer Extractor

## Purpose

`internal/parser/packer` extracts AMI builder metadata, Ansible and shell
provisioner evidence, baked runtime binary versions, package dependency rows,
and metadata-only Vault/SSM/SecretsManager/env secret references from Packer
HCL2 (`.pkr.hcl`, `.pkrvars.hcl`) and legacy Packer JSON (`.pkr.json` and
Packer builder templates).

## Ownership boundary

This package owns Packer HCL2 AST extraction and legacy Packer JSON extraction.
The sibling `internal/parser/hcl` and `internal/parser/json` packages own file
decoding and dispatch into this package before Terraform or generic JSON
handling runs.

## Exported surface

- `Result` — extracted variables, private digest-bound runtime evidence, and safe `packer_metadata` summary.
- `IsHCLPath` — reports whether a path is a Packer HCL2 file (`.pkr.hcl` or `.pkrvars.hcl`).
- `IsRuntimeJSONPath` — reports whether a path is a Packer JSON template path eligible for IaC runtime evidence.
- `IsJSONDocument` — reports whether a decoded JSON object is a Packer template.
- `ParseHCL` — extracts Packer metadata, runtime versions, dependencies, and secret references from a parsed HCL2 body.
- `ParseJSON` — extracts Packer metadata, runtime versions, dependencies, and secret references from a decoded JSON object.

See `doc.go` for the full godoc contract.

## Dependencies

- `go/internal/parser/shared` — digest-bound `RuntimeEvidence` and `SafeVersionSpec` guards.
- `github.com/hashicorp/hcl/v2/hclsyntax` and `github.com/zclconf/go-cty/cty` — HCL2 AST inspection.

## Telemetry

None. Parse timing and skip signals remain owned by the parent parser engine
and Git collector.

## Gotchas / invariants

- `.pkr.hcl` and `.pkrvars.hcl` must dispatch before `parseTerraformBlocks` so
  Packer `variable` and `locals` blocks never emit `terraform_variables` or
  `terraform_locals` rows carrying literal default secrets.
- Literal defaults for non-allowlisted or `sensitive = true` variables are
  never emitted into `variables`, `packer_metadata`, or `iac_runtime_evidence`.
- All emitted rows set `source_cache_withheld: true` so raw template lines are
  never copied into `content_entities.source_cache`.

## Related docs

- `go/internal/parser/hcl/README.md`
- `go/internal/parser/json/README.md`
- `docs/public/languages/support-maturity.md`

# Ansible YAML Extractor

## Purpose

`internal/parser/yaml/ansible` extracts runtime binary declarations, OS and
archive dependency rows, and metadata-only secret references from Ansible YAML
files (playbooks, role tasks, role defaults and vars, `group_vars`, `host_vars`,
YAML inventories, and `$ANSIBLE_VAULT` encrypted files).

## Ownership boundary

This package owns Ansible YAML classification, Jinja-preserving YAML node
decoding, task and variable runtime extraction, and Vault/SSM/env secret
reference extraction. The parent `internal/parser/yaml` package owns generic
YAML dispatch, Kubernetes/Helm/CloudFormation/Flux/Kustomize parsing, and
payload bucket assembly.

## Exported surface

- `Result` — extracted variables, private digest-bound runtime evidence, and handled flag.
- `IsVaultFile` — reports whether raw bytes start with an `$ANSIBLE_VAULT;` header.
- `IsAnsiblePath` — reports whether a file path matches standard Ansible directory conventions.
- `IsExcludedYAMLPath` — reports whether a file path matches non-Ansible YAML conventions (Helm, Kustomize, Compose, CI, Pubspec, Stack).
- `Extract` — parses one candidate YAML file and returns Ansible variables and runtime evidence when applicable.
- `ExtractVault` — returns the whole-file `$ANSIBLE_VAULT;` metadata-only secret reference result without decoding ciphertext.
- `ExtractFromNodes` — classifies and extracts Ansible artifacts from already-decoded `*yaml.Node` roots without re-decoding YAML.
- `ExtractFromJinjaSource` — retries YAML decoding with Jinja-preserving quoting after standard YAML decoding fails.

See `doc.go` for the full godoc contract.

## Dependencies

- `go/internal/parser/shared` — digest-bound `RuntimeEvidence` and `SafeVersionSpec` guards.
- `gopkg.in/yaml.v3` — line-accurate YAML AST node inspection.

## Telemetry

None. Parse timing and skip signals remain owned by the parent parser engine
and Git collector.

## Gotchas / invariants

- Whole-file `$ANSIBLE_VAULT;` files return immediately with a single
  metadata-only file-level `secret_reference` row and zero ciphertext decoding.
- Inline `!vault |` scalar tags and `lookup(...)`/`query(...)` expressions are
  extracted from raw YAML nodes before generic template sanitization replaces
  Jinja expressions.
- Literal secret variable values are never emitted into `variables` or
  `iac_runtime_evidence`; emitted rows set `source_cache_withheld: true`.
- Kubernetes, Helm, CloudFormation, Kustomize, Flux, Atlantis, GitLab CI,
  Docker Compose, GitHub Actions, Pubspec, and Stack YAML files return
  `Handled: false`.

## Related docs

- `go/internal/parser/yaml/README.md`
- `docs/public/languages/support-maturity.md`

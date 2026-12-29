# env

Container directory for environment classification, environment-variable
registry metadata, and runtime end-of-life (EOL) catalog packages.

This directory is a navigation root, not a Go package.

## Subpackages

| Package | Role |
| --- | --- |
| `eol` | Dependency-free runtime and framework end-of-life (EOL) snapshot catalog |
| `model` | Environment name, path, and namespace-label normalization and classification |
| `registry` | Canonical `ESHU_*` environment-variable registry and doc generator |

## Related docs

- `go/internal/README.md`
- `docs/public/reference/env-registry.md`
- `docs/public/reference/environment-alias-contract.md`

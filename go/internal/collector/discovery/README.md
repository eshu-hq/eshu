# discovery

Container directory for repository discovery, filesystem manifest diffing, and
component index publication/verification packages.

This directory is a navigation root, not a Go package.

## Subpackages

| Package | Role |
| --- | --- |
| `component` | Component index publication metadata and trust/compatibility verification |
| `manifest` | Filesystem repository manifest persistence and incremental diffing |
| `repo` | Stdlib-only workspace repository discovery |

## Related docs

- `go/internal/README.md`
- `docs/public/reference/component-package-manager.md`

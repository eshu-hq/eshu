# crossplanepath

## Purpose

`crossplanepath` provides the single path-exclusion gate used across all five
Crossplane ingestion and correlation stages so test fixtures, example
manifests, and Kustomize patch files never pollute canonical Crossplane nodes,
content entities, redrive sweeps, or `SATISFIED_BY`/`IMPLEMENTS` edges.

## Ownership boundary

Owns `IsExcludedPath` for Crossplane repository-relative paths. It does not
read facts, touch graph or database state, or decide entity-label policies
beyond the path rule itself; callers decide which entity kinds to skip.

## Exported surface

- `IsExcludedPath(relativePath string) bool` — reports whether a
  repository-relative path falls under an excluded directory segment
  (`testdata`, `test`, `tests`, `example`, `examples`, `__fixtures__`) or
  ends with a Kustomize patch suffix (`-patch.yaml`, `-patch.yml`).

See `doc.go` for the full godoc contract.

## Dependencies

Standard library only (`strings`). Zero imports from `go/internal/*` so every
projector, content-shaping, reducer, and Postgres storage caller can share the
same predicate without introducing import cycles.

## Telemetry

None. Callers own any metrics, spans, or structured logs around skipped facts
or entities.

## Gotchas / invariants

- Directory matching is exact per path segment (case-insensitive) and excludes
  the basename: `attestations/xrd.yaml`, `my-tests/xrd.yaml`, and
  `api-node-ab-test-proxy/xrd.yaml` return `false`, while
  `pkg/testdata/xrd.yaml`, `pkg/test/claim.yaml`, `example/xr.yaml`, and
  `Tests/claim.yaml` return `true`.
- An empty or whitespace-only path returns `false`.
- Keep this package free of `go/internal/*` imports.

## Related docs

- `go/internal/reducer/crossplane/README.md`
- `go/internal/projector/crossplane/satisfaction/README.md`
- `go/internal/storage/postgres/crossplane/README.md`

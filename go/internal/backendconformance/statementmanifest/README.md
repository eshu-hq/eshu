# Statement Builder Manifest

## Purpose

Owns the YAML schema (`BuilderManifest`, `StatementBuilderCoverage`,
`StatementBuilder`, `StatementVariant`, `ReadExemption`), manifest loader
(`LoadBuilderManifest`), and canonical callsite normalization
(`CanonicalCallsiteSymbol`, `CanonicalCallsite`, `GoDir`) used by
`go/internal/backendconformance` and `go/cmd/golden-corpus-gate` to join
recorded Cypher statements against the core builder manifest.

## Ownership boundary

Owns manifest loading and callsite normalization for surviving core Cypher
builders. Query-handler AST scanners and hot-Cypher query plan manifests retired
with `go/internal/query` in `#13261`.

## Exported surface

- `BuilderManifest`, `StatementBuilderCoverage`, `StatementBuilder`, `StatementVariant`, `ReadExemption` — manifest data shapes
- `MinExemptionAnchorLength` — minimum anchor length floor for read exemptions
- `LoadBuilderManifest` — reads and normalizes a YAML builder manifest
- `GoDir`, `CanonicalCallsiteSymbol`, `CanonicalCallsite` — callsite path and symbol normalization

See `doc.go` for the full godoc contract.

## Dependencies

- `gopkg.in/yaml.v3` — YAML manifest parsing

## Telemetry

None.

## Gotchas / invariants

- `GoDir()` resolves the `go/` module root relative to this package file (`../../../../` from `statementmanifest/manifest.go`).
- `MinExemptionAnchorLength` must remain equal to `backendconformance`'s `minCoverageAnchorLength`.

## Related docs

- `docs/public/reference/source-layout.md`

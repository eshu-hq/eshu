# API Contract DTOs

## Purpose

Owns the pure HTTP/API wire envelope and metadata DTOs consumed by `cmd/eshu`,
`cmd/golden-corpus-gate`, `internal/cli/*`, `internal/answerquality`,
`internal/answernarration`, `internal/serviceintel`, and
`internal/reportbundle`.

## Ownership boundary

Owns pure wire structs, closed enums (`TruthLevel`, `TruthBasis`,
`FreshnessState`, `FreshnessCause`, `ErrorCode`, `AnswerTruthClass`),
capability descriptors, and row-value map helpers. Does not own HTTP handlers,
stores, Cypher builders, or server routing; those live in `eshu-api`.

## Exported surface

- `ResponseEnvelope`, `TruthEnvelope`, `TruthFreshness`, `ErrorEnvelope` — canonical API envelope DTOs
- `EnvelopeMIMEType` — `application/eshu.envelope+json`
- `AnswerTruthClass`, `CapabilitySupport`, `DriftedAttributeView` — truth and capability metadata types
- `QueryProfile`, `GraphBackend`, `ParseQueryProfile`, `ParseGraphBackend` — re-exports from `go/internal/runtime/profile`
- Subpackages: `docstruth`, `evidence`, `answer`, `packet`, `playbook`, `resultshape`, `toolcatalog`, `openapispec`

See `doc.go` for the full godoc contract.

## Dependencies

- `go/internal/runtime/profile` — canonical `QueryProfile` and `GraphBackend` enums

## Telemetry

None.

## Gotchas / invariants

- Keep this package free of `net/http` handlers and database/graph drivers.

## Related docs

- `docs/public/reference/source-layout.md`

# Postgres semantic-extraction observability store

## Purpose

This package owns the redacted semantic-extraction status read over
`semantic_extraction_jobs` for Eshu's operator status surfaces.

## Ownership boundary

This package owns only the redacted aggregate query
(`SemanticExtractionObservabilityQuery`) and row decoder
(`ReadSemanticExtractionObservability`) that populate
`status/semantic.ExtractionStatus`. The parent `postgres` package keeps the
schema bootstrap registry (embedded migrations are the source of truth) and the
status page that renders the snapshot.

## Exported surface

- `ReadSemanticExtractionObservability(ctx, queryer)` reads and aggregates
  redacted status, budget, guard, policy, and audit counts.
- `SemanticExtractionObservabilityQuery` is the redacted SQL aggregate query
  used by `ReadSemanticExtractionObservability` and matched by status tests.

See `doc.go` for the godoc contract.

## Dependencies

- `internal/storage/postgres/db` for the shared `Queryer`/`Rows` contracts.
- `internal/status`, `internal/status/semantic`, and `internal/status/shared`
  for snapshot shapes and report normalization.

## Telemetry

None. This package executes one bounded aggregate SQL query through the
injected database handle; the instrumented handle owns query telemetry.

## Gotchas / invariants

- `SemanticExtractionObservabilityQuery` never selects raw source identifiers,
  hashes, prompt bodies, response bodies, or failure details.
- Status string literals are matched locally without importing
  `internal/semanticqueue` or `internal/semanticguard`.
- Do not import the parent `postgres` package: that is an import cycle.

## Related docs

- [Postgres storage](../README.md)
- [Shared database contracts](../db/README.md)

## Verification

From `go/`, run `go test ./internal/storage/postgres/semantic/... -count=1` and
`go vet ./internal/storage/postgres/semantic/...`. From the repository root,
run `scripts/verify-package-docs.sh`.

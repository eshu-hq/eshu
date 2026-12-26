# Phase Group Execution Helpers

## Purpose

This package holds the shared helpers phase-group executors run: stripping
`_eshu_*` diagnostic parameters before statements reach a driver, detecting
all-retract phases, running profiled sequential statement groups, and
classifying file statements for the opt-in files-phase probe.

## Ownership boundary

The leaf owns the helpers. The parent `cypher` package owns the `Statement`
type, the operation vocabulary, and the statement metadata keys and phase
values the helpers reason about. Backend executors in `cmd/ingester` and
`cmd/bootstrap-index` own transactions and routing.

## Exported surface

- `SanitizeStatementParameters` / `SanitizeStatement` / `SanitizeStatements`
  — strip diagnostic metadata keys, preserving order and the no-alloc path
- `StatementsAllUseOperation` — all-retract phase detector
- `StatementRunner` / `ExecuteProfiledStatementGroup` — ordered profiled
  execution inside the caller-owned boundary
- `CanonicalFileStatementProfile` — closed file-template diagnostic allowlist

See `doc.go` for the package contract.

## Dependencies

- `internal/storage/cypher` (parent) — `Statement`, `Operation`, metadata keys
- `internal/storage/cypher/canonical/node` — file template constants for the
  profile allowlist

## Telemetry

`ExecuteProfiledStatementGroup` logs per-statement attempt timing (index,
count, duration, operation, phase, label, summary, row count) when profiling
is enabled; it never changes transaction ownership. Sanitization itself is
uninstrumented.

## Gotchas / invariants

- Sanitization strips internal `_eshu_*` diagnostic keys so only query-bound
  parameters cross the Bolt wire.
- The profile allowlist is closed: a new file template without an entry is
  excluded from the probe until classified here.

## Related docs

- `docs/internal/gates/cypher-performance.md`
- `go/internal/storage/cypher/README.md`

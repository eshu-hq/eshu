# storage/cypher/testkit

Shared test doubles and Bolt live-test harness helpers for `storage/cypher`
packages and their leaf writers. See `doc.go` for the package contract.

## Ownership

- Owner: `storage/cypher` test suite support (`RecordingExecutor`,
  `RecordingGroupExecutor`, `NoopGroupExecutor`, `BoltRetractRunner`,
  `BoltExecutor`).
- Inputs: `cypher.Statement` values and optional `ESHU_CYPHER_BOLT_DSN`
  environment configuration for live Neo4j proofs.
- Outputs: in-memory recorded statements or live Bolt read/write execution for
  tests only. Never imported by production code.

## Dependencies

- `internal/storage/cypher` — `Statement`, `StatementRowsCount`.
- `github.com/neo4j/neo4j-go-driver/v5/neo4j` — live Bolt test runner.
- Standard library `testing`.

## Telemetry

None. This package is test-only support code and emits no runtime metrics,
spans, or logs.

## Change guidance

- Keep `RecordingExecutor` and `NoopGroupExecutor` behavior aligned with the
  production `Executor`, `GroupExecutor`, and `CountedWriteExecutor` seams.
- Do not import any upper-layer package (`reducer`, `projector`, `testutil`,
  etc.) so `TestStorageHasNoUpwardImports` remains at zero.

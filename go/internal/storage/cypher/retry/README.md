# storage/cypher/retry

`RetryingExecutor` and group retry classifiers for transient Neo4j graph-write
failures. See `doc.go` for the package contract.

## Ownership

- Owner: graph-write executor middleware wired in `cmd/ingester`,
  `cmd/bootstrap-index`, and `internal/app/reducer/graph`.
- Inputs: `cypher.Executor` (optionally `GroupExecutor`, `ProbeExecutor`,
  `CountProbeExecutor`, `CountedWriteExecutor`, `CountedWriteGroupExecutor`)
  and `telemetry.Instruments`.
- Outputs: retried graph writes, durable requeue errors on exhausted budgets,
  and terminal pass-through on commit-ambiguous or non-transient failures.

## Dependencies

- `internal/storage/cypher` — `Executor` interfaces, `Statement`, timeout and
  retryable-error classifiers.
- `internal/telemetry` — `Neo4jDeadlockRetries` counter.
- `github.com/neo4j/neo4j-go-driver/v5/neo4j`.

## Telemetry

- `eshu_dp_neo4j_deadlock_retries_total` labeled by `write_phase` and bounded
  `reason` (`transient_error`, `connectivity_error`,
  `neo4j_parser_interval_race`), plus structured retry WARN logs.

## Change guidance

- Never retry `ExecuteProbe` or `ExecuteCountProbe`, and never retry
  commit-ambiguous `CommitFailedDeadError` or `TransactionExecutionLimit`.

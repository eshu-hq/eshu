# latencygate

Synthetic-corpus seeding for the `read-api-latency-gate` command.

## Contract

- `BuildSeedPlan` turns `SeedPlanOptions` into a deterministic `SeedPlan`
  (scopes, generations, work items, shared intents).
- The `Seed*` writers materialize that plan into Postgres and the graph
  backend; the `Verify*` functions recount what landed and report
  mismatches instead of silently accepting a partial corpus.
- This package performs no latency measurement and parses no flags; the
  command in `go/tools/cmd/read-api-latency-gate` drives it.

## Telemetry

Seeding is a local benchmark setup step. Functions return errors to the
command, which owns process-level logging and exit codes; no metrics or
spans are emitted from this package.

# storage/postgres/code/functions

`functions` owns the Postgres durable function-summary, function-source, and
function-graph-ID stores together with the raw `code_function_source` and
`code_function_summary` fact-envelope loaders.

## Ownership boundary

- `summary_store.go` (`FunctionSummaryStore`, `NewFunctionSummaryStore`,
  `FunctionSummarySchemaSQL`) manages the `function_summaries` table.
- `source_store.go` (`FunctionSourceStore`, `NewFunctionSourceStore`,
  `FunctionSourceSchemaSQL`, `FunctionIDRepo`) manages the `function_sources`
  table.
- `graph_id_store.go` (`FunctionGraphIDStore`, `NewFunctionGraphIDStore`,
  `FunctionGraphIDSchemaSQL`) manages the `function_graph_ids` table.
- `source_loader.go` (`SourceFactLoader`, `NewSourceFactLoader`,
  `FactKindLister`) and `summary_loader.go` (`SummaryFactLoader`,
  `NewSummaryFactLoader`) load raw fact envelopes through `FactKindLister`
  (wired to `facts/store.FactStore` in `internal/app/reducer/handlers/wiring.go`)
  so the reducer owns typed decode and quarantine decisions.

## Dependencies

Depends only on `db`, `facts`, `facts/code`, and
`sdk/go/parsercontract/analysis/{interproc,summary}`. Production code never
imports the parent `storage/postgres` package.

## Telemetry

This package emits no standalone metrics or spans; reducer function-summary and
value-flow handlers own operational telemetry.

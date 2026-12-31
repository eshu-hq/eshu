# storage/postgres/code/valueflow

`valueflow` owns the Postgres stores, raw fact-envelope loaders, and bounded
Python reachability file folder backing Eshu's code value-flow pipeline and
projected-source edge ledgers.

## Ownership boundary

- `call_intent_writer.go` (`CodeCallIntentWriter`, `NewCodeCallIntentWriter`,
  `NewCodeCallIntentWriterWithInstruments`) delegates code-call intent
  acceptance writes to `storage/postgres/intents`.
- `taint_evidence_loader.go` (`TaintEvidenceLoader`, `NewTaintEvidenceLoader`)
  and `interproc_evidence_loader.go` (`InterprocEvidenceLoader`,
  `NewInterprocEvidenceLoader`, `FactKindLister`) load raw taint and
  interprocedural evidence envelopes through `FactKindLister` (wired to
  `facts/store.FactStore` in `internal/app/reducer/handlers/wiring.go`).
- `backfill_state_store.go` (`CodeValueFlowBackfillStateStore`) tracks
  idempotent startup backfill completion in `code_value_flow_backfill_state`.
- `stale_cleanup.go` (`CodeValueFlowCurrentGenerationStore`) pages active
  repository generations from `ingestion_scopes` for stale cleanup.
- `fixpoint_component_store.go` (`ValueFlowFixpointComponentStore`) caches
  solved interprocedural fixpoint components in
  `value_flow_fixpoint_components`.
- `program_loader.go` (`ValueFlowProgramInputStore`) assembles bounded
  `value.ProgramInput` batches from completed `code_calls` intents,
  `function_graph_ids`, `function_summaries` (via `code/functions`), and
  `function_sources`.
- `projected_source_edge_store.go` (`ProjectedSourceEdgeStore`) manages the
  `projected_source_edge` superset retraction ledger.
- `python_reachability_fold.go` (`PythonReachabilityEnv`,
  `FoldPythonReachabilityFiles`) pages and folds Python reachability file
  facts in bounded memory under `pgshared.WithLSNFencedOrRepeatableRead`.

## Dependencies

Depends only on `array`, `backfill`, `code/functions`, `db`, `filters`,
`intents`, `internal/pgshared`, `facts`, `facts/code`,
`contract/{code/value,code/value/cleanup,fact/load,model/supply}`,
`sdk/go/parsercontract/analysis/{interproc,summary}`, and `telemetry`.
Production code never imports the parent `storage/postgres` package.

## Telemetry

`NewCodeCallIntentWriterWithInstruments` passes `*telemetry.Instruments` into
`intents.NewSharedIntentAcceptanceWriterWithInstruments` to record shared
acceptance metrics (`eshu_dp_shared_acceptance_*`). All other stores execute
bounded parameterized SQL and rely on their calling reducer handlers for
operational metrics and spans.

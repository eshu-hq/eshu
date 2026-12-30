# storage/cypher/reconciliation

Generation drift classification and canonical reconciliation retraction
telemetry. See `doc.go` for the package contract.

## Ownership

- Owner: graph reconciliation classification and retraction counters wired by
  `cmd/ingester`, `cmd/bootstrap-index`, and reconciliation tests.
- Inputs: authoritative Postgres generation metadata, graph denormalized edges,
  and committed `StatementRetractionCounts`.
- Outputs: `ReconciliationReport` findings/repair anchors and OTEL drift
  retraction metrics.

## Dependencies

- `internal/storage/cypher` — `Statement`, `OperationCanonicalRetract`,
  `StatementMetadataPhaseKey`, `StatementMetadataReconciliationDriftKey`.
- `internal/telemetry` — `ReconciliationDriftRetractions` counter and labels.

## Telemetry

- `eshu_dp_reconciliation_drift_retractions_total` labeled by `domain`,
  `write_phase`, and `kind` (`node` or `edge`), plus structured convergence
  logs via `LogReconciliationReport`.

## Change guidance

- Keep drift metric labels strictly closed to `canonical_graph`, phase name,
  and `node`/`edge`.

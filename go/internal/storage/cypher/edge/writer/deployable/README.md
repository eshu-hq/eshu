# storage/cypher/edge/writer/deployable

`CORRELATES_DEPLOYABLE_UNIT` routability rule and post-write presence
verification probes. See `doc.go` for the package contract.

## Ownership

- Owner: `storage/cypher/edge/writer` (`EdgeWriter.VerifyDeployableUnitEdges`
  and `rowmaps.go` delegate here).
- Inputs: admitted `contract/intent.Row` slices, `VerifyConfig` (`ProbeExecutor`,
  telemetry, logger, and error factories), and evidence source.
- Outputs: single-pattern `MATCH ... RETURN 1 LIMIT 1` probes, span/metric
  outcomes (`present`, `missing_target`, `missing_edge`, `probe_error`), and
  classified retryable errors on unverified writes.

## Dependencies

- `internal/storage/cypher` — `Executor`, `ProbeExecutor`, `Statement`,
  `PayloadString`.
- `internal/contract/domain`, `internal/contract/failure`,
  `internal/contract/intent`, `internal/telemetry`.

## Telemetry

- `eshu_dp_deployable_unit_edge_verify_total{outcome}`, span attributes
  (`deployable_unit_edge_verify_outcome`, `deployable_unit_edges_verified`,
  `deployable_unit_edges_probed`), and WARN logs on verification misses.

## Change guidance

- Keep every probe statement a single-pattern `MATCH ... RETURN 1 LIMIT 1`
  lookup anchored on `Repository.id`.

# storage/cypher/retirement

Repository and standalone scope graph-retirement retractors and residue census
builders. See `doc.go` for the package contract.

## Ownership

- Owner: graph retirement runners (`internal/reducer/retirement/graphadapter`,
  `internal/reducer/maintenance/scoperetire`, `internal/app/reducer`).
- Inputs: retired repository IDs, retirement IDs, tombstone scope IDs, and
  `ScopeRetirementQueryRunner`.
- Outputs: bounded `cypher.Statement` slices, `RetirementResidueCheck` queries,
  and `ScopeRetirementGraphResult` counts.

## Dependencies

- `internal/storage/cypher` — `Statement`, `OperationCanonicalRetract`,
  `RetractableNodeEntityLabels`.
- `internal/storage/cypher/canonical/writer` — `BuildFullRefreshRetractStatements`
  so G5 retirement stays lockstep with `CanonicalNodeWriter`.
- `internal/contract/canonical`, `internal/contract/model/doc`,
  `internal/contract/model/workitem`.

## Telemetry

None directly. Callers record retirement counts, phase durations, and residue
checks on their own runner metrics and logs.

## Change guidance

- Keep every retirement statement bounded to explicit repository/scope
  parameters and keep `retirementScopeOwnedNodes` in lockstep with
  `cypher.WorkItemDocumentRetractLabels()`.

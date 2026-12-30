# storage/cypher/canonical/writer

`canonical/writer` owns `CanonicalNodeWriter`, which materializes canonical
repository, directory, file, entity, OCI registry, package registry, module,
and structural governance graphs in strict phase order. See `doc.go` for the
package contract.

## Ownership

- Owner: canonical graph projection write path (`cmd/ingester`,
  `cmd/bootstrap-index`, and `storage/cypher/retirement` via
  `BuildFullRefreshRetractStatements`).
- Inputs: `contract/canonical.CanonicalMaterialization`, `cypher.Executor`,
  optional resolvers (`tfstate`, `node.KustomizeOverlayResolver`), and
  `telemetry.Instruments`.
- Outputs: ordered `cypher.Statement` phases executed through `GroupExecutor`,
  `PhaseGroupExecutor`, or sequential `Executor`.

## Dependencies

- `internal/storage/cypher` — `Executor`, `Statement`, `WriteCountsCollector`,
  retryable error wrapping, statement metadata keys.
- `internal/storage/cypher/tfstate` — Terraform state statements, resolvers,
  and skip telemetry.
- `internal/storage/cypher/canonical/node`, `canonical/flux`,
  `infra/search`, `package/registry`, `contract/canonical`, `telemetry`.

## Telemetry

- `eshu_dp_canonical_atomic_writes_total`,
  `eshu_dp_canonical_atomic_fallbacks_total`,
  `eshu_dp_canonical_phase_duration_seconds`,
  `eshu_dp_canonical_projection_duration_seconds`,
  `eshu_dp_canonical_retract_duration_seconds`,
  `eshu_dp_canonical_repository_retirements_total`,
  `eshu_dp_canonical_repository_retired_relationships_total`, and
  `eshu_dp_canonical_fileless_wipe_guard_total`.

## Change guidance

- Keep phase order strict: parents (`Repository`, `Directory`) must commit
  before children (`File`, `Entity`), and deferred package-registry edge phases
  run after node phases commit.
- Never import upper-layer packages (`reducer`, `projector`, etc.).

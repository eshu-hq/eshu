# storage/cypher/tfstate

Statement adapters, resolver hooks, skip telemetry, and external-module Bolt
lookup queries for canonical Terraform state projection. See `doc.go` for the
package contract.

## Ownership

- Owner: canonical Terraform state write and external-module resolution seams
  (`storage/cypher/canonical/writer`, `cmd/ingester`, `cmd/bootstrap-index`).
- Inputs: `contract/canonical.CanonicalMaterialization`,
  `TerraformStateOwnershipResolver`, `TerraformStateConfigMatchResolver`, and
  read-only Neo4j Bolt drivers for external-module fallback lookups.
- Outputs: `cypher.Statement` slices and resolved `MATCHES_STATE` /
  `TRACKS_STATE` metadata.

## Dependencies

- `internal/storage/cypher` — `Statement`, `Operation*`.
- `internal/storage/cypher/canonical/terraform` — Cypher templates and pure
  resolution logic.
- `internal/storage/cypher/infra/search`, `contract/canonical`, `telemetry`,
  and `neo4j-go-driver/v5/neo4j`.

## Telemetry

- `eshu_dp_canonical_terraform_tracks_state_skipped_total` labeled by closed
  skip `reason`, paired with one bounded batch summary log when nonzero.

## Change guidance

- Keep all Cypher templates in `canonical/terraform` byte-identical unless
  accompanied by `cypher-query-rigor` proof.

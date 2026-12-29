# storage/postgres/facts/active

Stateless Postgres readers for active, non-tombstoned fact sets across
ingestion scopes and active generations.

## Purpose

Moves the SQL statements, pagination loops, and uncached active-fact loaders
out of the `storage/postgres` root package while leaving `FactStore` as the
single owner of process-local caches (`IdentityEpochCache`), fleet-load
coalescing (`sharedFleetLoadGroup`), and reducer port satisfaction.

## Ownership boundary

This package owns:

- `Env` and `Epoch` value types shared across uncached active-fact reads.
- Active package-ownership, in-tree manifest owner, and projected code-import
  file fact reads (`package_ownership.go`).
- Supply-chain impact branch resolution and active-evidence orchestration
  (`supply_chain_impact.go`), delegating root-owned payload/file/identity
  paging hooks via `SupplyChainImpactHooks`.
- Cross-scope container-image CI, SLSA provenance, content-entity, identity
  stream, identity warnings, and OCI correlation reads
  (`container_image_ci.go`, `container_image_slsa.go`,
  `container_image_identity.go`, `container_image_identity_warnings.go`).
- Active repository catalog uncached paging and load histogram recording
  (`repository.go`).
- Active CI/CD run correlation, container-image identity support stream
  paging, CI/CD workflow-image reads, and SBOM/attestation attachment reads
  (`cicd_run_correlation.go`, `cicd_workflow_image.go`,
  `sbom_attestation_attachment.go`).

It does not own `IdentityEpochCache`, `sharedFleetLoadGroup`, reopen-epoch
writes on `IngestionStore`, delta-overlay loaders, or supports-drain readers.
Those remain in `storage/postgres` root or their dedicated leaf packages.

## Dependencies

- `go/internal/storage/postgres/db` — queryer, rows, and LSN-fenced standby interfaces
- `go/internal/storage/postgres/internal/pgshared` — repeatable-read and LSN-fenced snapshot helpers, filter normalization, and page size
- `go/internal/storage/postgres/backfill` — `facts.Envelope` row scanning
- `go/internal/storage/postgres/array` — Postgres `text[]` bind values
- `go/internal/storage/postgres/code/producers` — in-tree manifest owner declarations
- `go/internal/storage/postgres/facts/impact` — supply-chain impact branch catalog and SQL constants
- `go/internal/contract/...`, `go/internal/facts`, `go/internal/telemetry` — Layer 0/1 contracts, canonical fact envelopes, and metrics

This package never imports `go/internal/storage/postgres` root or upward
packages (`reducer`, `projector`, `query`, `app`).

## Telemetry

- `RecordRepositoryCatalogLoad` records `eshu_dp_repository_catalog_load_rows`
  and `eshu_dp_repository_catalog_load_payload_bytes` under the closed
  `domain` label (`container_image_identity`, `supply_chain_impact`,
  `package_source_correlation`, `service_catalog_correlation`,
  `security_alert_reconciliation`, or `unknown`).
- Supply-chain impact per-branch duration, row, payload-byte, and guard-row
  signals flow through `SupplyChainImpactHooks.RecordLoad`.

## Gotchas / invariants

- Empty selector slices fail closed with zero queries instead of issuing an
  unconstrained scan.
- `ProtectedImpactStaticFactSQL` rewrites every `FROM fact_records AS fact`
  branch in lockstep and fails closed if the query shape does not match.
- Support-stream pagination validates hex-encoded `(scope_id, digest, support_id)`
  cursors and fails closed if a page fails to strictly advance.
- Keep `doc.go` and this `README.md` aligned with the exported contract.

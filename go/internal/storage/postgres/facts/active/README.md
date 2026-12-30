# storage/postgres/facts/active

Stateless Postgres readers for active, non-tombstoned fact sets across
ingestion scopes and active generations.

## Purpose

Moves the SQL statements, pagination loops, delta-overlaid active readers, and
uncached active-fact loaders out of the `storage/postgres` root package while
leaving `FactStore` as the single owner of process-local caches
(`IdentityEpochCache`), fleet-load coalescing (`sharedFleetLoadGroup`), and
reducer port satisfaction.

## Ownership boundary

This package owns:

- `Env` and `Epoch` value types shared across uncached active-fact reads.
- Active package-ownership, in-tree manifest owner, and projected code-import
  file fact reads (`package_ownership.go`).
- Supply-chain impact branch resolution and active-evidence orchestration
  (`supply_chain_impact.go`), with in-package payload paging and file
  folding (`supply_chain_impact_payload_pages.go`), the canonical identity
  stream (`supply_chain_impact_identity_stream.go`), typed file row
  scanning (`supply_chain_impact_file_scan.go`), and per-branch load
  telemetry (`supply_chain_impact_load_telemetry.go`).
  `SupplyChainImpactHooks` now carries only the suppression-row bound.
- Security-alert reconciliation reads: the keyed alert/consumption fact
  stream plus the repository-scoped supports drain
  (`security_alert_reconciliation.go`), the sidecar keyed reader and the
  shared fact-kind surface (`security_alert_keyed.go`), and the indexed
  per-partition alert read (`security_alert_partition.go`).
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
- Delta-overlaid active code-call symbol definition reads
  (`code_call_symbols.go`), delegating root-owned leg discovery and load
  statistics through `CodeCallSymbolLoadHooks`.
- Delta-overlaid Crossplane XRD, Claim, SATISFIED_BY orchestration, and
  redrive delta-base target discovery (`crossplane_xrd.go`), delegating
  root-owned Composition leg loading through `CrossplaneCompositionOverlayFunc`.
- Delta-overlaid JVM reachability file fact reads (`jvm_reachability.go`).
- Delta-overlaid package manifest dependency reads, including retracting-read
  refusal enforcement and ecosystem-to-query selection
  (`package_manifest_dependency.go`).

It does not own `IdentityEpochCache`, `sharedFleetLoadGroup`, reopen-epoch
writes on `IngestionStore`, shared delta-overlay primitives (`facts/overlay`),
or the Python reachability fold (`python_reachability_fold.go` at root, which still reads through the root payload-value queries). Those remain in `storage/postgres` root or their
dedicated leaf packages.

## Dependencies

- `go/internal/storage/postgres/db` — queryer, rows, and LSN-fenced standby interfaces
- `go/internal/storage/postgres/internal/pgshared` — repeatable-read and LSN-fenced snapshot helpers, filter normalization, and page size
- `go/internal/storage/postgres/backfill` — `facts.Envelope` and typed file envelope row scanning
- `go/internal/storage/postgres/array` — Postgres `text[]` bind values
- `go/internal/storage/postgres/code/producers` — in-tree manifest owner declarations and symbol key splitting
- `go/internal/storage/postgres/crossplane` — Crossplane redrive target queries and row decoders
- `go/internal/storage/postgres/facts/impact` — supply-chain impact branch catalog and SQL constants
- `go/internal/storage/postgres/facts/overlay` — repeatable-read delta-overlay snapshots, base derivation, legacy/incremental chain folding, refusal errors, and manifest read-plan telemetry
- `go/internal/storage/postgres/filters` — fact-kind and symbol-key normalization
- `go/internal/storage/postgres/facts/payload` — typed file-payload decoding for the file-fold scan
- `go/internal/storage/postgres/supply/fanout` — supports drain, call-budget tracker, and drain telemetry for the reconciliation read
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
  signals are recorded in-package by `recordLoad`
  (`supply_chain_impact_load_telemetry.go`).
- Security-alert reconciliation supports-drain samples and read outcomes
  record through `supply/fanout` under the
  `security_alert_reconciliation` reader label.
- Code-call symbol definition, Crossplane SATISFIED_BY, JVM reachability, and
  package manifest dependency delta-overlay outcomes record through
  `facts/overlay` counters, span events, and structured WARN logs; package
  manifest reads also record `eshu_dp_package_manifest_dependency_read_seconds`
  and `eshu_dp_package_manifest_dependency_read_pages`.

## Gotchas / invariants

- Empty selector slices fail closed with zero queries instead of issuing an
  unconstrained scan.
- `ProtectedImpactStaticFactSQL` rewrites every `FROM fact_records AS fact`
  branch in lockstep and fails closed if the query shape does not match.
- Support-stream pagination validates hex-encoded `(scope_id, digest, support_id)`
  cursors and fails closed if a page fails to strictly advance.
- Retracting Crossplane and package-manifest reads fail closed with typed
  non-retryable refusal errors (or retryable probe errors) before callers
  retract edges when a reached delta-active scope's base cannot be verified.
- Keep `doc.go` and this `README.md` aligned with the exported contract.

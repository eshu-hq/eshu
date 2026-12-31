# storage/postgres/supply/impact

`impact` owns the Postgres supply-chain impact evidence-loader wiring, winners
reader adapter, supports backfill marker constant, and package-manifest
consumption-key sidecar backfill.

## Ownership boundary

- `evidence_adapters.go` (`FactStoreSeams`,
  `NewAuthorizedSupplyChainImpactEvidenceLoader`,
  `NewAuthorizedSupplyChainImpactEvidenceLoaderWithTelemetry`) constructs
  `supply/evidence.AuthorizedSupplyChainImpactEvidenceLoader` wired with
  explicit caller-supplied `FactStoreSeams` (failing closed to `nil` when any
  seam hook is nil) and registers the `queue/reducer` batch-enqueuer and
  non-counting failure-class hooks.
- `supports_fill_marker.go` (`SupplyChainImpactSupportsBackfillMarker`) exposes
  the retired supports backfill marker name from `internal/pgshared`.
- `winners_adapters.go` (`WinnersReader`, `NewWinnersReader`) implements
  `advisory.WinnersReader` and `ListActiveFindingCVEIDs` by delegating to
  `supply/winners`.
- `package_manifest_consumption_backfill.go`
  (`PackageManifestConsumptionKeyBackfill`,
  `BackfillPackageManifestConsumptionKeys`,
  `PackageManifestConsumptionKeysReady`,
  `PackageManifestConsumptionKeyBackfillMarker`) runs bounded, resumable
  sidecar rebuilds and dirty-scope repairs through `consumption.Rebuilder` and
  `facts/keys`.

## Dependencies

Depends only on `backfill`, `consumption`, `db`, `facts/keys`,
`internal/pgshared`, `queue/reducer`, `supply/evidence`, `supply/winners`,
`contract/advisory`, `facts`, and `telemetry`. Production code never imports
the parent `storage/postgres` package.

## Telemetry

`PackageManifestConsumptionKeyBackfill.Run` forwards `Instruments` into
`consumption.Rebuilder` for per-scope transaction and lock-wait metrics and
logs structured progress, completion, failure, and pre-SBT upgrade-hop warning
lines.

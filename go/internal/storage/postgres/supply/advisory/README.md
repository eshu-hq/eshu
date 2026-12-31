# storage/postgres/supply/advisory

`advisory` owns the Postgres read stores and online fill driver for
vulnerability-intelligence advisory targets, cross-scope OS-package and SSM
host application envelopes, OSV delta changed-name and stored-name reads, and
the `known_exploited` supports backfill.

## Ownership boundary

- `installed_targets.go` (`Store.ListOSPackageAdvisoryTargets`,
  `Store.ListSBOMComponentAdvisoryTargets`) queries active installed OS
  packages and attached SBOM components rotated by `fact_id` and defines the
  narrowed binary/source PURL prefix UNION query.
- `os_package_envelope.go` (`Store.ListOSPackageAdvisoryFactEnvelopes`,
  `Store.ListActiveSSMHostApplicationFacts`) drains narrowed OS-package rows in
  one read-only repeatable-read snapshot into `vulnerability.os_package` fact
  envelopes and delegates active SSM host application reads to `facts/ssmhost`.
- `known_exploited_fill.go` (`SupplyChainImpactKnownExploitedFill`,
  `SupplyChainImpactKnownExploitedReady`) backfills
  `supply_chain_impact_finding_supports.known_exploited` in bounded chunks
  under each pair's conflict-domain lock with sliced verification.
- `osv_delta_changed_names.go` (`Store.ListVulnerabilityChangedNames`,
  `VulnerabilityChangedName`) reads distinct active `vulnerability.changed_name`
  rows verbatim for change-driven replanning.
- `stored_names.go` (`Store.ListStoredAdvisoryPackageNames`,
  `StoredAdvisoryPackageName`) resolves stored `vulnerability.affected_package`
  identities in 500-ID chunks over the partial advisory lookup index.

## Dependencies

Depends only on `array`, `db`, `facts/ssmhost`, `internal/pgshared`,
`ownedpackage`, `contract/model/supply`, `contract/pkg/identity`, `facts`,
`workflow`, and `telemetry`. Production code never imports the parent
`storage/postgres` package.

## Telemetry

`Store.ListVulnerabilityChangedNames` emits the `changed_names.read` span
(`changed_names.facts`), and `Store.ListStoredAdvisoryPackageNames` emits the
`stored_advisory_names.read` span (`stored_advisory_names.ids_requested`,
`.chunks`, `.ids_resolved`, `.packages`).

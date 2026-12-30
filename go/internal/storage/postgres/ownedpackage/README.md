<!-- SPDX-License-Identifier: MIT -->
<!-- Copyright (c) 2025-2026 eshu-hq -->

# storage/postgres/ownedpackage

Postgres owned-package dependency target reader and OSV package-name resolver (`Store`).

## Ownership

`ownedpackage.Store` owns:

- `ListOwnedPackageDependencyTargets`: active Git dependency target reads over
  `fact_records` (pruned to `domain_family = 'code' OR domain_family IS NULL`),
  hash-slot sizing (`P = next_pow2(ceil(2T/L))`), least-recently-planned
  virtual-slot progress selection (`owned_target_slot_progress`), and delta-active
  base-generation overlays through `facts/overlay`.
- `ResolveOwnedPackageNames`: OSV package-name resolution onto stored
  `(ecosystem, entity_name, version)`, `key_hash_low24`, and `virtual_slot`
  values across folded index seeks, PyPI PEP 503 normalization, swift repository
  keys, and sbt binary artifacts.

## Dependencies

Depends on `db`, `facts/overlay`, `internal/pgshared`, `contract/pkg/identity`,
`contract/schedule`, `facts`, `telemetry`, `workflow`, and `workflow/vulnconfig`.
Never imports root `storage/postgres`.

## Telemetry

Records `owned_package_targets.read` spans, `owned_package_targets.window`
events, `owned_package_targets.resolve` spans, and delta-overlay telemetry via
`facts/overlay`.

## Gotchas / invariants

- `resolver_sql.go` slices SQL pieces directly out of `ListDependencyTargetsQuery`
  and `factoverlay.ListActivePackageManifestDependencyFactsQuery` so the resolver
  cannot drift from the reader's active-generation or slot-key rules.
- Window slot counts and bucket modulo checks fail closed in `checkOwnedPackageWindow`
  when SQL and Go disagree.
- Every `fact_records` scan carries `(fact.domain_family = 'code' OR fact.domain_family IS NULL)`
  so post-524 PG18 prunes to `fact_records_code` while pre-524 NULL rows stay visible.

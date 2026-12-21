<!-- SPDX-License-Identifier: MIT -->
<!-- Copyright (c) 2025-2026 eshu-hq -->

# supportssync

Test-only helper that brings `supply_chain_impact_finding_supports` to what
the impact writer's maintainer would hold for the finding facts currently in
`fact_records`, for live proofs that seed finding facts with raw SQL.

`SyncSupportsFromFacts` works over a `*sql.DB`; `SyncSupportsFromFactsTx`
works inside a proof's own open transaction, the only place its seeded facts
are visible. Both read the live finding facts, upsert their supports through
the production writer transaction surface
(`storagepostgres.SupplyChainImpactBeginner`), and delete the supports of
tombstoned facts. No readiness marker is involved: supports are
unconditionally ready since #12921 retired the Gen-1 backfill and its gate.

The package is separate from `postgresproof` because it imports the
`storage/postgres` root, which `postgresproof` cannot do (the postgres
package's own tests import `postgresproof`).

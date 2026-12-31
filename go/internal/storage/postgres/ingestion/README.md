<!-- SPDX-License-Identifier: MIT -->
<!-- Copyright (c) 2025-2026 eshu-hq -->

# storage/postgres/ingestion

Postgres ingestion persistence, lifecycle commit, maintenance backfill, and
correlation reopen store (`IngestionStore`).

## Ownership

`IngestionStore` owns:

- Scope and generation commits (`CommitScopeGeneration`, streaming and claim-fenced
  variants, unchanged-state commits, unchanged skip/replay checks, destructive
  successor guards, fact-ID owner conflict refusals, and public-advisory
  generation authority delegation).
- Scope catalog, cached active-generation reads, delta-sync baselines, full
  reconcile state, uncovered projection writers, generation freshness probes,
  derived repository retirements, and scope retirement workflows.
- Deferred relationship maintenance backfills, activation maintainers, targeted
  maintenance reopens, bounded owed-set reopen waves, cross-scope correlation
  and epoch reopen waves, deferred maintenance barriers, IaC reachability
  materialization, producer-activation settlement, and config-state drift
  bootstrap enqueue / catch-up listing.

Child leaf subpackages keep helper clusters focused and modular:

- `reopen/`: bounded reopen wave planning, circuit breaking, owed SQL,
  partition memo gating, and epoch reopen SQL helpers.
- `advisory/`: public-advisory authority gating and publish retry SQL/logic.
- `activation/`: producer-activation SQL, key extraction, and config linkage.

## Dependencies

Depends on `db`, `internal/pgshared`, `facts/keys`, `facts/streaming`,
`facts/carry`, `phase`, `backfill`, `activation`, `targeted`, `catalog`,
`coordination`, `deltachain`, `iac`, `queue/projector`, `queue/reducer`,
`wake`, `workflow/control`, `contract/*`, `facts`, `scope`, `workflow`, and
`telemetry`. Never imports root `storage/postgres`.

## Telemetry

Records commit stage timings, successor-guard decisions, fact-ID owner
refusal metrics, deferred maintenance barrier stalls, Flux cross-repo admission
signals, producer-activation settle / drift enqueue counters, and reopen owed
set gauges via `telemetry.Instruments`.

## Gotchas / invariants

- Commit writes validate claim mutations via `pgshared.ValidateClaimMutation`,
  enforce `ClaimPlaneFence` deadlines, stream facts through `facts/streaming`,
  and write graph-projection phase rows via `phase`.
- Correlation, relationship, and producer-activation reopens preserve strict
  `work_item_id COLLATE "C"` lock order and cross-domain L1/L2/L3 locking
  invariants.
- Producer-activation `SettleProducerActivations` runs Phase 1 read-only probes
  before Phase 2 write locks.

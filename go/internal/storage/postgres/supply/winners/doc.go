// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package winners owns the supply-chain impact canonical winners read model
// write and maintenance layer in Postgres: the canonical winner select and
// single-detoast extraction over supply_chain_impact_finding_supports, the
// writer transaction surface ([SupplyChainImpactBeginner], composing
// [fanout.TxView] with winners dirty-key staging capture and protected scan
// authorization/publication), the shared fencing-token sequence issuer
// ([PostgresSupplyChainImpactFencingTokenIssuer]), the keyed, sharded, and
// bounded full-sweep resweep maintainer ([SupplyChainImpactWinnersStore]),
// staging collapse, enrichment first-carry stamping, contract pinning, and
// read helpers for advisory-group projection and EPSS CVE derivation
// ([QualifyingAdvisoryGroupWinners], [AdvisoryGroupWinnersWatermark],
// [AdvisoryGroupWinnersFullSweepState], [ListActiveFindingCVEIDs]).
//
// All maintainer resweep paths run under transaction-scoped advisory locks
// (global single-flight for full sweeps and legacy single-shard ticks; shared
// global + per-shard advisory locks for sharded keyed ticks) and stamp
// monotonic watermarks and contract versions. [SupplyChainImpactWinnersStore.ResweepWinners]
// and [SupplyChainImpactWinnersStore.ResweepWinnersKeyed] wake waiting reducer
// items both inside the stamp transaction and via a detached bounded
// post-commit re-wake, [SupplyChainImpactWinnersStore.ResweepWinnersKeyedShard]
// gates both wakes on shouldWakeWinnersShard, and bounded full sweeps run only
// the post-commit wake in a separate 2 s lock_timeout transaction.
//
// This package must not import the postgres root package or any upward layer
// (reducer, projector, collector, coordinator, runtime, relationships,
// correlation).
package winners

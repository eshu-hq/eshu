// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package fanout holds the supply-chain impact fan-out write side of the
// Postgres storage layer: the holder reopen and enqueue paths, the
// per-support upserts the winners transaction performs, the asset-dirty
// trigger claims, and the first-seen claims. The stuck-partial status
// read lives in the status/store leaf, which owns the status surface.
//
// [SupplyChainImpactFanOutStore] is the store the reducer's supply-chain
// fan-out port calls. Its holder reaches (package-holder, repository-holder,
// SBOM-product, and manifest-generation reads) delegate to the evidence
// leaf over [SupplyChainImpactFanOutStore.Handles], so the port keeps one
// concrete implementation while the read logic lives with the evidence
// cluster. Bounded holder reads run in a short read-only transaction under
// a statement timeout, optionally LSN-fenced to a streaming standby.
//
// The supports writer transaction ([TxView], opened by
// [SupplyChainImpactBeginner.BeginSupplyChainImpactTx]) holds the pending
// supports and stored-key telemetry counts until commit counts them. The
// supply/winners package composes [TxView] directly into its writer
// transaction and delegates supports, first-seen, and commit flushes to it.
//
// This package must not import the postgres root package or any upward
// layer (reducer, projector, collector, query). Queue admission reaches
// the reducer queue only through the pgshared batch-enqueue seam the root
// package registers.
package fanout

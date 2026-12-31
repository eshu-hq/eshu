// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package deltaunion owns Postgres delta-union folding, prior-chain existence
// guards, telemetry decision recording, and the independent ACTIVE-side
// completeness read store:
//
//   - [ListFactsUnionChain] loads and folds a verified incremental delta chain
//     [F, D1, ..., Dk] over its root base full generation F, failing closed
//     with projector.DeltaBaseMissingError when any prior link is empty and
//     flagging DeltaUnionScopeMismatch when any delta layer omits its
//     delta_generation repository fact.
//   - [VerifyPriorChainFactsPresent] and [EnsureFastPathPriorFactsPresent]
//     verify in one short-circuiting EXISTS query that every prior generation
//     in a fast-path delta chain still holds rows in fact_records before
//     allowing O(changed) projection.
//   - [RecordDecision] and [RecordRefused] emit the projector delta-union
//     outcome counter, fact-count histogram, projection span event, and
//     structured INFO log line.
//   - [CompletenessStore] (via [NewCompletenessStore]) reads the independent
//     ACTIVE-side snapshot ([ActiveSnapshot], [ActiveRow], [DeltaPaths],
//     [ChainLink]) bounded in SQL by scope and fact-row caps, failing closed
//     with [*CapError] instead of truncating or growing heap without bound.
//
// This package is a storage leaf: it imports only Postgres leaf helpers (db,
// deltachain), facts, projector contracts, telemetry, and logging, and never
// imports the parent storage/postgres package.
package deltaunion

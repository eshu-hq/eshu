// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package liveness owns Postgres generation-liveness recovery, accepted-
// generation lookups, keyset generation fact fetch, scope-generation pair
// fact reads, the identity-epoch cache, and graph endpoint-presence writes:
//
//   - [GenerationLivenessStore] (via [NewGenerationLivenessStore]) supersedes
//     orphaned older active generations and re-drives wedged actives in two
//     bounded, independently idempotent statements.
//   - [NewAcceptedGenerationLookup] and [NewAcceptedGenerationPrefetch] read
//     shared-intent acceptance for freshness checks.
//   - [ListFactsGeneration] loads one generation's facts with a statement
//     timeout and keyset pages.
//   - [ListFactsByKindForScopeGenerations] loads one fact kind across many
//     (scope, generation) pairs in one query.
//   - [IdentityEpochCache] (via [NewIdentityEpochCache]) caches the active
//     container-image identity fact set behind an [IdentityFactSource] epoch
//     probe.
//   - [GraphEndpointPresenceStore] (via [NewGraphEndpointPresenceStore])
//     upserts and retracts uid-exact endpoint presence rows.
//
// This package is a storage leaf: it imports Postgres leaf helpers, facts,
// contracts, and telemetry, and never imports the parent storage/postgres
// package.
package liveness

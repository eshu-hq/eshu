// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package relationship owns the Postgres relationship persistence, activation,
// corpus-completeness fence, reopen-fingerprint, and drift-backstop surface:
//
//   - [RelationshipStore] persists relationship evidence facts, assertions,
//     candidates, relationship generations, and resolved relationships; drives
//     consumer activation wakes and post-commit waiting-wait re-wakes; enforces
//     corpus-wide and per-item restricted completeness fences; and records and
//     invalidates correlation reopen fingerprints with completion-driven wakes.
//   - [RelationshipBackstopStore] drives the bounded relationship drift
//     backstop across sharded active repositories (`backstop.Runner`) and
//     retracts orphaned superseded-generation cross-repo dependencies via
//     [RetractOrphanedSupersededCrossRepoDependencies] when an active
//     repository generation completes source_local without deployment_mapping.
//   - Generation authority and completeness lookup adapters
//     ([NewRelationshipGenerationActiveLookup],
//     [NewRelationshipGenerationsCompleteLookup],
//     [NewRelationshipGenerationsIncompleteScopesLookup]) bridge
//     [RelationshipStore] to reducer input and authority gates.
//
// Callers construct handles with [NewRelationshipStore] and
// [NewRelationshipBackstopStore]. This package never imports root
// `storage/postgres`.
package relationship

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package pgshared holds the proven cross-cluster helpers of the Postgres
// storage layer: read-snapshot fencing (WithReadOnlyRepeatableRead,
// WithLSNFencedOrRepeatableRead, CapturePrimaryWALLSN,
// ResolveCurrentPrimaryWALMinLSN, ResolveScopeGenerationCommittedLSN,
// SetBoundedReadTimeout, QueryScopeIDsRaw), filter normalization
// (CleanStringFilterValues), the fact-listing page size
// (ListFactsByKindPageSize), exec result accounting (RowsAffected),
// context-bounded waiting (SleepContext), the winners-wake contention
// classification (WinnersWakeContentionError, ClassifyWinnersWakeError,
// DefaultWinnersWakeLockTimeout, WinnersWakeLockTimeoutSQL), the active
// fact-work-item CTE family and collector scope CTE the status store leaf
// shares with the root observers (ActiveFactWorkItemsCTE,
// ActiveFactWorkItemsPerRowCTE, ActiveCollectorScopesCTE,
// RetentionHashID), and the relationship candidate/resolved write helpers
// (RelationshipDigest,
// RelationshipCandidateID, InsertCandidateSQL, InsertResolvedSQL,
// UpsertRelationshipCandidates, UpsertResolvedRelationships).
//
// The package is a leaf on purpose, hoisted out of the postgres root package
// in Wave 1A-0 (#13538) before any domain cluster moves into its own
// subpackage: the supply, queue, and facts clusters all call these helpers,
// so leaving them in root would force every moved cluster to import root and
// close an import cycle the moment root references the cluster. Go's
// internal rule confines the package to the postgres subtree, so the move
// adds no public API.
//
// Imports stay lower-layer only: the standard library, the db contracts
// leaf, and the pgx pgconn driver error type the wake classifier matches on.
// This package never imports the postgres root package, reducer, or
// projector code.
//
// Behavior is byte-identical to the root helpers it replaces. The snapshot
// helpers preserve the #11938 fencing contract: multi-scope reads fence on
// the primary's current WAL LSN, single-generation reads on the target
// generation's committed LSN with a primary-tip fallback, and
// SetBoundedReadTimeout only ever narrows statement_timeout.
package pgshared

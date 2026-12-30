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
// UpsertRelationshipCandidates, UpsertResolvedRelationships), the
// retirement/content/supersede helpers (QueryTerminalMatchCount,
// ScanSingleCount, PriorFailureStaleSQL, PriorFailureWorkSQL,
// StampRetirementReadmitted), the workflow control/readiness/pacing helpers
// (ValidateClaim*, CollectorInstanceProjection*, ReducerClaimReadiness*,
// ClaimableReadySQL, ReadSourceBackpressureLatches,
// BuildSourceClaimableSignalQuery), the supply
// SQL/fanout/evidence helpers (FanOutHandles, ScopeIDReader,
// BeginBoundedFanOutRead, ClassifyFanOutReadError,
// NewGenerationFreshnessCheck, SupplyChainImpactSupportsBackfill*,
// SupplyChainImpactOwnerScopeIDExpr, SupplyChainImpactCanonicalKey*,
// ScanSupplyChainImpactFact, ScanSizedSupplyChainImpactFact,
// ReducerWorkItemID, ResolveDeltaUnionChain, ResolveDeltaBases), the
// vulnerability advisory factschema decode seam in
// factschema_decode_vulnerability_advisory.go
// (DecodeVulnerabilityAdvisorySourceClass, AdvisorySourceClassMatches), and
// the two registration seams wired by the postgres root package at init
// (NewReducerBatchEnqueuer and NonCountingFailureClasses).
//
// The package is a leaf on purpose, hoisted out of the postgres root package
// so domain clusters under internal/storage/postgres can share helpers
// without importing root and closing an import cycle. Go's internal rule
// confines the package to the postgres subtree, so the hoist adds no public
// API.
//
// Imports stay lower-layer only: the standard library, the db and deltachain
// leaves, Layer 0 contracts, workflow/component contracts, fact/payload
// helpers, telemetry, and pgx / pgconn driver types. This package never
// imports the postgres root package, reducer, or projector code.
//
// Behavior is byte-identical to the root helpers it replaces. The snapshot
// helpers preserve the fencing contract: multi-scope reads fence on the
// primary's current WAL LSN, single-generation reads on the target
// generation's committed LSN with a primary-tip fallback, and
// SetBoundedReadTimeout only ever narrows statement_timeout.
package pgshared

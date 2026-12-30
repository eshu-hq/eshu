// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners

// Exported bindings for root storage/postgres live-Postgres proofs and
// staying root tests. All bindings are type, const, or var aliases to
// existing package declarations (zero new function declarations).

const (
	// AbortWinnersFullSweepSQL aliases abortWinnersFullSweepSQL for root proofs.
	AbortWinnersFullSweepSQL = abortWinnersFullSweepSQL
	// AddWinnersKeyedOperatorFactsSQL aliases addWinnersKeyedOperatorFactsSQL for root proofs.
	AddWinnersKeyedOperatorFactsSQL = addWinnersKeyedOperatorFactsSQL
	// AdmitWinnersKeyedWindowShardSQL aliases admitWinnersKeyedWindowShardSQL for root proofs.
	AdmitWinnersKeyedWindowShardSQL = admitWinnersKeyedWindowShardSQL
	// AdvisoryGroupWinnerPayloadSQL aliases advisoryGroupWinnerPayloadSQL for root proofs.
	AdvisoryGroupWinnerPayloadSQL = advisoryGroupWinnerPayloadSQL
	// AnalyzeWinnersFullIdentsSQL aliases analyzeWinnersFullIdentsSQL for root proofs.
	AnalyzeWinnersFullIdentsSQL = analyzeWinnersFullIdentsSQL
	// AnalyzeWinnersKeyedActiveFactsSQL aliases analyzeWinnersKeyedActiveFactsSQL for root proofs.
	AnalyzeWinnersKeyedActiveFactsSQL = analyzeWinnersKeyedActiveFactsSQL
	// AnalyzeWinnersKeyedConsumedSQL aliases analyzeWinnersKeyedConsumedSQL for root proofs.
	AnalyzeWinnersKeyedConsumedSQL = analyzeWinnersKeyedConsumedSQL
	// AnalyzeWinnersKeyedIdentsSQL aliases analyzeWinnersKeyedIdentsSQL for root proofs.
	AnalyzeWinnersKeyedIdentsSQL = analyzeWinnersKeyedIdentsSQL
	// AnalyzeWinnersKeyedNarrowSQL aliases analyzeWinnersKeyedNarrowSQL for root proofs.
	AnalyzeWinnersKeyedNarrowSQL = analyzeWinnersKeyedNarrowSQL
	// AuthorizeImpactPublicationQuery aliases authorizeImpactPublicationQuery for root proofs.
	AuthorizeImpactPublicationQuery = authorizeImpactPublicationQuery
	// BuildWinnersKeyedActiveFactsSQL aliases buildWinnersKeyedActiveFactsSQL for root proofs.
	BuildWinnersKeyedActiveFactsSQL = buildWinnersKeyedActiveFactsSQL
	// BuildWinnersKeyedTop1OpSQL aliases buildWinnersKeyedTop1OpSQL for root proofs.
	BuildWinnersKeyedTop1OpSQL = buildWinnersKeyedTop1OpSQL
	// CaptureWinnersDirtyFactsSQL aliases captureWinnersDirtyFactsSQL for root proofs.
	CaptureWinnersDirtyFactsSQL = captureWinnersDirtyFactsSQL
	// ClaimSupplyChainImpactWinnersEnrichmentCarryFullSQL aliases claimSupplyChainImpactWinnersEnrichmentCarryFullSQL for root proofs.
	ClaimSupplyChainImpactWinnersEnrichmentCarryFullSQL = claimSupplyChainImpactWinnersEnrichmentCarryFullSQL
	// ClaimSupplyChainImpactWinnersEnrichmentCarryKeyedSQL aliases claimSupplyChainImpactWinnersEnrichmentCarryKeyedSQL for root proofs.
	ClaimSupplyChainImpactWinnersEnrichmentCarryKeyedSQL = claimSupplyChainImpactWinnersEnrichmentCarryKeyedSQL
	// ClearWinnersKeyedActiveFactsSQL aliases clearWinnersKeyedActiveFactsSQL for root proofs.
	ClearWinnersKeyedActiveFactsSQL = clearWinnersKeyedActiveFactsSQL
	// ClearWinnersKeyedIdentsSQL aliases clearWinnersKeyedIdentsSQL for root proofs.
	ClearWinnersKeyedIdentsSQL = clearWinnersKeyedIdentsSQL
	// ClearWinnersKeyedNarrowSQL aliases clearWinnersKeyedNarrowSQL for root proofs.
	ClearWinnersKeyedNarrowSQL = clearWinnersKeyedNarrowSQL
	// CollapseWinnersStagingFactSelectSQL aliases collapseWinnersStagingFactSelectSQL for root proofs.
	CollapseWinnersStagingFactSelectSQL = collapseWinnersStagingFactSelectSQL
	// CollapseWinnersStagingScopeSelectSQL aliases collapseWinnersStagingScopeSelectSQL for root proofs.
	CollapseWinnersStagingScopeSelectSQL = collapseWinnersStagingScopeSelectSQL
	// CountWinnersFirstIdentCopiesSQL aliases countWinnersFirstIdentCopiesSQL for root proofs.
	CountWinnersFirstIdentCopiesSQL = countWinnersFirstIdentCopiesSQL
	// CountWinnersKeyedIdentsSQL aliases countWinnersKeyedIdentsSQL for root proofs.
	CountWinnersKeyedIdentsSQL = countWinnersKeyedIdentsSQL
	// CountWinnersKeyedRemainingSQL aliases countWinnersKeyedRemainingSQL for root proofs.
	CountWinnersKeyedRemainingSQL = countWinnersKeyedRemainingSQL
	// CountWinnersKeyedScannedCopiesSQL aliases countWinnersKeyedScannedCopiesSQL for root proofs.
	CountWinnersKeyedScannedCopiesSQL = countWinnersKeyedScannedCopiesSQL
	// CreateWinnersKeyedActiveFactsNarrowSQL aliases createWinnersKeyedActiveFactsNarrowSQL for root proofs.
	CreateWinnersKeyedActiveFactsNarrowSQL = createWinnersKeyedActiveFactsNarrowSQL
	// CreateWinnersKeyedBatchIdentsSQL aliases createWinnersKeyedBatchIdentsSQL for root proofs.
	CreateWinnersKeyedBatchIdentsSQL = createWinnersKeyedBatchIdentsSQL
	// CreateWinnersKeyedChunkIdentsSQL aliases createWinnersKeyedChunkIdentsSQL for root proofs.
	CreateWinnersKeyedChunkIdentsSQL = createWinnersKeyedChunkIdentsSQL
	// CreateWinnersKeyedConsumedSQL aliases createWinnersKeyedConsumedSQL for root proofs.
	CreateWinnersKeyedConsumedSQL = createWinnersKeyedConsumedSQL
	// CreateWinnersKeyedIdentsSQL aliases createWinnersKeyedIdentsSQL for root proofs.
	CreateWinnersKeyedIdentsSQL = createWinnersKeyedIdentsSQL
	// CreateWinnersKeyedNarrowSQL aliases createWinnersKeyedNarrowSQL for root proofs.
	CreateWinnersKeyedNarrowSQL = createWinnersKeyedNarrowSQL
	// CreateWinnersKeyedTop1NarrowSQL aliases createWinnersKeyedTop1NarrowSQL for root proofs.
	CreateWinnersKeyedTop1NarrowSQL = createWinnersKeyedTop1NarrowSQL
	// DeleteWinnersKeyedDeferredScopeRowsSQL aliases deleteWinnersKeyedDeferredScopeRowsSQL for root proofs.
	DeleteWinnersKeyedDeferredScopeRowsSQL = deleteWinnersKeyedDeferredScopeRowsSQL
	// DropWinnersFullChunkTempSQL aliases dropWinnersFullChunkTempSQL for root proofs.
	DropWinnersFullChunkTempSQL = dropWinnersFullChunkTempSQL
	// IndexWinnersKeyedConsumedSeqSQL aliases indexWinnersKeyedConsumedSeqSQL for root proofs.
	IndexWinnersKeyedConsumedSeqSQL = indexWinnersKeyedConsumedSeqSQL
	// IndexWinnersKeyedTop1ActiveSQL aliases indexWinnersKeyedTop1ActiveSQL for root proofs.
	IndexWinnersKeyedTop1ActiveSQL = indexWinnersKeyedTop1ActiveSQL
	// IndexWinnersKeyedTop1OpSQL aliases indexWinnersKeyedTop1OpSQL for root proofs.
	IndexWinnersKeyedTop1OpSQL = indexWinnersKeyedTop1OpSQL
	// InsertWinnersKeyedIdentsPrefix aliases insertWinnersKeyedIdentsPrefix for root proofs.
	InsertWinnersKeyedIdentsPrefix = insertWinnersKeyedIdentsPrefix
	// InsertWinnersKeyedScopePairIdentsShardSQL aliases insertWinnersKeyedScopePairIdentsShardSQL for root proofs.
	InsertWinnersKeyedScopePairIdentsShardSQL = insertWinnersKeyedScopePairIdentsShardSQL
	// PinWinnersFullReadCommittedSQL aliases pinWinnersFullReadCommittedSQL for root proofs.
	PinWinnersFullReadCommittedSQL = pinWinnersFullReadCommittedSQL
	// PublishImpactPublicationQuery aliases publishImpactPublicationQuery for root proofs.
	PublishImpactPublicationQuery = publishImpactPublicationQuery
	// ReadWinnersStagingWorkMemSQL aliases readWinnersStagingWorkMemSQL for root proofs.
	ReadWinnersStagingWorkMemSQL = readWinnersStagingWorkMemSQL
	// SelectSupplyChainImpactWinnersContractSQL aliases selectSupplyChainImpactWinnersContractSQL for root proofs.
	SelectSupplyChainImpactWinnersContractSQL = selectSupplyChainImpactWinnersContractSQL
	// SelectSupplyChainImpactWinnersFullSweepStateSQL aliases selectSupplyChainImpactWinnersFullSweepStateSQL for root proofs.
	SelectSupplyChainImpactWinnersFullSweepStateSQL = selectSupplyChainImpactWinnersFullSweepStateSQL
	// SelectWinnersFullChunkPageSQL aliases selectWinnersFullChunkPageSQL for root proofs.
	SelectWinnersFullChunkPageSQL = selectWinnersFullChunkPageSQL
	// SelectWinnersKeyedScopePairsSQL aliases selectWinnersKeyedScopePairsSQL for root proofs.
	SelectWinnersKeyedScopePairsSQL = selectWinnersKeyedScopePairsSQL
	// SelectWinnersKeyedTickClockSQL aliases selectWinnersKeyedTickClockSQL for root proofs.
	SelectWinnersKeyedTickClockSQL = selectWinnersKeyedTickClockSQL
	// SelectWinnersStagingCollapseBoundSQL aliases selectWinnersStagingCollapseBoundSQL for root proofs.
	SelectWinnersStagingCollapseBoundSQL = selectWinnersStagingCollapseBoundSQL
	// SelectWinnersStagingResidualSQL aliases selectWinnersStagingResidualSQL for root proofs.
	SelectWinnersStagingResidualSQL = selectWinnersStagingResidualSQL
	// SelectWinnersStagingShardFactBoundSQL aliases selectWinnersStagingShardFactBoundSQL for root proofs.
	SelectWinnersStagingShardFactBoundSQL = selectWinnersStagingShardFactBoundSQL
	// SelectWinnersWatermarkSQL aliases selectWinnersWatermarkSQL for root proofs.
	SelectWinnersWatermarkSQL = selectWinnersWatermarkSQL
	// StampSupplyChainImpactWinnersContractSQL aliases stampSupplyChainImpactWinnersContractSQL for root proofs.
	StampSupplyChainImpactWinnersContractSQL = stampSupplyChainImpactWinnersContractSQL
	// StampWinnersFullWatermarkSQL aliases stampWinnersFullWatermarkSQL for root proofs.
	StampWinnersFullWatermarkSQL = stampWinnersFullWatermarkSQL
	// StampWinnersShardWatermarkSQL aliases stampWinnersShardWatermarkSQL for root proofs.
	StampWinnersShardWatermarkSQL = stampWinnersShardWatermarkSQL
	// SupplyChainImpactPolicyPinsQuery aliases supplyChainImpactPolicyPinsQuery for root proofs.
	SupplyChainImpactPolicyPinsQuery = supplyChainImpactPolicyPinsQuery
	// SupplyChainImpactWinnerActiveFactsInnerSQL aliases supplyChainImpactWinnerActiveFactsInnerSQL for root proofs.
	SupplyChainImpactWinnerActiveFactsInnerSQL = supplyChainImpactWinnerActiveFactsInnerSQL
	// SupplyChainImpactWinnerActiveFactsSQL aliases supplyChainImpactWinnerActiveFactsSQL for root proofs.
	SupplyChainImpactWinnerActiveFactsSQL = supplyChainImpactWinnerActiveFactsSQL
	// TryClaimSupplyChainImpactWinnersResweepSQL aliases tryClaimSupplyChainImpactWinnersResweepSQL for root proofs.
	TryClaimSupplyChainImpactWinnersResweepSQL = tryClaimSupplyChainImpactWinnersResweepSQL
	// WinnersKeyedActiveFactsTable aliases winnersKeyedActiveFactsTable for root proofs.
	WinnersKeyedActiveFactsTable = winnersKeyedActiveFactsTable
	// WinnersKeyedBatchIdentsTable aliases winnersKeyedBatchIdentsTable for root proofs.
	WinnersKeyedBatchIdentsTable = winnersKeyedBatchIdentsTable
	// WinnersKeyedIdentsTable aliases winnersKeyedIdentsTable for root proofs.
	WinnersKeyedIdentsTable = winnersKeyedIdentsTable
	// WinnersKeyedNarrowTable aliases winnersKeyedNarrowTable for root proofs.
	WinnersKeyedNarrowTable = winnersKeyedNarrowTable
	// WinnersKeyedScopePairIdentsSelectSQL aliases winnersKeyedScopePairIdentsSelectSQL for root proofs.
	WinnersKeyedScopePairIdentsSelectSQL = winnersKeyedScopePairIdentsSelectSQL
	// WinnersKeyedTop1NarrowTable aliases winnersKeyedTop1NarrowTable for root proofs.
	WinnersKeyedTop1NarrowTable = winnersKeyedTop1NarrowTable
	// WinnersStagingTable aliases winnersStagingTable for root proofs.
	WinnersStagingTable = winnersStagingTable
	// WinnersSupportsTable aliases winnersSupportsTable for root proofs.
	WinnersSupportsTable = winnersSupportsTable
)

var (
	// AddWinnersKeyedOperatorFactsNarrowSQL aliases addWinnersKeyedOperatorFactsNarrowSQL for root proofs.
	AddWinnersKeyedOperatorFactsNarrowSQL = addWinnersKeyedOperatorFactsNarrowSQL
	// AdvisoryGroupWinnersQuery aliases advisoryGroupWinnersQuery for root proofs.
	AdvisoryGroupWinnersQuery = advisoryGroupWinnersQuery
	// ApplyWinnersFullChunkBodySQL aliases applyWinnersFullChunkBodySQL for root proofs.
	ApplyWinnersFullChunkBodySQL = applyWinnersFullChunkBodySQL
	// ApplyWinnersFullChunkSQL aliases applyWinnersFullChunkSQL for root proofs.
	ApplyWinnersFullChunkSQL = applyWinnersFullChunkSQL
	// ApplyWinnersKeyedSQL aliases applyWinnersKeyedSQL for root proofs.
	ApplyWinnersKeyedSQL = applyWinnersKeyedSQL
	// ApplyWinnersKeyedShardSQL aliases applyWinnersKeyedShardSQL for root proofs.
	ApplyWinnersKeyedShardSQL = applyWinnersKeyedShardSQL
	// ApplyWinnersKeyedTop1SQL aliases applyWinnersKeyedTop1SQL for root proofs.
	ApplyWinnersKeyedTop1SQL = applyWinnersKeyedTop1SQL
	// ApplyWinnersKeyedTop1ShardSQL aliases applyWinnersKeyedTop1ShardSQL for root proofs.
	ApplyWinnersKeyedTop1ShardSQL = applyWinnersKeyedTop1ShardSQL
	// BuildWinnersFullIdentsSQL aliases buildWinnersFullIdentsSQL for root proofs.
	BuildWinnersFullIdentsSQL = buildWinnersFullIdentsSQL
	// BuildWinnersKeyedActiveFactsNarrowSQL aliases buildWinnersKeyedActiveFactsNarrowSQL for root proofs.
	BuildWinnersKeyedActiveFactsNarrowSQL = buildWinnersKeyedActiveFactsNarrowSQL
	// BuildWinnersKeyedIdentsSQL aliases buildWinnersKeyedIdentsSQL for root proofs.
	BuildWinnersKeyedIdentsSQL = buildWinnersKeyedIdentsSQL
	// BuildWinnersKeyedNarrowKeyPresenceSQL aliases buildWinnersKeyedNarrowKeyPresenceSQL for root proofs.
	BuildWinnersKeyedNarrowKeyPresenceSQL = buildWinnersKeyedNarrowKeyPresenceSQL
	// BuildWinnersKeyedNarrowSQL aliases buildWinnersKeyedNarrowSQL for root proofs.
	BuildWinnersKeyedNarrowSQL = buildWinnersKeyedNarrowSQL
	// BuildWinnersKeyedScopeIdentsSQL aliases buildWinnersKeyedScopeIdentsSQL for root proofs.
	BuildWinnersKeyedScopeIdentsSQL = buildWinnersKeyedScopeIdentsSQL
	// CollapseWinnersStagingFactSQL aliases collapseWinnersStagingFactSQL for root proofs.
	CollapseWinnersStagingFactSQL = collapseWinnersStagingFactSQL
	// CollapseWinnersStagingScopeSQL aliases collapseWinnersStagingScopeSQL for root proofs.
	CollapseWinnersStagingScopeSQL = collapseWinnersStagingScopeSQL
	// CollapseWinnersStagingShardFactSQL aliases collapseWinnersStagingShardFactSQL for root proofs.
	CollapseWinnersStagingShardFactSQL = collapseWinnersStagingShardFactSQL
	// ConvertWinnersKeyedScopeRemainderSQL aliases convertWinnersKeyedScopeRemainderSQL for root proofs.
	ConvertWinnersKeyedScopeRemainderSQL = convertWinnersKeyedScopeRemainderSQL
	// ConvertWinnersKeyedScopeRemainderSelectSQL aliases convertWinnersKeyedScopeRemainderSelectSQL for root proofs.
	ConvertWinnersKeyedScopeRemainderSelectSQL = convertWinnersKeyedScopeRemainderSelectSQL
	// CountWinnersKeyedSettleSkippedNotInChunkSQL aliases countWinnersKeyedSettleSkippedNotInChunkSQL for root proofs.
	CountWinnersKeyedSettleSkippedNotInChunkSQL = countWinnersKeyedSettleSkippedNotInChunkSQL
	// CountWinnersKeyedSettleSkippedVersionMismatchSQL aliases countWinnersKeyedSettleSkippedVersionMismatchSQL for root proofs.
	CountWinnersKeyedSettleSkippedVersionMismatchSQL = countWinnersKeyedSettleSkippedVersionMismatchSQL
	// DeleteWinnersKeyedAllDirtySQL aliases deleteWinnersKeyedAllDirtySQL for root proofs.
	DeleteWinnersKeyedAllDirtySQL = deleteWinnersKeyedAllDirtySQL
	// DeleteWinnersKeyedAppliedDirtySQL aliases deleteWinnersKeyedAppliedDirtySQL for root proofs.
	DeleteWinnersKeyedAppliedDirtySQL = deleteWinnersKeyedAppliedDirtySQL
	// DrainWinnersDirtyLogForFullSQL aliases drainWinnersDirtyLogForFullSQL for root proofs.
	DrainWinnersDirtyLogForFullSQL = drainWinnersDirtyLogForFullSQL
	// DrainWinnersStagingForFullSQL aliases drainWinnersStagingForFullSQL for root proofs.
	DrainWinnersStagingForFullSQL = drainWinnersStagingForFullSQL
	// InsertWinnersFullChunkActiveFactsSQL aliases insertWinnersFullChunkActiveFactsSQL for root proofs.
	InsertWinnersFullChunkActiveFactsSQL = insertWinnersFullChunkActiveFactsSQL
	// InsertWinnersKeyedNarrowBatchSQL aliases insertWinnersKeyedNarrowBatchSQL for root proofs.
	InsertWinnersKeyedNarrowBatchSQL = insertWinnersKeyedNarrowBatchSQL
	// InsertWinnersKeyedNarrowPresenceFullChunkSQL aliases insertWinnersKeyedNarrowPresenceFullChunkSQL for root proofs.
	InsertWinnersKeyedNarrowPresenceFullChunkSQL = insertWinnersKeyedNarrowPresenceFullChunkSQL
	// InsertWinnersKeyedNarrowSupportsFullChunkSQL aliases insertWinnersKeyedNarrowSupportsFullChunkSQL for root proofs.
	InsertWinnersKeyedNarrowSupportsFullChunkSQL = insertWinnersKeyedNarrowSupportsFullChunkSQL
	// InsertWinnersKeyedTop1NarrowBatchSQL aliases insertWinnersKeyedTop1NarrowBatchSQL for root proofs.
	InsertWinnersKeyedTop1NarrowBatchSQL = insertWinnersKeyedTop1NarrowBatchSQL
	// ListActiveFindingCVEIDsQuery aliases listActiveFindingCVEIDsQuery for root proofs.
	ListActiveFindingCVEIDsQuery = listActiveFindingCVEIDsQuery
	// SelectWinnersDirtyLogStatsSQL aliases selectWinnersDirtyLogStatsSQL for root proofs.
	SelectWinnersDirtyLogStatsSQL = selectWinnersDirtyLogStatsSQL
	// SupplyChainImpactWinnerBodySQL aliases supplyChainImpactWinnerBodySQL for root proofs.
	SupplyChainImpactWinnerBodySQL = supplyChainImpactWinnerBodySQL
	// SupplyChainImpactWinnerSelectSQL aliases supplyChainImpactWinnerSelectSQL for root proofs.
	SupplyChainImpactWinnerSelectSQL = supplyChainImpactWinnerSelectSQL
	// WinnersKeyedSelectSQL aliases winnersKeyedSelectSQL for root proofs.
	WinnersKeyedSelectSQL = winnersKeyedSelectSQL
	// WinnersKeyedStreamBodySQL aliases winnersKeyedStreamBodySQL for root proofs.
	WinnersKeyedStreamBodySQL = winnersKeyedStreamBodySQL
	// WinnersKeyedTop1SelectSQL aliases winnersKeyedTop1SelectSQL for root proofs.
	WinnersKeyedTop1SelectSQL = winnersKeyedTop1SelectSQL
	// WinnersTop1NarrowProbeSelect aliases winnersTop1NarrowProbeSelect for root proofs.
	WinnersTop1NarrowProbeSelect = winnersTop1NarrowProbeSelect
)

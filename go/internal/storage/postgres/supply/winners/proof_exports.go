// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners

// Exported bindings for root storage/postgres live-Postgres proofs and
// staying root tests. All bindings are type, const, or var aliases to
// existing package declarations (zero new function declarations).

// FullSweepRequest exports winnersFullSweepRequest for root live-Postgres proofs.
type FullSweepRequest = winnersFullSweepRequest

// FullSweepStep exports winnersFullSweepStep for root live-Postgres proofs.
type FullSweepStep = winnersFullSweepStep

// FullSweepStep constants exported for root live-Postgres proofs.
const (
	// FullSweepStepNone aliases winnersFullSweepStepNone.
	FullSweepStepNone = winnersFullSweepStepNone
	// FullSweepStepStarted aliases winnersFullSweepStepStarted.
	FullSweepStepStarted = winnersFullSweepStepStarted
	// FullSweepStepBatch aliases winnersFullSweepStepBatch.
	FullSweepStepBatch = winnersFullSweepStepBatch
	// FullSweepStepFinished aliases winnersFullSweepStepFinished.
	FullSweepStepFinished = winnersFullSweepStepFinished
	// FullSweepStepLostRace aliases winnersFullSweepStepLostRace.
	FullSweepStepLostRace = winnersFullSweepStepLostRace
	// FullSweepStepPrefold aliases winnersFullSweepStepPrefold.
	FullSweepStepPrefold = winnersFullSweepStepPrefold
	// FullUnlessCurrent aliases winnersFullUnlessCurrent.
	FullUnlessCurrent = winnersFullUnlessCurrent
	// FullUnlessNewer aliases winnersFullUnlessNewer.
	FullUnlessNewer = winnersFullUnlessNewer
)

// Proof method expressions and hook pointer exported for root live-Postgres proofs.
var (
	// StepFullSweep exports SupplyChainImpactWinnersStore.stepWinnersFullSweep.
	StepFullSweep = SupplyChainImpactWinnersStore.stepWinnersFullSweep
	// ChunkBounds exports SupplyChainImpactWinnersStore.chunkBounds.
	ChunkBounds = SupplyChainImpactWinnersStore.chunkBounds
	// RunKeyedActiveFactsPhase exports SupplyChainImpactWinnersStore.runKeyedActiveFactsPhase.
	RunKeyedActiveFactsPhase = SupplyChainImpactWinnersStore.runKeyedActiveFactsPhase
	// WakeFullSweepAfterCommit exports SupplyChainImpactWinnersStore.wakeWinnersFullSweepAfterCommit.
	WakeFullSweepAfterCommit = SupplyChainImpactWinnersStore.wakeWinnersFullSweepAfterCommit
	// FullSweepBatchHook points to winnersFullSweepBatchHook for live halving proofs.
	FullSweepBatchHook = &winnersFullSweepBatchHook
	// CaptureTallyTotal exports winnersCaptureTally.total for root live-Postgres proofs.
	CaptureTallyTotal = winnersCaptureTally.total
	// FullGuardStopsOn exports winnersFullGuard.stopsOn for root unit proofs.
	FullGuardStopsOn = winnersFullGuard.stopsOn
	// ProtectedPolicyPins exports (*supplyChainImpactTx).protectedPolicyPins for root live proofs.
	ProtectedPolicyPins = (*supplyChainImpactTx).protectedPolicyPins
)

type (
	// WinnersCaptureTally aliases winnersCaptureTally for root proofs.
	WinnersCaptureTally = winnersCaptureTally
	// WinnersChunkBounds aliases winnersChunkBounds for root proofs.
	WinnersChunkBounds = winnersChunkBounds
	// WinnersKeyedChunkIdent aliases winnersKeyedChunkIdent for root proofs.
	WinnersKeyedChunkIdent = winnersKeyedChunkIdent
	// WinnersStagingCollapseOutcome aliases winnersStagingCollapseOutcome for root proofs.
	WinnersStagingCollapseOutcome = winnersStagingCollapseOutcome
)

const (
	// DefaultWinnersChunkMaxDirtyRows aliases defaultWinnersChunkMaxDirtyRows for root proofs.
	DefaultWinnersChunkMaxDirtyRows = defaultWinnersChunkMaxDirtyRows
	// DefaultWinnersStagingCollapseMaxRows aliases defaultWinnersStagingCollapseMaxRows for root proofs.
	DefaultWinnersStagingCollapseMaxRows = defaultWinnersStagingCollapseMaxRows
	// WinnersStagingCollapseWorkMem aliases winnersStagingCollapseWorkMem for root proofs.
	WinnersStagingCollapseWorkMem = winnersStagingCollapseWorkMem
	// WinnersStagingExactCountCap aliases winnersStagingExactCountCap for root proofs.
	WinnersStagingExactCountCap = winnersStagingExactCountCap
)

var (
	// AdmitWinnersDirtyWindow aliases admitWinnersDirtyWindow for root proofs.
	AdmitWinnersDirtyWindow = admitWinnersDirtyWindow
	// BuildWinnersKeyedChunk aliases buildWinnersKeyedChunk for root proofs.
	BuildWinnersKeyedChunk = buildWinnersKeyedChunk
	// BuildWinnersKeyedIdentsPhase aliases buildWinnersKeyedIdentsPhase for root proofs.
	BuildWinnersKeyedIdentsPhase = buildWinnersKeyedIdentsPhase
	// BuildWinnersKeyedIdentsPhaseShard aliases buildWinnersKeyedIdentsPhaseShard for root proofs.
	BuildWinnersKeyedIdentsPhaseShard = buildWinnersKeyedIdentsPhaseShard
	// ClaimSupplyChainImpactWinnersResweep aliases claimSupplyChainImpactWinnersResweep for root proofs.
	ClaimSupplyChainImpactWinnersResweep = claimSupplyChainImpactWinnersResweep
	// CollapseWinnersStaging aliases collapseWinnersStaging for root proofs.
	CollapseWinnersStaging = collapseWinnersStaging
	// CollapseWinnersStagingShardFact aliases collapseWinnersStagingShardFact for root proofs.
	CollapseWinnersStagingShardFact = collapseWinnersStagingShardFact
	// CountWinnersStagingResidual aliases countWinnersStagingResidual for root proofs.
	CountWinnersStagingResidual = countWinnersStagingResidual
	// FoldWinnersStagingRange aliases foldWinnersStagingRange for root proofs.
	FoldWinnersStagingRange = foldWinnersStagingRange
	// HorizonCandidate aliases horizonCandidate for root proofs.
	HorizonCandidate = horizonCandidate
	// ReadWinnersShardResidual aliases readWinnersShardResidual for root proofs.
	ReadWinnersShardResidual = readWinnersShardResidual
	// ReadWinnersStagingCollapseBound aliases readWinnersStagingCollapseBound for root proofs.
	ReadWinnersStagingCollapseBound = readWinnersStagingCollapseBound
	// ScanWinnersInt64 aliases scanWinnersInt64 for root proofs.
	ScanWinnersInt64 = scanWinnersInt64
	// ScanWinnersStagingRow aliases scanWinnersStagingRow for root proofs.
	ScanWinnersStagingRow = scanWinnersStagingRow
	// ScanWinnersStagingText aliases scanWinnersStagingText for root proofs.
	ScanWinnersStagingText = scanWinnersStagingText
	// ScanWinnersTime aliases scanWinnersTime for root proofs.
	ScanWinnersTime = scanWinnersTime
	// SelectWinnersRemainingMin aliases selectWinnersRemainingMin for root proofs.
	SelectWinnersRemainingMin = selectWinnersRemainingMin
	// SettleWinnersKeyedDirtyLog aliases settleWinnersKeyedDirtyLog for root proofs.
	SettleWinnersKeyedDirtyLog = settleWinnersKeyedDirtyLog
	// StagingUnionRemaining aliases stagingUnionRemaining for root proofs.
	StagingUnionRemaining = stagingUnionRemaining
	// StampWinnersWatermark aliases stampWinnersWatermark for root proofs.
	StampWinnersWatermark = stampWinnersWatermark
	// SupplyChainImpactWinnerConflictSet aliases supplyChainImpactWinnerConflictSet for root proofs.
	SupplyChainImpactWinnerConflictSet = supplyChainImpactWinnerConflictSet
	// SupplyChainImpactWinnerDataColumns aliases supplyChainImpactWinnerDataColumns for root proofs.
	SupplyChainImpactWinnerDataColumns = supplyChainImpactWinnerDataColumns
	// SupplyChainImpactWinnerRowExpr aliases supplyChainImpactWinnerRowExpr for root proofs.
	SupplyChainImpactWinnerRowExpr = supplyChainImpactWinnerRowExpr
	// SupplyChainImpactWinnersContractHash aliases supplyChainImpactWinnersContractHash for root proofs.
	SupplyChainImpactWinnersContractHash = supplyChainImpactWinnersContractHash
	// WinnersDetoastFactLateral aliases winnersDetoastFactLateral for root proofs.
	WinnersDetoastFactLateral = winnersDetoastFactLateral
	// WinnersDetoastFields aliases winnersDetoastFields for root proofs.
	WinnersDetoastFields = winnersDetoastFields
	// WinnersKeyedTop1Statements aliases winnersKeyedTop1Statements for root proofs.
	WinnersKeyedTop1Statements = winnersKeyedTop1Statements
	// WinnersWriteConflictClass aliases winnersWriteConflictClass for root proofs.
	WinnersWriteConflictClass = winnersWriteConflictClass
)

// WinnersProofDataColumns aliases supplyChainImpactWinnerDataColumns for root proofs.
var WinnersProofDataColumns = supplyChainImpactWinnerDataColumns

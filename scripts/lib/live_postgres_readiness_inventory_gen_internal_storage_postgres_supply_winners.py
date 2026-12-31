#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/supply/winners (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate/live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/supply/winners": {
        "go/internal/storage/postgres/supply/winners/enrichment_carry_11466_live_test.go": (
            "TestSupplyChainImpactWinnersEnrichmentCarry11466Live",
            "TestSupplyChainImpactWinnersEnrichmentCarryConcurrent11466Live",
        ),
        "go/internal/storage/postgres/supply/winners/supply_chain_impact_advisory_group_live_test.go": (
            "TestAdvisoryGroupWinnersQualifyingLive",
        ),
        "go/internal/storage/postgres/supply/winners/supply_chain_impact_disengaged_build_live_test.go": (
            "TestAuthorizedImpactLoaderDisengagedBuildsAdvisoryFindingLive",
        ),
        "go/internal/storage/postgres/supply/winners/supply_chain_impact_go_evidence_lock_live_test.go": (
            "TestGoEvidenceFenceBetweenLoadAndWriteAbortsThePassLive",
            "TestGoEvidenceFenceWaitsForAPassHoldingTheSharedLockLive",
            "TestGoEvidencePassSpendingThreeSecondsInItsWritesLosesToAFenceLive",
            "TestGoEvidenceSecondPassQueuesBehindAWaitingFenceLive",
        ),
        "go/internal/storage/postgres/supply/winners/supply_chain_impact_go_evidence_lock_marker_live_test.go": (
            "TestFootprintViolationNamesTheSeededFootprints",
            "TestGoEvidenceRealHandlerPassFootprintLive",
            "TestGoEvidenceFenceQueuesBehindPassPausedBeforeItsMarkerLive",
            "TestGoEvidenceMarkerWaitsBehindAFenceStyleReopenLive",
            "TestGoEvidenceMarkerWaitsBehindATableLockWithoutDeadlockLive",
            "TestGoEvidenceMarkerRowHeldThreeSecondsFenceTimesOutLive",
        ),
        "go/internal/storage/postgres/supply/winners/supply_chain_impact_go_evidence_lock_protected_live_test.go": (
            "TestGoEvidenceProtectedPassAndFenceNeverDeadlockLive",
        ),
        "go/internal/storage/postgres/supply/winners/supply_chain_impact_go_evidence_lock_race_live_test.go": (
            "TestGoEvidenceFenceReopensAnInFlightPassWithoutDeadlockLive",
            "TestGoEvidenceAckCommitsWhilePassHoldsTheSharedLockLive",
            "TestGoEvidenceMultiRepositoryPassWithParallelFencesLive",
            "TestGoEvidenceRecheckCoversExactlyTheLoadedPairsLive",
            "TestGoEvidenceFreeInterleavingLeavesNoStaleVerdictLive",
        ),
        "go/internal/storage/postgres/supply/winners/supply_chain_impact_go_evidence_lock_suppression_live_test.go": (
            "TestGoEvidenceSuppressionPassAndFenceNeverDeadlockLive",
            "TestGoEvidenceSuppressionCandidateReadIgnoresATableLockLive",
        ),
        "go/internal/storage/postgres/supply/winners/supply_chain_impact_hotkey_staging_shim_live_test.go": (
            "TestSupplyChainImpactWinnersHotkeyStagingShimLive",
        ),
        "go/internal/storage/postgres/supply/winners/supply_chain_impact_keyed_settle_skip_live_test.go": (
            "TestSupplyChainImpactWinnersKeyedSettleSkipSplitLive",
            "TestSupplyChainImpactWinnersSettleSkipCountsAreReadOnlyLive",
        ),
        "go/internal/storage/postgres/supply/winners/supply_chain_impact_landing_distinct_total_cost_live_test.go": (
            "TestSupplyChainImpactWinnersLandingDistinctTotalCostLive",
        ),
        "go/internal/storage/postgres/supply/winners/supply_chain_impact_landing_multibatch_interleave_live_test.go": (
            "TestSupplyChainImpactWinnersLandingMultibatchInterleaveLive",
        ),
        "go/internal/storage/postgres/supply/winners/supply_chain_impact_protected_static_publish_live_test.go": (
            "TestSupplyChainImpactProtectedStaticPublishLive",
            "TestSupplyChainImpactProtectedPublishCapturesWinnersDirtyKeysLive",
        ),
        "go/internal/storage/postgres/supply/winners/supply_chain_impact_sbom_product_convergence_live_test.go": (
            "TestNVDToSBOMReverseArrivalEndToEndLive",
            "TestNVDToSBOMConcurrentContentionAndContinuationLive",
        ),
        "go/internal/storage/postgres/supply/winners/supply_chain_impact_staging_collapse_live_test.go": (
            "TestSupplyChainImpactWinnersStagingCollapseConservationLive",
            "TestSupplyChainImpactWinnersStagingCollapseDeletesExactlyOneRowLive",
            "TestSupplyChainImpactWinnersStagingReMarkSurvivesInflightSettleLive",
            "TestSupplyChainImpactWinnersStagingCollapseSplitKeepsStagingUnionHorizonLive",
            "TestSupplyChainImpactWinnersStagingInterleaveDeadlockFreeLive",
            "TestSupplyChainImpactWinnersStagingCollapseWorstPartitionCostLive",
            "TestSupplyChainImpactWinnersStagingCollapseExplainPinsKeyOrderLive",
        ),
        "go/internal/storage/postgres/supply/winners/supply_chain_impact_staging_late_seq_live_test.go": (
            "TestSupplyChainImpactWinnersStagingLateSeqSurvivesRangedCollapseLive",
        ),
        "go/internal/storage/postgres/supply/winners/supply_chain_impact_staging_plan_live_test.go": (
            "TestSupplyChainImpactWinnersStagingStatementsAvoidSeqScanLive",
        ),
        "go/internal/storage/postgres/supply/winners/supply_chain_impact_staging_work_mem_live_test.go": (
            "TestSupplyChainImpactWinnersStagingCollapseWorkMemScopedLive",
        ),
        "go/internal/storage/postgres/supply/winners/supply_chain_impact_writer_txn_replay_live_test.go": (
            "TestSupplyChainImpactWinnersResweepClaimIsCrossBackendLive",
            "TestSupplyChainImpactWinnersWriterTxnReplayLive",
        ),
    },
}

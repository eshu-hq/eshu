#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/ingestion (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate-live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/ingestion": {
        "go/internal/storage/postgres/ingestion/claim_fence_live_test.go": (
            "TestClaimPlaneFenceRefusesReclaimedStaleWriterLive",
            "TestClaimPlaneFenceDeadlineRollsBackLive",
            "TestClaimPlaneFenceStaleRepinCancelsCommitLive",
            "TestClaimPlaneFenceReplayAndCrossItemLive",
            "TestClaimPlaneFenceHungRepinDoesNotHoldADurableCommitLive",
        ),
        "go/internal/storage/postgres/ingestion/claim_fence_race_live_test.go": (
            "TestClaimPlaneFenceConcurrentWritersAckAndMaintenanceLive",
        ),
        "go/internal/storage/postgres/ingestion/correlation_fingerprint_concurrency_reopen_live_test.go": (
            "TestDeployableUnitReopenFingerprintConcurrentPassesLive",
            "TestDeployableUnitReopenFingerprintWriteRacesReclaimLive",
            "TestDeployableUnitReopenFingerprintWriteRacesRetentionLive",
        ),
        "go/internal/storage/postgres/ingestion/correlation_fingerprint_differential_reopen_live_test.go": (
            "TestDeployableUnitReopenFingerprintDifferentialLive",
            "TestDeployableUnitReopenFingerprintZeroCandidateLive",
            "TestDeployableUnitReopenFingerprintGatesTargetedPassLive",
        ),
        "go/internal/storage/postgres/ingestion/correlation_fingerprint_interleave_reopen_live_test.go": (
            "TestDeployableUnitReopenFingerprintInterleavePassVsClaimVsAckVsWriteLive",
        ),
        "go/internal/storage/postgres/ingestion/correlation_fingerprint_reopen_live_test.go": (
            "TestDeployableUnitReopenFingerprintGateLive",
            "TestDeployableUnitReopenFingerprintKeepsReadSnapshotLive",
        ),
        "go/internal/storage/postgres/ingestion/correlation_fingerprint_write_reopen_live_test.go": (
            "TestDeployableUnitReopenFingerprintWriteIsClaimFencedLive",
            "TestDeployableUnitReopenFingerprintWriteIsMonotonicLive",
            "TestDeployableUnitReopenFingerprintCascadesWithWorkItemLive",
        ),
        "go/internal/storage/postgres/ingestion/deferred_maintenance_barrier_two_shard_live_test.go": (
            "TestDeferredMaintenanceBarrierTwoShardCompletionLive",
        ),
        "go/internal/storage/postgres/ingestion/fact_id_owner_refusal_live_test.go": (
            "TestCommitScopeGenerationRefusesFactIDOwnerConflictLive",
        ),
        "go/internal/storage/postgres/ingestion/fanin_unchanged_partition_live_test.go": (
            "TestWholePassFanInSkipsUnchangedMemoHitPartitionsLive",
            "TestWholePassFanInRepublishesUnchangedPartitionMissingPhaseRowLive",
            "TestWholePassFanInKeepsTargetedBaselineOnActiveMemoLive",
        ),
        "go/internal/storage/postgres/ingestion/flux_evidence_identity_live_test.go": (
            "TestIngestionStoreCommitScopeGenerationPersistsFluxEvidenceNatively",
            "TestFluxEvidenceMixedGenerationLegacyAndCurrentCoexist",
        ),
        "go/internal/storage/postgres/ingestion/generation_freshness_reproject_live_test.go": (
            "TestStampActiveGenerationLifecycleLive",
            "TestPreparseIdentityStampsAndActiveStateLive",
            "TestCheapReprojectLifecycleLive",
            "TestCheapReprojectRacesLive",
            "TestPreparseIdentityDroppedByTheStreamLive",
            "TestStreamDroppedGenerationHealsLive",
            "TestIdentitylessStreamDropIsMarkedLive",
        ),
        "go/internal/storage/postgres/ingestion/inflight_replay_reopen_live_test.go": (
            "TestMaintenanceReopenInFlightReplayLive",
        ),
        "go/internal/storage/postgres/ingestion/owed_f2_interleave_reopen_live_test.go": (
            "TestMaintenanceReopenOwedInsertThenDeleteVersusSiteALive",
            "TestMaintenanceReopenOwedDeleteThenInsertDeadlocksLive",
            "TestMaintenanceReopenOwedDoNothingTakesNoLockOnCommittedRowLive",
            "TestMaintenanceReopenOwedSiteBBatchesSameKeysConvergeLive",
        ),
        "go/internal/storage/postgres/ingestion/owed_f2_reopen_live_test.go": (
            "TestMaintenanceReopenF2FailedReopenTxLive",
        ),
        "go/internal/storage/postgres/ingestion/owed_reopen_live_test.go": (
            "TestMaintenanceReopenOwedMultiPassLive",
            "TestMaintenanceReopenOwedInsertSkipsDeletedGenerationLive",
            "TestMaintenanceReopenOwedConcurrentPassesConvergeLive",
        ),
        "go/internal/storage/postgres/ingestion/owed_targeted_interleave_reopen_live_test.go": (
            "TestMaintenanceReopenOwedTargetedVersusWholeInterleaveLive",
            "TestTargetedReopenLocksInWholeWaveOrderLive",
            "TestReopenCorrelationLocksInWorkItemIDOrderLive",
        ),
        "go/internal/storage/postgres/ingestion/repository_retirements_derived_explain_live_test.go": (
            "TestRetirementDerivedStatementPlansLive",
        ),
        "go/internal/storage/postgres/ingestion/repository_retirements_derived_live_test.go": (
            "TestRetirementRetiresDerivedScopeLive",
            "TestRetirementDerivedScopeCapturesWinnersDirtyLive",
            "TestRetirementFenceBudgetAttributesDerivedScopeLive",
            "TestRetirementCaptureIncludesDerivedScopeLive",
        ),
        "go/internal/storage/postgres/ingestion/repository_retirements_derived_race_live_test.go": (
            "TestRetirementRefusesLateDerivedCommitLive",
            "TestRetirementWaitsForInFlightFirstDerivedCommitLive",
            "TestRetirementPurgeBusyWhileAckHoldsDerivedScopeLive",
            "TestRetirementFenceWaitsForLiveDerivedProjectorLeaseLive",
            "TestRetirementRefusesStaleDerivedAckAfterFenceLive",
            "TestRetirementDerivedScopeFenceAndPurgeAreIdempotentLive",
            "TestDerivedCommitAndMaintenanceLeaderDoNotDeadlockLive",
        ),
        "go/internal/storage/postgres/ingestion/successor_guard_chain_live_test.go": (
            "TestGuardAnchorsChainedDeltaAtUnionBaseLive",
            "TestGuardStoresSmallChainedDeltaLive",
        ),
        "go/internal/storage/postgres/ingestion/successor_guard_recheck_plan_live_test.go": (
            "TestGuardRecheckReadPlansLive",
        ),
        "go/internal/storage/postgres/ingestion/successor_guard_sizing_live_test.go": (
            "TestGuardStoresForcedFullOverReducerHeavyPriorLive",
            "TestGuardRefusesSharplyShrunkenFullOverReducerHeavyPriorLive",
            "TestGuardStoresSmallDeltaOverLargePriorLive",
            "TestGuardRefusesMassDeleteDeltaLive",
            "TestGuardStoresRenameDeltaLive",
            "TestGuardStoresDeltaDeletingNeverIndexedPathsLive",
            "TestGuardStoresDeltaWithMissingBaseLive",
            "TestGuardSizesDeltaWithoutRepositoryFactAsFullLive",
            "TestGuardRefusesSharpShrinkFullWhileChainedDeltaPendingLive",
            "TestGuardStoresHalfSizeFullWhileChainedDeltaPendingLive",
            "TestGuardSizesAgainstLargerPendingFullLive",
            "TestGuardRefusesStepwiseShrinkThroughPendingFullLive",
        ),
        "go/internal/storage/postgres/ingestion/successor_guard_window_live_test.go": (
            "TestGuardRecheckRefusesAfterACommitInTheWindowLive",
            "TestGuardRecheckStoresAHalfSizeFullAfterTheResizeLive",
            "TestGuardRecheckResizesAfterAnAckInTheWindowLive",
            "TestGuardRecheckUnchangedScopeReadsOnceLive",
            "TestGuardRecheckScopeRowBlocksCommitAndAckLive",
        ),
        "go/internal/storage/postgres/ingestion/unchanged_state_live_test.go": (
            "TestIngestionStoreCommitClaimedUnchangedStateLive",
        ),
        "go/internal/storage/postgres/ingestion/vulnerability_successor_live_test.go": (
            "TestVulnerabilityUnchangedHintSkipsAndDriftCommitsLive",
            "TestVulnerabilityTrustedShrinkPassesAndUntrustedIsRefusedLive",
            "TestVulnerabilityRefusedCommitKeepsTheLastSuccessLive",
            "TestVulnerabilityRepeatedRefusalsHoldScopeStaleLive",
            "TestVulnerabilityConcurrentCommitsSerializeOnTheScopeRowLive",
        ),
    },
}

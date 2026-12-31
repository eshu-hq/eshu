#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/workflow/control (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate/live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/workflow/control": {
        "go/internal/storage/postgres/workflow/control/claim_depth_live_test.go": (
            "TestWorkflowClaimDepthEightClaimersDrainExactlyOnce",
            "TestWorkflowClaimDepthFairRotationServesSmallKeysEarly",
            "TestClaimDepthAnalysisHelpers",
        ),
        "go/internal/storage/postgres/workflow/control/claim_forced_serial_live_test.go": (
            "TestWorkflowClaimPacingForcedSerialTripsOverlapGate",
        ),
        "go/internal/storage/postgres/workflow/control/claim_order_plan_live_test.go": (
            "TestWorkflowClaimCandidateUsesFairClaimIndex",
        ),
        "go/internal/storage/postgres/workflow/control/claim_pacing_depth_live_test.go": (
            "TestWorkflowClaimPacingRecordsDepthPendingGauge",
        ),
        "go/internal/storage/postgres/workflow/control/claim_pacing_failure_live_test.go": (
            "TestWorkflowClaimPacingFailsOpenOnLatchQueryFailure",
            "TestWorkflowClaimPacingFailsOpenOnLatchAdvanceFailure",
            "TestWorkflowClaimPacingStuckHoldsMidBandAndReleasesBelowWatermark",
            "TestWorkflowClaimPacingStuckEmitsOperatorSignals",
        ),
        "go/internal/storage/postgres/workflow/control/claim_pacing_live_test.go": (
            "TestWorkflowClaimPacingEngagesOnDomainDepth",
            "TestWorkflowClaimPacingHysteresisRelease",
            "TestWorkflowClaimPacingFailsOpenOnDepthQueryFailure",
            "TestWorkflowClaimPacingStuckSignal",
            "TestWorkflowClaimPacingGlobalCeiling",
            "TestWorkflowClaimPacingIdleDrainHoldsGrantOverlap",
            "TestWorkflowClaimPacingEngagedDrainCompletesExactlyOnce",
            "TestWorkflowClaimPacingSwitchPreservesEngagedAt",
            "TestWorkflowClaimPacingDepthCacheReuse",
        ),
        "go/internal/storage/postgres/workflow/control/claim_stats_concurrency_live_test.go": (
            "TestWorkflowStatsAnalyzeDuringClaims",
        ),
        "go/internal/storage/postgres/workflow/control/claim_stats_live_test.go": (
            "TestWorkflowClaimColdTableTheory",
            "TestWorkflowClaimFirstClaimAfterBulkAdmission",
            "TestWorkflowClaimFirstClaimAfterBulkAdmissionOntoStatlessTable",
        ),
        "go/internal/storage/postgres/workflow/control/collector_instance_projection_matrix_live_test.go": (
            "TestCollectorInstanceProjectionOldWriterMatrixAndRepairLive",
            "TestCollectorInstanceProjectionRepairCompareAndSetRaceLive",
        ),
        "go/internal/storage/postgres/workflow/control/expire_stale_runs_live_test.go": (
            "TestExpireStaleRunsLiveHappyPath",
            "TestExpireStaleRunsLiveIdempotent",
            "TestExpireStaleRunsLiveClaimRace",
            "TestExpireStaleRunsLiveGuardRelease",
        ),
        "go/internal/storage/postgres/workflow/control/expire_stale_runs_plan_live_test.go": (
            "TestExpireStaleOpenRunsPlanStaysIndexServed",
        ),
        "go/internal/storage/postgres/workflow/control/fair_claim_live_test.go": (
            "TestWorkflowFairClaimLotteryMatchesSimulatedDraw",
            "TestWorkflowFairClaimPriorityPrecedesRotation",
            "TestWorkflowFairnessKeyDepthsReportsTopKeysAndDistinctCount",
            "TestWorkflowClaimDepthStaggeredStartHoldsGates",
        ),
        "go/internal/storage/postgres/workflow/control/nvd_baseline_plan_admission_live_test.go": (
            "TestWorkflowControlBaselinePlansLive",
        ),
        "go/internal/storage/postgres/workflow/control/nvd_baseline_plan_locking_live_test.go": (
            "TestWorkflowControlBaselinePlansLockingLive",
        ),
        "go/internal/storage/postgres/workflow/control/pacing_latch_interleave_live_test.go": (
            "TestPacingLatchEngageReleaseInterleavingLive",
        ),
        "go/internal/storage/postgres/workflow/control/pacing_latch_race_live_test.go": (
            "TestSourceBackpressureLatchRaceCountsOneTransitionLive",
            "TestWorkflowClaimPacingLatchRaceCountsOneTransitionLive",
        ),
        "go/internal/storage/postgres/workflow/control/quota_live_test.go": (
            "TestClaimQuotaOverBudgetThrottlesOnIdleSystem",
            "TestClaimQuotaRacingReplicasCannotOvershoot",
            "TestClaimQuotaStateSurvivesCoordinatorRestart",
            "TestClaimQuotaUnreadableFallsBackToFloorRate",
        ),
        "go/internal/storage/postgres/workflow/control/quota_partition_live_test.go": (
            "TestClaimQuotaScopesPartitionBudget",
        ),
        "go/internal/storage/postgres/workflow/control/quota_plan_live_test.go": (
            "TestClaimQuotaGatedPlanStaysIndexServed",
        ),
        "go/internal/storage/postgres/workflow/control/retire_unclaimed_live_test.go": (
            "TestRetireUnclaimedLiveHappyPath",
            "TestRetireUnclaimedLiveIdempotent",
            "TestRetireUnclaimedLiveGateRefusals",
            "TestRetireUnclaimedLiveClaimRace",
            "TestRetireUnclaimedLiveHeldRow",
            "TestRetireUnclaimedLiveReconcileClosesRun",
            "TestRetireUnclaimedLiveGuardRelease",
            "TestRetireUnclaimedLiveRecheckAfterReactivation",
        ),
        "go/internal/storage/postgres/workflow/control/run_reconciliation_factless_live_test.go": (
            "TestWorkflowControlStoreIntegrationReconcileConvergesFactlessClaim",
            "TestWorkflowControlStoreIntegrationReconcileHoldsFactCommittedClaim",
        ),
        "go/internal/storage/postgres/workflow/control/run_reconciliation_terminal_siblings_live_test.go": (
            "TestTerminalSiblingsStayOpenThroughReconcileGuardAndClaimLive",
            "TestTerminalSiblingsEveryPathBackToPendingKeepsRunOpenLive",
            "TestTerminalSiblingsFailedRunItemsStayFrozenLive",
            "TestTerminalSiblingsNoDuplicateUnderConcurrentLifecycleLive",
        ),
        "go/internal/storage/postgres/workflow/control/scanner_admission_atomicity_live_test.go": (
            "TestScannerAdmissionRejectsConflictingDuplicateSourceLive",
        ),
        "go/internal/storage/postgres/workflow/control/scanner_discovery_scale_live_test.go": (
            "TestScannerDiscoveryScaleShapeLive",
        ),
        "go/internal/storage/postgres/workflow/control/scanner_targets_live_test.go": (
            "TestScannerImageTargetAdmissionAndCompletionLive",
            "TestScannerPublicOnlyBaselineRefusesNonPublicSchemaLive",
            "TestScannerProtectedApiIgnoresTempShadowLive",
            "TestScannerImageTargetConcurrentCrossInstanceAdmissionLive",
        ),
        "go/internal/storage/postgres/workflow/control/scanner_targets_tenant_live_test.go": (
            "TestScannerImageTargetHostedBoundaryAndGrantRevocationLive",
        ),
    },
}

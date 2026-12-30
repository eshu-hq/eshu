#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/queue/reducer (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate-live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/queue/reducer": {
        "go/internal/storage/postgres/queue/reducer/active_indexes_11941_live_test.go": (
            "TestReducerQueueActiveIndexes11941Live",
        ),
        "go/internal/storage/postgres/queue/reducer/advisory_coalescing_live_test.go": (
            "TestAdvisoryCoalescingLifecycleLive",
            "TestAdvisoryCoalescingTerminalReopenLive",
        ),
        "go/internal/storage/postgres/queue/reducer/audit_repark_live_test.go": (
            "TestWaitingAuditReparkCommitsBeforeReconcileLive",
            "TestWaitingAuditReconcileSkipsUncommittedReparkLive",
            "TestWaitingAuditReparkDuringReconcileDeleteLive",
        ),
        "go/internal/storage/postgres/queue/reducer/backstop_claim_live_test.go": (
            "TestWaitingBackstopClaimCounterLive",
        ),
        "go/internal/storage/postgres/queue/reducer/batch_ack_reclaim_live_test.go": (
            "TestReducerQueueAckBatchFencesSupersededClaimLive",
            "TestReducerQueueExpiryInterleaveLive",
        ),
        "go/internal/storage/postgres/queue/reducer/batch_gate_priority_live_test.go": (
            "TestClaimBatchGatePriorityBoostsDrainingGenerationLive",
            "TestClaimBatchGatePriorityCapsAtOneBoostedRowLive",
            "TestClaimBatchGatePriorityExpiresOnDrainLive",
            "TestClaimBatchGatePriorityIgnoresSupersededGenerationLive",
            "TestClaimBatchGatePriorityBoostsOlderBaselineWindowLive",
            "TestClaimBatchGatePriorityIgnoresCompletedYearLive",
        ),
        "go/internal/storage/postgres/queue/reducer/batch_gate_undrained_set_live_test.go": (
            "TestClaimGateAndCheckpointNameTheSameUndrainedSetLive",
        ),
        "go/internal/storage/postgres/queue/reducer/batch_rank_once_diff_live_test.go": (
            "TestClaimBatchRankOnceRewriteMatchesPreRewriteCandidateSetAndOrder",
            "TestClaimBatchPrioritizesDeploymentMappingOverPlatformGraphConsumersLive",
        ),
        "go/internal/storage/postgres/queue/reducer/batch_scan_cleanup_live_test.go": (
            "TestClaimBatchScanCleanupShape",
            "TestReducerClaimReadinessDomainsAreUniquePerDomain",
            "TestClaimBatchScanCleanupMatchesPreChangeLive",
            "TestClaimBatchScanCleanupExplainLive",
        ),
        "go/internal/storage/postgres/queue/reducer/batch_single_detoast_live_test.go": (
            "TestClaimBatchSingleDetoastShape",
            "TestClaimBatchSingleDetoastDeriveGuard",
            "TestClaimBatchSingleDetoastMatchesPreChangeLive",
            "TestClaimBatchSingleDetoastExplainLive",
        ),
        "go/internal/storage/postgres/queue/reducer/batch_sort_collapse_live_test.go": (
            "TestClaimBatchSortCollapseShape",
            "TestClaimBatchSortCollapseMatchesPreChangeLive",
            "TestClaimBatchSortCollapseExplainLive",
        ),
        "go/internal/storage/postgres/queue/reducer/batch_source_heads_live_test.go": (
            "TestClaimBatchSourceHeadsSkipsShadowedAndFencedRepresentativesLive",
            "TestClaimBatchSourceHeadsConcurrentContentionLive",
        ),
        "go/internal/storage/postgres/queue/reducer/batch_wide_fail_live_test.go": (
            "TestFailBatchWideBlockingSetParksCleanlyLive",
            "TestFailBatchScaledAllWideParksCleanlyLive",
        ),
        "go/internal/storage/postgres/queue/reducer/bounded_shutdown_live_test.go": (
            "TestBoundedShutdownReleaseFreezesBudgetLive",
            "TestBoundedShutdownReleaseCapFlipsLive",
            "TestUnboundedShutdownReleaseStillCountsLive",
            "TestBoundedShutdownReleaseCoexistsWithReplayLive",
            "TestBoundedShutdownReleaseCoexistsWithFlaggedReplayLive",
            "TestBoundedShutdownFlaggedTerminalFlipReopensLive",
        ),
        "go/internal/storage/postgres/queue/reducer/code_call_delta_scope_live_test.go": (
            "TestCodeCallDeltaScopeUnusableDeadLettersOnFirstAttemptLive",
        ),
        "go/internal/storage/postgres/queue/reducer/conflict_claim_proof_live_test.go": (
            "TestReducerClaimFencesConcurrentClaimersOnSharedConflictKey",
            "TestReducerClaimAllowsConcurrentClaimersOnDisjointConflictKeys",
            "TestReducerClaimFencedSiblingBecomesClaimableAfterAck",
        ),
        "go/internal/storage/postgres/queue/reducer/digest_replay_11619_live_test.go": (
            "Test11619DigestFencedReplayQuietsUnchangedRerun",
            "Test11619DigestFencedReplayConcurrentRerunsStayQuiet",
        ),
        "go/internal/storage/postgres/queue/reducer/domain_fairness_live_test.go": (
            "TestClaimBatchDoesNotStarveNewerDomainsBehindOlderBacklog",
            "TestClaimBatchFairnessRankExcludesNonClaimableRows",
        ),
        "go/internal/storage/postgres/queue/reducer/fail_park_atomic_live_test.go": (
            "TestReducerQueueFailParkIsAtomicAgainstPostgres",
        ),
        "go/internal/storage/postgres/queue/reducer/fail_park_deadlock_retry_live_test.go": (
            "TestReducerQueueFailParkDeadlockRetryLive",
        ),
        "go/internal/storage/postgres/queue/reducer/fail_park_lockorder_live_test.go": (
            "TestReducerQueueFailParkActivationLockOrderLive",
            "TestReducerQueueFailParkBackendKilledMidTransactionLive",
            "TestReducerQueueFailParkLatencyLive",
        ),
        "go/internal/storage/postgres/queue/reducer/fanout_origin_strip_live_test.go": (
            "TestFlaggedRetryStripsFanoutOriginLive",
            "TestUnflaggedRetryKeepsFanoutOriginLive",
            "TestNonSCIRetryPayloadByteIdenticalLive",
            "TestFlaggedRetryConcurrentFlagRaceLive",
            "TestFlaggedRetryClaimRunsFullPassLive",
            "TestFailRetryExplainNoPlanRegressionLive",
        ),
        "go/internal/storage/postgres/queue/reducer/flagged_fail_live_test.go": (
            "TestFlaggedFailSafeClassReopensLive",
            "TestFlaggedFailUnsafeClassPreservesLive",
            "TestFlaggedFailEmptyClassReopensLive",
            "TestFlaggedFailOrderIndependenceLive",
            "TestFlaggedFailConcurrentFlagRaceLive",
            "TestFlaggedDeadLetterReplayConsumesFlagLive",
        ),
        "go/internal/storage/postgres/queue/reducer/heartbeat_startup_window_live_test.go": (
            "TestReducerServiceClosesLeaseExpiryStartupWindowAgainstPostgres",
        ),
        "go/internal/storage/postgres/queue/reducer/producer_refinalize_live_test.go": (
            "TestOwnGateWaitsThroughRefinalizeReResolutionLive",
        ),
        "go/internal/storage/postgres/queue/reducer/producer_terminal_live_test.go": (
            "TestOwnGateProducerDeadLetteredConsumerDeadLettersLive",
            "TestOwnGateProducerRetryingConsumerKeepsDeferringLive",
        ),
        "go/internal/storage/postgres/queue/reducer/replay_baseline_live_test.go": (
            "TestReducerReplayBaselineLiveCycle",
        ),
        "go/internal/storage/postgres/queue/reducer/retouch_live_test.go": (
            "TestReducerQueueRetouchLive",
        ),
        "go/internal/storage/postgres/queue/reducer/security_alert_impact_wait_concurrent_live_test.go": (
            "TestReducerContentionGateSecurityAlertReconciliationImpactFenceUnderContention",
        ),
        "go/internal/storage/postgres/queue/reducer/security_alert_impact_wait_live_test.go": (
            "TestReducerContentionGateSecurityAlertReconciliationImpactFenceKeepsItsAttemptBudget",
            "TestReducerContentionGateSecurityAlertReconciliationGivesUpVisiblyWithoutAFence",
        ),
        "go/internal/storage/postgres/queue/reducer/security_alert_settled_skip_live_test.go": (
            "TestReducerContentionGateSecurityAlertReconciliationSettledSkipsTheWait",
            "TestReducerContentionGateSecurityAlertReconciliationLateProducerKeepsItsWait",
        ),
        "go/internal/storage/postgres/queue/reducer/service_catalog_runtime_bound_live_test.go": (
            "TestReducerContentionGateServiceCatalogRuntimeFenceBoundsOnProducerNotCatalogAge",
            "TestReducerContentionGateServiceCatalogRuntimeFenceDefersWhileProducerIsWorked",
            "TestReducerContentionGateServiceCatalogRuntimeFenceConvergesAtTheElapsedBound",
            "TestReducerContentionGateServiceCatalogRuntimeFenceDefersWhileProducerLeaseIsLive",
            "TestReducerContentionGateServiceCatalogRuntimeFenceReopenedProducerWaits",
        ),
        "go/internal/storage/postgres/queue/reducer/service_catalog_runtime_interleave_live_test.go": (
            "TestReducerContentionGateServiceCatalogRuntimeFenceProducerCompletesMidCheck",
            "TestReducerContentionGateServiceCatalogRuntimeFenceConcurrentWorkers",
        ),
        "go/internal/storage/postgres/queue/reducer/service_catalog_runtime_readiness_live_test.go": (
            "TestReducerContentionGateServiceCatalogRuntimeFenceKeepsItsAttemptBudget",
        ),
        "go/internal/storage/postgres/queue/reducer/service_catalog_runtime_retrigger_batch_live_test.go": (
            "TestReducerContentionGateServiceCatalogRetriggerBatchAckAndTelemetry",
        ),
        "go/internal/storage/postgres/queue/reducer/service_catalog_runtime_retrigger_fence_live_test.go": (
            "TestReducerContentionGateServiceCatalogFenceWaitsOnRunsOnIntent",
            "TestReducerContentionGateServiceCatalogConcurrentAcksReopenOnce",
        ),
        "go/internal/storage/postgres/queue/reducer/service_catalog_runtime_retrigger_live_test.go": (
            "TestReducerContentionGateServiceCatalogRetriggerRepairsNoProducerGeneration",
            "TestReducerContentionGateServiceCatalogRetriggerFlagsClaimedRow",
            "TestReducerContentionGateServiceCatalogRetriggerFlagsFirstRunWithoutDecisions",
        ),
        "go/internal/storage/postgres/queue/reducer/service_catalog_runtime_retrigger_window_live_test.go": (
            "TestReducerContentionGateServiceCatalogRetriggerFlagsRunThatNewlyNamesRepo",
        ),
        "go/internal/storage/postgres/queue/reducer/unstamped_redrive_10972_live_test.go": (
            "Test10972UnstampedRedriveLive",
        ),
        "go/internal/storage/postgres/queue/reducer/wake_locality_live_test.go": (
            "TestProducerTerminalWakeForeignImpactAckLeavesReconciliationParkedLive",
            "TestProducerTerminalWakeCatalogRuntimeCrossScopeLive",
            "TestProducerTerminalWakeCatalogRuntimeSeededSameScopeLosesWakeLive",
        ),
        "go/internal/storage/postgres/queue/reducer/wake_locality_matrix_live_test.go": (
            "TestProducerTerminalWakeLocalityParkAfterAckRaceLive",
            "TestProducerTerminalWakeLocalityDuplicateAckLive",
            "TestProducerTerminalWakeLocalityAuditReopensMissedWakeLive",
            "TestProducerTerminalWakeLocalityMixedAckBatchLive",
            "TestProducerTerminalWakeLocalitySupersededGenerationLive",
        ),
    },
}

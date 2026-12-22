#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate-live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres": {
        "go/internal/storage/postgres/recovery_replay_lock_order_interleave_live_test.go": (
            "TestRecoveryReplayTwoSessionsBlockOneWayLive",
            "TestRecoveryReplayHeldRowRaceLive",
            "TestRecoveryReplayDropsRowChangedBeforeItsLockLive",
        ),
        "go/internal/storage/postgres/recovery_replay_lock_order_live_test.go": (
            "TestRecoveryReplayConcurrentReplaysNeverDeadlockLive",
        ),
        "go/internal/storage/postgres/recovery_row_fence_concurrency_live_test.go": (
            "TestRowFenceConcurrencyAllowsUnrelatedScopesAndFencesTargetLive",
            "TestRowFenceExpiredProjectorHeartbeatRejectsAfterSupersedeLive",
            "TestRowFencePhantomReducerEnqueueRestartsAndConvergesLive",
            "TestRowFenceExplainAtScaleLive",
            "TestRowFenceRetirementAdvisoryBlocksTargetEnqueueAllowsUnrelatedLive",
            "TestRowFenceRefinalizeAdvisoryBlocksTargetEnqueueAllowsUnrelatedLive",
            "TestRowFenceRollingUpgradePhantomLiveLeaseCaughtByBothFencesLive",
        ),
        "go/internal/storage/postgres/reducer_claim_sweep_lock_order_live_test.go": (
            "TestReducerClaimSweepAndReplayBlockOneWayLive",
            "TestReducerClaimSweepHeldRowRaceLive",
            "TestReducerClaimSweepConcurrentWithReplaysNeverDeadlockLive",
            "TestReducerClaimSweepKeepsActiveGenerationRowsLive",
            "TestReducerClaimSweepDropsRowClaimedBeforeItsLockLive",
        ),
        "go/internal/storage/postgres/reducer_fact_owner_live_test.go": (
            "TestReducerFactStatementsRefuseAForeignScopeRowLive",
            "TestReducerFactOwnerRaceTwoScopesLive",
            "TestEnqueueRefusesAForeignIntentWorkItemIDLive",
        ),
        "go/internal/storage/postgres/reducer_fact_owner_plan_live_test.go": (
            "TestReducerOwnerLegPreStatementsAreDerived",
            "TestReducerOwnerLegCostLive",
        ),
        "go/internal/storage/postgres/reducer_heartbeat_startup_window_live_test.go": (
            "TestReducerServiceClosesLeaseExpiryStartupWindowAgainstPostgres",
        ),
        "go/internal/storage/postgres/reducer_queue_active_indexes_11941_live_test.go": (
            "TestReducerQueueActiveIndexes11941Live",
        ),
        "go/internal/storage/postgres/reducer_queue_advisory_coalescing_live_test.go": (
            "TestAdvisoryCoalescingLifecycleLive",
            "TestAdvisoryCoalescingTerminalReopenLive",
        ),
        "go/internal/storage/postgres/reducer_queue_batch_ack_reclaim_live_test.go": (
            "TestReducerQueueAckBatchFencesSupersededClaimLive",
            "TestReducerQueueExpiryInterleaveLive",
        ),
        "go/internal/storage/postgres/reducer_queue_batch_defer_stale_payload_live_test.go": (
            "TestClaimBatchDeferStalePayloadShape",
            "TestClaimBatchDeferStalePayloadDeriveGuard",
            "TestClaimBatchDeferStalePayloadMatchesPreChangeLive",
            "TestClaimBatchDeferStalePayloadIdleLaneZeroScopeScanLive",
            "TestClaimBatchDeferStalePayloadExplainScaledLive",
        ),
        "go/internal/storage/postgres/reducer_queue_batch_gate_priority_live_test.go": (
            "TestClaimBatchGatePriorityBoostsDrainingGenerationLive",
            "TestClaimBatchGatePriorityCapsAtOneBoostedRowLive",
            "TestClaimBatchGatePriorityExpiresOnDrainLive",
            "TestClaimBatchGatePriorityIgnoresSupersededGenerationLive",
            "TestClaimBatchGatePriorityBoostsOlderBaselineWindowLive",
            "TestClaimBatchGatePriorityIgnoresCompletedYearLive",
        ),
        "go/internal/storage/postgres/reducer_queue_batch_gate_undrained_set_live_test.go": (
            "TestClaimGateAndCheckpointNameTheSameUndrainedSetLive",
        ),
        "go/internal/storage/postgres/reducer_queue_batch_rank_once_diff_live_test.go": (
            "TestClaimBatchRankOnceRewriteMatchesPreRewriteCandidateSetAndOrder",
            "TestClaimBatchPrioritizesDeploymentMappingOverPlatformGraphConsumersLive",
        ),
        "go/internal/storage/postgres/reducer_queue_batch_scan_cleanup_live_test.go": (
            "TestClaimBatchScanCleanupShape",
            "TestReducerClaimReadinessDomainsAreUniquePerDomain",
            "TestClaimBatchScanCleanupMatchesPreChangeLive",
            "TestClaimBatchScanCleanupExplainLive",
        ),
        "go/internal/storage/postgres/reducer_queue_batch_single_detoast_live_test.go": (
            "TestClaimBatchSingleDetoastShape",
            "TestClaimBatchSingleDetoastDeriveGuard",
            "TestClaimBatchSingleDetoastMatchesPreChangeLive",
            "TestClaimBatchSingleDetoastExplainLive",
        ),
        "go/internal/storage/postgres/reducer_queue_batch_sort_collapse_live_test.go": (
            "TestClaimBatchSortCollapseShape",
            "TestClaimBatchSortCollapseMatchesPreChangeLive",
            "TestClaimBatchSortCollapseExplainLive",
        ),
        "go/internal/storage/postgres/reducer_queue_batch_source_heads_live_test.go": (
            "TestClaimBatchSourceHeadsSkipsShadowedAndFencedRepresentativesLive",
            "TestClaimBatchSourceHeadsConcurrentContentionLive",
        ),
        "go/internal/storage/postgres/reducer_queue_batch_wide_fail_live_test.go": (
            "TestFailBatchWideBlockingSetParksCleanlyLive",
            "TestFailBatchScaledAllWideParksCleanlyLive",
        ),
        "go/internal/storage/postgres/reducer_queue_bounded_shutdown_live_test.go": (
            "TestBoundedShutdownReleaseFreezesBudgetLive",
            "TestBoundedShutdownReleaseCapFlipsLive",
            "TestUnboundedShutdownReleaseStillCountsLive",
            "TestBoundedShutdownReleaseCoexistsWithReplayLive",
            "TestBoundedShutdownReleaseCoexistsWithFlaggedReplayLive",
            "TestBoundedShutdownFlaggedTerminalFlipReopensLive",
        ),
        "go/internal/storage/postgres/reducer_queue_code_call_delta_scope_live_test.go": (
            "TestCodeCallDeltaScopeUnusableDeadLettersOnFirstAttemptLive",
        ),
        "go/internal/storage/postgres/reducer_queue_conflict_claim_proof_live_test.go": (
            "TestReducerClaimFencesConcurrentClaimersOnSharedConflictKey",
            "TestReducerClaimAllowsConcurrentClaimersOnDisjointConflictKeys",
            "TestReducerClaimFencedSiblingBecomesClaimableAfterAck",
        ),
        "go/internal/storage/postgres/reducer_queue_digest_replay_11619_live_test.go": (
            "Test11619DigestFencedReplayQuietsUnchangedRerun",
            "Test11619DigestFencedReplayConcurrentRerunsStayQuiet",
        ),
        "go/internal/storage/postgres/reducer_queue_domain_fairness_live_test.go": (
            "TestClaimBatchDoesNotStarveNewerDomainsBehindOlderBacklog",
            "TestClaimBatchFairnessRankExcludesNonClaimableRows",
        ),
        "go/internal/storage/postgres/reducer_queue_fail_park_atomic_live_test.go": (
            "TestReducerQueueFailParkIsAtomicAgainstPostgres",
        ),
        "go/internal/storage/postgres/reducer_queue_fail_park_deadlock_retry_live_test.go": (
            "TestReducerQueueFailParkDeadlockRetryLive",
        ),
        "go/internal/storage/postgres/reducer_queue_fail_park_lockorder_live_test.go": (
            "TestReducerQueueFailParkActivationLockOrderLive",
            "TestReducerQueueFailParkBackendKilledMidTransactionLive",
            "TestReducerQueueFailParkLatencyLive",
        ),
        "go/internal/storage/postgres/reducer_queue_fanout_origin_strip_live_test.go": (
            "TestFlaggedRetryStripsFanoutOriginLive",
            "TestUnflaggedRetryKeepsFanoutOriginLive",
            "TestNonSCIRetryPayloadByteIdenticalLive",
            "TestFlaggedRetryConcurrentFlagRaceLive",
            "TestFlaggedRetryClaimRunsFullPassLive",
            "TestFailRetryExplainNoPlanRegressionLive",
        ),
        "go/internal/storage/postgres/reducer_queue_flagged_fail_live_test.go": (
            "TestFlaggedFailSafeClassReopensLive",
            "TestFlaggedFailUnsafeClassPreservesLive",
            "TestFlaggedFailEmptyClassReopensLive",
            "TestFlaggedFailOrderIndependenceLive",
            "TestFlaggedFailConcurrentFlagRaceLive",
            "TestFlaggedDeadLetterReplayConsumesFlagLive",
        ),
        "go/internal/storage/postgres/reducer_queue_producer_refinalize_live_test.go": (
            "TestOwnGateWaitsThroughRefinalizeReResolutionLive",
        ),
        "go/internal/storage/postgres/reducer_queue_producer_terminal_live_test.go": (
            "TestOwnGateProducerDeadLetteredConsumerDeadLettersLive",
            "TestOwnGateProducerRetryingConsumerKeepsDeferringLive",
        ),
        "go/internal/storage/postgres/reducer_queue_replay_baseline_live_test.go": (
            "TestReducerReplayBaselineLiveCycle",
        ),
        "go/internal/storage/postgres/reducer_queue_retouch_live_test.go": (
            "TestReducerQueueRetouchLive",
        ),
        "go/internal/storage/postgres/reducer_queue_security_alert_impact_wait_concurrent_live_test.go": (
            "TestReducerContentionGateSecurityAlertReconciliationImpactFenceUnderContention",
        ),
        "go/internal/storage/postgres/reducer_queue_security_alert_impact_wait_live_test.go": (
            "TestReducerContentionGateSecurityAlertReconciliationImpactFenceKeepsItsAttemptBudget",
            "TestReducerContentionGateSecurityAlertReconciliationGivesUpVisiblyWithoutAFence",
        ),
        "go/internal/storage/postgres/reducer_queue_security_alert_settled_skip_live_test.go": (
            "TestReducerContentionGateSecurityAlertReconciliationSettledSkipsTheWait",
            "TestReducerContentionGateSecurityAlertReconciliationLateProducerKeepsItsWait",
        ),
        "go/internal/storage/postgres/reducer_queue_service_catalog_runtime_bound_live_test.go": (
            "TestReducerContentionGateServiceCatalogRuntimeFenceBoundsOnProducerNotCatalogAge",
            "TestReducerContentionGateServiceCatalogRuntimeFenceDefersWhileProducerIsWorked",
            "TestReducerContentionGateServiceCatalogRuntimeFenceConvergesAtTheElapsedBound",
            "TestReducerContentionGateServiceCatalogRuntimeFenceDefersWhileProducerLeaseIsLive",
            "TestReducerContentionGateServiceCatalogRuntimeFenceReopenedProducerWaits",
        ),
        "go/internal/storage/postgres/reducer_queue_service_catalog_runtime_interleave_live_test.go": (
            "TestReducerContentionGateServiceCatalogRuntimeFenceProducerCompletesMidCheck",
            "TestReducerContentionGateServiceCatalogRuntimeFenceConcurrentWorkers",
        ),
        "go/internal/storage/postgres/reducer_queue_service_catalog_runtime_readiness_live_test.go": (
            "TestReducerContentionGateServiceCatalogRuntimeFenceKeepsItsAttemptBudget",
        ),
        "go/internal/storage/postgres/reducer_queue_service_catalog_runtime_retrigger_batch_live_test.go": (
            "TestReducerContentionGateServiceCatalogRetriggerBatchAckAndTelemetry",
        ),
        "go/internal/storage/postgres/reducer_queue_service_catalog_runtime_retrigger_fence_live_test.go": (
            "TestReducerContentionGateServiceCatalogFenceWaitsOnRunsOnIntent",
            "TestReducerContentionGateServiceCatalogConcurrentAcksReopenOnce",
        ),
        "go/internal/storage/postgres/reducer_queue_service_catalog_runtime_retrigger_live_test.go": (
            "TestReducerContentionGateServiceCatalogRetriggerRepairsNoProducerGeneration",
            "TestReducerContentionGateServiceCatalogRetriggerFlagsClaimedRow",
            "TestReducerContentionGateServiceCatalogRetriggerFlagsFirstRunWithoutDecisions",
        ),
        "go/internal/storage/postgres/reducer_queue_service_catalog_runtime_retrigger_window_live_test.go": (
            "TestReducerContentionGateServiceCatalogRetriggerFlagsRunThatNewlyNamesRepo",
        ),
        "go/internal/storage/postgres/reducer_queue_unstamped_redrive_10972_live_test.go": (
            "Test10972UnstampedRedriveLive",
        ),
        "go/internal/storage/postgres/reducer_superseded_null_active_11703_live_test.go": (
            "TestReducerSupersededNullActiveClaimAndSweepLive",
            "TestReducerSupersededNullActiveEvalPlanQualAndConcurrencyLive",
            "TestActiveFactWorkItemsNullActiveSupersededParityLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_ack_contention_live_test.go": (
            "TestWaitingAckParkContentionLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_ack_park_race_live_test.go": (
            "TestWaitingAckParkInterleaveLive",
            "TestWaitingAckParkOrdersLive",
            "TestWaitingAckCrashResidualAuditLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_audit_repark_live_test.go": (
            "TestWaitingAuditReparkCommitsBeforeReconcileLive",
            "TestWaitingAuditReconcileSkipsUncommittedReparkLive",
            "TestWaitingAuditReparkDuringReconcileDeleteLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_audit_resolved_live_test.go": (
            "TestWaitingAuditResolvedCounterLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_backstop_claim_live_test.go": (
            "TestWaitingBackstopClaimCounterLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_backward_evidence_contention_live_test.go": (
            "TestBackwardEvidenceWakeContentionLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_backward_evidence_live_test.go": (
            "TestBackwardEvidenceParkThenPublishWakesLive",
            "TestBackwardEvidencePublishThenParkReopensLive",
            "TestBackwardEvidenceUnrelatedPublishesStayParkedLive",
            "TestBackwardEvidenceOverlapPostCommitRewakeLive",
            "TestBackwardEvidenceMissedWakeAuditReopensLive",
            "TestBackwardEvidenceWokenRowConvergesLive",
            "TestBackwardEvidenceOverlapWithoutRewakeStrandsUntilAuditLive",
            "TestBackwardEvidenceDeferralMarkerRoundTripLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_cross_scope_orders_live_test.go": (
            "TestCrossScopeProducerBothOrdersLive",
            "TestCrossScopeProducerMultiProducerLive",
            "TestCrossScopeProducerWakeNonInterferenceLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_cross_scope_park_live_test.go": (
            "TestCrossScopeProducerWaitParksDomainOnlyLive",
            "TestCrossScopeProducerWaitReopensOnReducerAckLive",
            "TestCrossScopeProducerWaitReopensOnProjectorActivationLive",
            "TestCrossScopeProducerAuditSatisfiesQuiescentWaitLive",
            "TestCrossScopeProducerWaitForCauseThreadsDomainsLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_cross_scope_race_live_test.go": (
            "TestCrossScopeProducerConcurrentWakeRaceLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_ec2_exact_live_test.go": (
            "TestEC2ExactWaitStaysParkedUntilEC2PhaseCommitsLive",
            "TestEC2CoarseLegacyWaitStillWakesOnPhaseUpsertLive",
            "TestStatusBlockageExemptsObservabilityOnlyIntentsLive",
            "TestSecretsIAMTargetWaitIgnoresPhasePublishLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_key_bound_converge_live_test.go": (
            "TestWideVerdictWaitersConvergeUnderContentionLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_key_bound_live_test.go": (
            "TestFailParksAWideVerdictSetLive",
            "TestServiceSurvivesAWideVerdictDeferralLive",
            "TestOldShapeWideWaitRowStillWakesAndAuditsLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_live_test.go": (
            "TestWaitingSetAsideParksWithBackstopLive",
            "TestWaitingBothOrdersEquivalenceLive",
            "TestWaitingAuditFindsMissedWakeLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_narrow_bound_live_test.go": (
            "TestNarrowedWaitLargeFenceParksThroughFailLive",
            "TestNarrowedWaitWorstCaseKeyFitsLive",
            "TestNarrowedWaitPrefixWakeSelectivityLive",
            "TestNarrowedWaitAdversarialOrderConvergesLive",
            "TestNarrowedWaitAuditReopensClearedPrefixLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_narrow_cutkey_race_live_test.go": (
            "TestNarrowedWaitCutKeyRacesActivationLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_narrow_interleave_live_test.go": (
            "TestWaitParkDuringInFlightActivationIsWokenLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_narrow_live_test.go": (
            "TestNarrowedWaitSelectiveWakeLive",
            "TestNarrowedWaitAuditReopensSatisfiedLive",
            "TestNarrowedWaitConcurrentConvergenceLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_phase_park_race_live_test.go": (
            "TestWaitingPhasePublishParkInterleaveLive",
            "TestWaitingPhasePublishParkContentionLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_race_live_test.go": (
            "TestWaitingConcurrentClaimAndWakeLive",
            "TestWaitingDeferShareImprovementLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_relationship_park_race_live_test.go": (
            "TestWaitingRelationshipActivationParkInterleaveLive",
            "TestWaitingRelationshipActivationParkContentionLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_rendezvous_contended_live_test.go": (
            "TestRendezvousContendedLatencyLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_rendezvous_live_test.go": (
            "TestParkWaitingOnOneScopeDoesNotStallAnotherScopesActivationLive",
            "TestParkWithManyBlockingScopesTakesBoundedLocksLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_wake_locality_live_test.go": (
            "TestProducerTerminalWakeForeignImpactAckLeavesReconciliationParkedLive",
            "TestProducerTerminalWakeCatalogRuntimeCrossScopeLive",
            "TestProducerTerminalWakeCatalogRuntimeSeededSameScopeLosesWakeLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_wake_locality_matrix_live_test.go": (
            "TestProducerTerminalWakeLocalityParkAfterAckRaceLive",
            "TestProducerTerminalWakeLocalityDuplicateAckLive",
            "TestProducerTerminalWakeLocalityAuditReopensMissedWakeLive",
            "TestProducerTerminalWakeLocalityMixedAckBatchLive",
            "TestProducerTerminalWakeLocalitySupersededGenerationLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_winners_park_race_live_test.go": (
            "TestWaitingWinnersKeyedParkInterleaveLive",
            "TestWaitingWinnersShardedParkInterleaveLive",
            "TestWaitingWinnersFullRebuildParkInterleaveLive",
            "TestWaitingWinnersParkContentionLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_winners_wake_live_test.go": (
            "TestWinnersKeyedTickWakesParkedAdvisoryWaitLive",
            "TestWinnersAuditReopenedWaitConvergesOnNextTickLive",
        ),
        "go/internal/storage/postgres/reducer_work_item_id_transition_live_test.go": (
            "TestReducerWorkItemIDLegacyTransitionLive",
        ),
    },
}

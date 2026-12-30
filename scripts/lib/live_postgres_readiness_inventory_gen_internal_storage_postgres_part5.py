#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate-live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres": {
        "go/internal/storage/postgres/relationship_activation_wake_live_test.go": (
            "TestReplayOfDeadLetteredProductionItemIsNotACollisionLive",
            "TestActivationWakesOwnGateConsumersLive",
        ),
        "go/internal/storage/postgres/relationship_activation_wake_race_live_test.go": (
            "TestActivationWaitsForAnInflightFinalFailLive",
            "TestFinalFailAfterTheActivationLockIsWokenLive",
            "TestActivationLockTimeoutFailsRetryablyLive",
        ),
        "go/internal/storage/postgres/relationship_generations_active_idx_live_test.go": (
            "TestRelationshipGenerationsActiveIdxLive",
        ),
        "go/internal/storage/postgres/relationship_store_completion_wake_11875_live_test.go": (
            "TestCompletionWakeConcurrentWorkloadOverlapAndUnfingerprintedLive",
            "TestCompletionWakeContentionBoundedNonCountingToStaleDeadLetterLive",
        ),
        "go/internal/storage/postgres/relationship_store_completion_wake_contention_live_test.go": (
            "TestCompletionWakeLockTimeoutClassifiedLive",
            "TestCompletionWakeEvalPlanQualDropsReopenedRowLive",
            "TestCompletionWakeConcurrentWithMaintenanceAndClaimLive",
            "TestCompletionWakeMetricsLive",
        ),
        "go/internal/storage/postgres/relationship_store_completion_wake_live_test.go": (
            "TestCompletionWakeFloorMissingAndUnchangedLive",
            "TestCompletionWakeRunningItemReplayBitLive",
            "TestCompletionWakeClaimedMissingFingerprintNotFlaggedLive",
            "TestCompletionWakeRetryConvergesAfterLostWakeLive",
        ),
        "go/internal/storage/postgres/relationship_store_restricted_fence_live_test.go": (
            "TestRestrictedFenceBlockingScopesLive",
            "TestRestrictedFenceReadMatchesGlobalLive",
            "TestRestrictedFenceEliminatesDuplicateSubplanAndPreservesEquivalenceLive",
        ),
        "go/internal/storage/postgres/reopen_stamp_grace_live_test.go": (
            "TestDeadLetterReplayGetsBoundedFreshReadinessGraceLive",
        ),
        "go/internal/storage/postgres/reopen_stamp_race_live_test.go": (
            "TestReopenStampConcurrentWritersLive",
        ),
        "go/internal/storage/postgres/reopen_stamp_writers_live_test.go": (
            "TestTerminalReopenWritersStampReopenedAtLive",
        ),
        "go/internal/storage/postgres/repository_retirements_census_lock_live_test.go": (
            "TestRetirementPurgeRelationshipGenerationsLockOrderLive",
            "TestRetirementPurgeInfraAdvisoryLockOrderLive",
            "TestRetirementPurgeConfigArtifactAdvisoryLockOrderLive",
            "TestRetirementPurgeServiceMaterializationLockOrderLive",
        ),
        "go/internal/storage/postgres/repository_retirements_derived_explain_live_test.go": (
            "TestRetirementDerivedStatementPlansLive",
        ),
        "go/internal/storage/postgres/repository_retirements_derived_live_test.go": (
            "TestRetirementRetiresDerivedScopeLive",
            "TestRetirementDerivedScopeCapturesWinnersDirtyLive",
            "TestRetirementFenceBudgetAttributesDerivedScopeLive",
            "TestRetirementCaptureIncludesDerivedScopeLive",
        ),
        "go/internal/storage/postgres/repository_retirements_derived_race_live_test.go": (
            "TestRetirementRefusesLateDerivedCommitLive",
            "TestRetirementWaitsForInFlightFirstDerivedCommitLive",
            "TestRetirementPurgeBusyWhileAckHoldsDerivedScopeLive",
            "TestRetirementFenceWaitsForLiveDerivedProjectorLeaseLive",
            "TestRetirementRefusesStaleDerivedAckAfterFenceLive",
            "TestRetirementDerivedScopeFenceAndPurgeAreIdempotentLive",
            "TestDerivedCommitAndMaintenanceLeaderDoNotDeadlockLive",
        ),
        "go/internal/storage/postgres/repository_retirements_go_evidence_contention_live_test.go": (
            "TestGoEvidenceRetirementAndFail40RoundContentionLive",
        ),
        "go/internal/storage/postgres/repository_retirements_go_evidence_live_test.go": (
            "TestRetirementFencesGoEvidenceAndReopensCrossScopeHolderLive",
            "TestProjectorFailFencesActiveGoEvidenceAndReopensHolderLive",
            "TestGoEvidenceCrashSafetyBetweenFenceAndRetirementOrFailLive",
        ),
        "go/internal/storage/postgres/requeue_reason_live_test.go": (
            "TestRequeueReasonWritersStampReasonLive",
        ),
        "go/internal/storage/postgres/resolved_relationships_retention_fingerprint_live_test.go": (
            "TestResolvedRelationshipsRetentionFingerprintLive",
        ),
        "go/internal/storage/postgres/retire_reads_live_test.go": (
            "TestRetireUnclaimedLiveReadsUnaffected",
        ),
        "go/internal/storage/postgres/retirement_table_census_live_test.go": (
            "TestRetirementTableCensusClassifiesEveryScopeKeyedTable",
            "TestRetirementTableCensusSeededViolationProvesSensitivity",
        ),
        "go/internal/storage/postgres/satisfied_by_read_delta_live_test.go": (
            "TestListActiveCrossplaneXRDFactsDeltaActiveScopeLive",
            "TestCrossplaneSatisfiedByDeltaKeepsUnchangedEdgesLive",
        ),
        "go/internal/storage/postgres/satisfied_by_read_index_live_test.go": (
            "TestCrossplaneXRDReadsUseThePartialIndexLive",
            "TestCrossplaneCompositionReadsRideTheKeysetIndexLive",
        ),
        "go/internal/storage/postgres/satisfied_by_redrive_base_leg_live_test.go": (
            "TestCrossplaneRedriveDiscoveryReshapeDifferentialLive",
        ),
        "go/internal/storage/postgres/security_alert_impact_producer_store_live_test.go": (
            "TestReducerContentionGateSecurityAlertImpactProducerStateScopesToTheGeneration",
            "TestReducerContentionGateSecurityAlertImpactProducerStatePlanUsesScopeGenerationIndex",
        ),
        "go/internal/storage/postgres/service_catalog_runtime_producer_store_live_test.go": (
            "TestReducerContentionGateRuntimeProducerStatesActiveGenerationOnly",
            "TestReducerContentionGateRuntimeProducerStatesNewestInFlightWorkableAt",
            "TestReducerContentionGateRuntimeProducerStatesPlanUsesScopeGenerationIndex",
        ),
        "go/internal/storage/postgres/shared_intent_generation_replace_claim_live_test.go": (
            "TestSharedIntentGenerationReplaceClaimFenceLive",
        ),
        "go/internal/storage/postgres/shared_intent_generation_replace_live_test.go": (
            "TestSharedIntentGenerationReplaceRemoteStateLive",
        ),
        "go/internal/storage/postgres/shared_intent_generation_replace_neo4j_live_test.go": (
            "TestSharedIntentGenerationReplaceNeo4jGraphTruthLive",
        ),
        "go/internal/storage/postgres/shared_intent_pending_age_plan_live_test.go": (
            "TestSharedIntentPendingAgeIndexOnlyScanLive",
        ),
        "go/internal/storage/postgres/standalone_retirements_live_test.go": (
            "TestScopeRetirementsEndToEndLive",
            "TestScopeRetirementsPurgeRefusesLiveWorkAdmittedAfterFenceLive",
            "TestScopeRetirementsAccumulateGraphCountsAcrossRetriesLive",
            "TestScopeRetirementsConcurrentClaimAndStaleLeaseLive",
            "TestStandaloneScopeCensusClassifiesEveryTableLive",
        ),
        "go/internal/storage/postgres/stored_advisory_names_live_test.go": (
            "TestListStoredAdvisoryPackageNamesReturnsDroppedNameLive",
            "TestListStoredAdvisoryPackageNamesChunksTheIDListLive",
        ),
        "go/internal/storage/postgres/successor_guard_recheck_plan_live_test.go": (
            "TestGuardRecheckReadPlansLive",
        ),
        "go/internal/storage/postgres/supply_chain_impact_supports_many_repositories_live_test.go": (
            "TestSupplyChainAdvisoriesForReposManySmallRepositoriesLive",
        ),
        "go/internal/storage/postgres/supply_chain_impact_supports_page_plan_live_test.go": (
            "TestSupplyChainImpactSupportsPagePlanGuardLive",
        ),
        "go/internal/storage/postgres/supply_chain_impact_supports_reader_live_test.go": (
            "TestSecurityAlertReconciliationAndAdvisoryLoadersEqualFactReadsLive",
        ),
        "go/internal/storage/postgres/supply_chain_impact_supports_repository_arm_live_test.go": (
            "TestRepositoryArmBoundsLive",
        ),
        "go/internal/storage/postgres/terms_foreign_key_migration_budget_live_test.go": (
            "TestTermsForeignKeyDropFailsCleanlyWhenItsLockStaysBusyLive",
        ),
        "go/internal/storage/postgres/tla_trace_live_test.go": (
            "TestReducerLeaseTLATraceLive",
            "TestProjectorGenerationTLATraceLive",
        ),
        "go/internal/storage/postgres/trigger_bootstrap_parity_live_test.go": (
            "TestWebhookTriggerStoreRunsOnBootstrapSchemaLive",
        ),
        "go/internal/storage/postgres/unchanged_skip_bench_live_test.go": (
            "TestUnchangedSkipGuardBeforeAfter",
        ),
        "go/internal/storage/postgres/unchanged_skip_fencing_live_test.go": (
            "TestUpsertFactBatchUnchangedGuardFencingMatrix",
            "TestUpsertFactBatchUnchangedGuardTombstones",
            "TestUpsertStreamingFactsAdmitsAllSkippedReplay",
            "TestUpsertFactBatchUnchangedGuardConcurrentReplay",
            "TestUpsertFactsUnchangedReplayAddsNoUpdates",
        ),
        "go/internal/storage/postgres/unchanged_skip_proof_live_test.go": (
            "TestUpsertFactBatchSkipsUnchangedRow",
            "TestUpsertFactBatchUnchangedGuardChangeMatrix",
        ),
        "go/internal/storage/postgres/workflow_terminal_failure_ack_live_test.go": (
            "TestCollectorTerminalFailureAcknowledgementSemanticsLive",
        ),
        "go/internal/storage/postgres/workflow_terminal_failure_index_live_test.go": (
            "TestCollectorTerminalFailureReadUsesPartialIndexLive",
            "TestCollectorTerminalFailureIndexMigrationReappliesLive",
        ),
        "go/internal/storage/postgres/workflow_terminal_failure_status_live_test.go": (
            "TestCollectorTerminalFailureWindowSemanticsLive",
            "TestCollectorTerminalFailureStatusDecidesTerminalLive",
        ),
    },
}

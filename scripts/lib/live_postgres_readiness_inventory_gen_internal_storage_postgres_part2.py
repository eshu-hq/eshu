#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate/live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres": {
        "go/internal/storage/postgres/drifted_bucket_skip_live_test.go": (
            "TestDriftedPathologicalBucketSkippedLive",
        ),
        "go/internal/storage/postgres/ecs_binding_declaration_census_live_test.go": (
            "TestECSBindingCensusReadsActiveDeclarationsLive",
            "TestECSBindingCensusCeilingReportsIncompleteLive",
            "TestECSBindingCensusReadsFilteredClosureLive",
            "TestECSBindingCensusPlanIsIndexBackedLive",
            "TestECSBindingVetoThroughRealStoreLive",
            "TestECSBindingCensusEntityTypesMatchSQL",
        ),
        "go/internal/storage/postgres/fact_id_owner_guard_bench_live_test.go": (
            "TestFactOwnerGuardExplainLive",
            "TestFactOwnerGuardCostMixesLive",
        ),
        "go/internal/storage/postgres/fact_id_owner_race_live_test.go": (
            "TestFactIDOwnerRaceTwoScopesLive",
            "TestFactIDOwnerRaceFreeForAllLive",
        ),
        "go/internal/storage/postgres/fact_id_scope_guard_live_test.go": (
            "TestUpsertFactBatchRefusesForeignScopeOrGenerationLive",
            "TestUpsertFactBatchSameScopeGenerationResaveStaysIdempotentLive",
            "TestUpsertStreamingFactsStopsAtTheFirstConflictingBatchLive",
        ),
        "go/internal/storage/postgres/fact_key_foreign_key_reverse_live_test.go": (
            "TestFactKeyForeignKeyReverseProcedureLive",
            "TestFactKeyForeignKeyDropFailsLoudlyWhenKeyTableStaysBusyLive",
        ),
        "go/internal/storage/postgres/fact_key_orphan_census_live_test.go": (
            "TestFactKeyOrphanCensusCountsPlantedOrphansLive",
        ),
        "go/internal/storage/postgres/fact_records_partition_cutover_cleanup_live_test.go": (
            "TestContainerImageIdentityCurrentSupportsDomainFamilyPruningLive",
            "TestFactRecordsPartitionCutoverScaffoldingDroppedLive",
        ),
        "go/internal/storage/postgres/gap_admitted_anchor_index_live_test.go": (
            "TestDeployableUnitGapAdmittedAnchorIndexLifecycleAndSeekLive",
        ),
        "go/internal/storage/postgres/generation_prior_check_live_test.go": (
            "TestPriorGenerationCheckIgnoresNewerGenerationLive",
            "TestPriorGenerationCheckStrictlyOlderCasesLive",
        ),
        "go/internal/storage/postgres/generation_retention_fact_keys_accuracy_live_test.go": (
            "TestKeyWritersReplaceOrphanFactKeysLive",
            "TestOrphanRelationshipKeysAreInvisibleToDeferredLoadLive",
            "TestOrphanFactKeysCannotBeWrittenForAPrunedGenerationLive",
        ),
        "go/internal/storage/postgres/generation_retention_fact_keys_concurrency_live_test.go": (
            "TestRetentionFactKeyDeletesBesideKeyWriterLive",
            "TestRetentionFactKeyDeletesBesideBackfillRebuildLive",
            "TestRetentionFactKeyReversedOrderDeadlocksLive",
        ),
        "go/internal/storage/postgres/hardcoded_finding_parity_live_test.go": (
            "TestSecretDetectorEngineParity",
        ),
        "go/internal/storage/postgres/identity_epoch_active_set_live_test.go": (
            "TestIdentityEpochIgnoresSupersededGenerationRowsLive",
            "TestIdentityPageQueryServesOnlyActiveGenerationsLive",
        ),
        "go/internal/storage/postgres/identity_epoch_empty_set_live_test.go": (
            "TestProbeIdentityEpochEmptySetLive",
        ),
        "go/internal/storage/postgres/identity_epoch_probe_reformulation_live_test.go": (
            "TestIdentityEpochProbeReformulationMatchesOracleLive",
        ),
        "go/internal/storage/postgres/identity_page_plan_live_test.go": (
            "TestIdentityPageQueryPlanRidesOrderedIndexLive",
            "TestKubernetesCorrelationOCISourceReadLive",
            "TestIdentityStreamDifferentialAgainstLegacyLive",
            "TestIdentityStreamNullFamilyAndSiblingPruningLive",
            "TestIdentityStreamScaled500kLive",
            "TestDecodeIdentityPagePlanFlagsBitmapIndexScanOnNonScopeGenIndex",
        ),
        "go/internal/storage/postgres/ingestion_reopen_correlation_invalidate_live_test.go": (
            "TestInvalidateDeployableUnitReopenFingerprintsForReposLive",
            "TestListAllDeployableUnitAdmittedAnchorReposLive",
            "TestListAllDeployableUnitAdmittedAnchorReposConvergesAfterSupersedingDecisionLive",
            "TestListAllDeployableUnitAdmittedAnchorReposBreaksDecidedAtTiesLive",
        ),
        "go/internal/storage/postgres/inventory_drift_domain_family_live_test.go": (
            "TestCloudInventoryAndAWSDriftDomainFamilyLiveProof13121",
        ),
        "go/internal/storage/postgres/kev_first_explain_live_test.go": (
            "TestSupplyChainImpactWinnersKeyedTop1KEVFirstExplainLive",
        ),
        "go/internal/storage/postgres/known_exploited_fill_live_test.go": (
            "TestSupplyChainImpactSupportsKnownExploitedFillLive",
            "TestSupplyChainImpactWinnersKeyedTop1PreFillKEVPickLive",
        ),
        "go/internal/storage/postgres/lsn_fenced_standby_routing_live_test.go": (
            "TestLSNFencedGenerationActivationPopulatesCommittedLSNLive",
            "TestLSNFencedLagFallbackStandbyHitParityAnd40001Live",
            "TestLSNFencedConcurrentWritersAndStandbyReadersRaceLive",
        ),
    },
}

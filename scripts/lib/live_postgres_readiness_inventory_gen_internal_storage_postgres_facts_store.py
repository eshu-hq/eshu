#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/facts/store (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate/live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/facts/store": {
        "go/internal/storage/postgres/facts/store/active_code_call_symbols_ahead_manifest_live_test.go": (
            "TestReducerContentionGateActiveCodeCallSymbolLoaderAheadManifestKeepsProducer",
            "TestReducerContentionGateActiveCodeCallSymbolLoaderSupersedeThenDeltaHole",
            "TestReducerContentionGateActiveCodeCallSymbolLoaderDirtyNonProducerStaysGated",
        ),
        "go/internal/storage/postgres/facts/store/active_code_call_symbols_delta_live_test.go": (
            "TestLoadActiveCodeCallSymbolDefinitionFactsDeltaActiveScopeLive",
            "TestLoadActiveCodeCallSymbolDefinitionFactsDeltaStatementsLive",
            "TestLoadActiveCodeCallSymbolDefinitionFactsNoDeltaStatementsLive",
            "TestLoadActiveCodeCallSymbolDefinitionFactsDeltaAnchoredBaseBindingLive",
            "TestDeriveDeltaOverlayBaseQueryForCodeCallReaders",
            "TestLoadActiveCodeCallSymbolDefinitionFactsManifestChangingDeltaLive",
            "TestLoadActiveCodeCallSymbolDefinitionFactsManifestStableAnchoredLive",
            "TestLoadActiveCodeCallSymbolDefinitionFactsAnchoredNoDeltaStatementsLive",
            "TestLoadActiveCodeCallSymbolDefinitionFactsUnionExcludesVendoredNonProducerLive",
        ),
        "go/internal/storage/postgres/facts/store/active_code_call_symbols_variant_b_live_test.go": (
            "TestLoadActiveCodeCallSymbolDefinitionFactsDroppedPublisherVariantBLive",
        ),
        "go/internal/storage/postgres/facts/store/active_jvm_reachability_delta_live_test.go": (
            "TestListActiveJVMReachabilityFactsDeltaActiveScopeLive",
            "TestListActiveJVMReachabilityFactsDeltaStatementsLive",
            "TestListActiveJVMReachabilityFactsNoDeltaStatementsLive",
        ),
        "go/internal/storage/postgres/facts/store/active_package_manifest_dependency_case_live_test.go": (
            "TestListActivePackageManifestDependencyFactsLoadsMixedCaseNamesLive",
            "TestListActivePackageManifestDependencyFactsLoadsMixedCaseNamesThroughSBTQueryLive",
        ),
        "go/internal/storage/postgres/facts/store/active_package_manifest_dependency_delta_cases_live_test.go": (
            "TestListActivePackageManifestDependencyFactsDeltaOverridesBasePinLive",
            "TestListActivePackageManifestDependencyFactsDeltaDeletesManifestPathLive",
            "TestListActivePackageManifestDependencyFactsDeltaTombstonesPinLive",
            "TestListActivePackageManifestDependencyFactsChainedDeltasLive",
            "TestListActivePackageManifestDependencyFactsDeltaBaseUnavailableLive",
            "TestListActivePackageManifestDependencyFactsDeltaWithoutUnionLive",
            "TestListActivePackageManifestDependencyFactsDeltaMavenFamilyLive",
            "TestListActivePackageManifestDependencyFactsFullActiveScopeUnchangedLive",
            "TestAuthorizedImpactLoaderCountsManifestDeltaUnionLive",
            "TestAuthorizedImpactLoaderCountsManifestDeltaUnionEngagedLive",
        ),
        "go/internal/storage/postgres/facts/store/active_package_manifest_dependency_delta_live_test.go": (
            "TestListActivePackageManifestDependencyFactsDeltaActiveScopeLive",
        ),
        "go/internal/storage/postgres/facts/store/active_prefilter_differential_live_test.go": (
            "TestQueueObserverDerivedOraclePrefixGuard",
            "TestQueueObserverActivePrefilterDifferentialParityLive",
            "TestQueueObserverActivePrefilterSkewedExplainLive",
        ),
        "go/internal/storage/postgres/facts/store/active_repository_manifest_dependency_live_test.go": (
            "TestListActiveRepositoryManifestDependencyFactsTwoManifestsLive",
            "TestListActiveRepositoryManifestDependencyFactsScopeFilterLive",
            "TestListActiveRepositoryManifestDependencyFactsEmptyRepoLive",
            "TestListActiveRepositoryManifestDependencyFactsDeltaParityLive",
            "TestListActivePackageManifestDependencyFactsByScopesParityAndDeltaLive",
        ),
        "go/internal/storage/postgres/facts/store/active_supply_chain_impact_domain_family_live_test.go": (
            "TestPayloadPageSQLDomainFamilyMeasurementLive",
            "TestImpactReadersPartitionPruningLive",
        ),
        "go/internal/storage/postgres/facts/store/active_symbol_loader_composer_live_test.go": (
            "TestReducerContentionGateActiveCodeCallSymbolLoaderAnchorsComposerKeys",
            "TestReducerContentionGateActiveCodeCallSymbolLoaderKeepsNpmAndComposerNamesApart",
            "TestReducerContentionGateActiveCodeCallSymbolLoaderSkipsScanForUnpublishedComposerPackage",
        ),
        "go/internal/storage/postgres/facts/store/active_symbol_loader_member_keys_live_test.go": (
            "TestReducerContentionGateActiveCodeCallSymbolLoaderResolvesStaticMemberKeys",
            "TestReducerContentionGateActiveCodeCallSymbolLoaderResolvesPHPInstanceKeys",
            "TestReducerContentionGateActiveCodeCallSymbolLoaderResolvesPHPFunctionKeys",
        ),
        "go/internal/storage/postgres/facts/store/active_symbol_loader_package_fixture_live_test.go": (
            "TestReducerContentionGateActiveCodeCallSymbolLoaderSkipsFixturePackageManifests",
            "TestFixtureDirPatternAgreesBetweenPostgresAndGo",
        ),
        "go/internal/storage/postgres/facts/store/content_files_generation_tag_live_test.go": (
            "TestReducerContentionGateContentGenerationTagAheadWriteReadsDirty",
            "TestReducerContentionGateContentGenerationTagActivatedTagReadsClean",
            "TestReducerContentionGateContentGenerationTagManifestLessScopeWithSignalReadsDirty",
            "TestReducerContentionGateContentGenerationTagDangledAndNullTagReadDirty",
            "TestReducerContentionGateContentWriterStampsGenerationTag",
            "TestReducerContentionGateContentWriterBlankGenerationStoresNull",
            "TestReducerContentionGateContentFilesBackfillAttributesOnlyCleanScopes",
            "TestReducerContentionGateContentGenerationTagGoModDirtLegs",
        ),
        "go/internal/storage/postgres/facts/store/content_policy_upgrade_live_test.go": (
            "TestContentStorePolicyHealsStoredRowsOnTheNextGeneration",
        ),
        "go/internal/storage/postgres/facts/store/delta_chain_v2_live_test.go": (
            "TestDeltaChainV2CommitSHACycleAndDepthBoundsLive",
            "TestDeltaChainV2RetentionClockSkewProtectionLive",
            "TestDeltaChainV2AllSevenReadersParityLive",
            "TestDeltaFastPathProjectorEquivalenceLive",
            "TestDeltaChainV2ReviewFindingsLive",
            "TestDeltaChainV2ConcurrentMultiWorkerContentionLive",
        ),
        "go/internal/storage/postgres/facts/store/fact_id_owner_guard_bench_live_test.go": (
            "TestFactOwnerGuardExplainLive",
            "TestFactOwnerGuardCostMixesLive",
        ),
        "go/internal/storage/postgres/facts/store/fact_id_owner_race_live_test.go": (
            "TestFactIDOwnerRaceTwoScopesLive",
            "TestFactIDOwnerRaceFreeForAllLive",
        ),
        "go/internal/storage/postgres/facts/store/fact_id_scope_guard_live_test.go": (
            "TestUpsertFactBatchRefusesForeignScopeOrGenerationLive",
            "TestUpsertFactBatchSameScopeGenerationResaveStaysIdempotentLive",
            "TestUpsertStreamingFactsStopsAtTheFirstConflictingBatchLive",
        ),
        "go/internal/storage/postgres/facts/store/identity_epoch_active_set_live_test.go": (
            "TestIdentityEpochIgnoresSupersededGenerationRowsLive",
            "TestIdentityPageQueryServesOnlyActiveGenerationsLive",
        ),
        "go/internal/storage/postgres/facts/store/identity_epoch_empty_set_live_test.go": (
            "TestProbeIdentityEpochEmptySetLive",
        ),
        "go/internal/storage/postgres/facts/store/identity_epoch_probe_reformulation_live_test.go": (
            "TestIdentityEpochProbeReformulationMatchesOracleLive",
        ),
        "go/internal/storage/postgres/facts/store/identity_page_plan_live_test.go": (
            "TestIdentityPageQueryPlanRidesOrderedIndexLive",
            "TestKubernetesCorrelationOCISourceReadLive",
            "TestIdentityStreamDifferentialAgainstLegacyLive",
            "TestIdentityStreamNullFamilyAndSiblingPruningLive",
            "TestIdentityStreamScaled500kLive",
            "TestDecodeIdentityPagePlanFlagsBitmapIndexScanOnNonScopeGenIndex",
        ),
        "go/internal/storage/postgres/facts/store/manifest_dependency_read_parity_live_test.go": (
            "TestManifestDependencyProbeTextsMatchFlatTextsLive",
            "TestManifestDependencyProbePlanUsesTheFoldedIndexLive",
        ),
        "go/internal/storage/postgres/facts/store/manifest_less_dirty_rule_answer_live_test.go": (
            "TestReducerContentionGateManifestLessDirtyRuleReturnsTheSameDefinitions",
            "TestReducerContentionGateManifestLessDirtyRuleNaiveRuleLosesTheHole",
            "TestReducerContentionGateManifestLessDirtyRuleSeededRedGreen",
        ),
        "go/internal/storage/postgres/facts/store/manifest_less_dirty_rule_live_test.go": (
            "TestReducerContentionGateManifestLessDirtyRuleKeepsEveryScopeThatCanNeedAProducer",
            "TestReducerContentionGateManifestLessDirtyRuleMatchesUncoveredProjectionWriters",
        ),
        "go/internal/storage/postgres/facts/store/package_manifest_sbt_artifact_live_test.go": (
            "TestListActivePackageManifestDependencyFactsReachesGradleAndSBTLive",
        ),
        "go/internal/storage/postgres/facts/store/reducer_fact_owner_live_test.go": (
            "TestReducerFactStatementsRefuseAForeignScopeRowLive",
            "TestReducerFactOwnerRaceTwoScopesLive",
            "TestEnqueueRefusesAForeignIntentWorkItemIDLive",
        ),
        "go/internal/storage/postgres/facts/store/reducer_fact_owner_plan_live_test.go": (
            "TestReducerOwnerLegPreStatementsAreDerived",
            "TestReducerOwnerLegCostLive",
        ),
        "go/internal/storage/postgres/facts/store/satisfied_by_read_delta_live_test.go": (
            "TestListActiveCrossplaneXRDFactsDeltaActiveScopeLive",
            "TestCrossplaneSatisfiedByDeltaKeepsUnchangedEdgesLive",
        ),
        "go/internal/storage/postgres/facts/store/satisfied_by_read_index_live_test.go": (
            "TestCrossplaneXRDReadsUseThePartialIndexLive",
            "TestCrossplaneCompositionReadsRideTheKeysetIndexLive",
        ),
        "go/internal/storage/postgres/facts/store/satisfied_by_redrive_base_leg_live_test.go": (
            "TestCrossplaneRedriveDiscoveryReshapeDifferentialLive",
        ),
        "go/internal/storage/postgres/facts/store/unchanged_skip_bench_live_test.go": (
            "TestUnchangedSkipGuardBeforeAfter",
        ),
        "go/internal/storage/postgres/facts/store/unchanged_skip_fencing_live_test.go": (
            "TestUpsertFactBatchUnchangedGuardFencingMatrix",
            "TestUpsertFactBatchUnchangedGuardTombstones",
            "TestUpsertStreamingFactsAdmitsAllSkippedReplay",
            "TestUpsertFactBatchUnchangedGuardConcurrentReplay",
            "TestUpsertFactsUnchangedReplayAddsNoUpdates",
        ),
        "go/internal/storage/postgres/facts/store/unchanged_skip_proof_live_test.go": (
            "TestUpsertFactBatchSkipsUnchangedRow",
            "TestUpsertFactBatchUnchangedGuardChangeMatrix",
        ),
    },
}

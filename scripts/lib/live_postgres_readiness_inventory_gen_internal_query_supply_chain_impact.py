#!/usr/bin/env python3
"""Readiness enrollment for ./internal/query/supply/chain/impact (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate-live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/query/supply/chain/impact": {
        "go/internal/query/supply/chain/impact/advisory_evidence_supports_live_test.go": (
            "TestAdvisoryEvidenceFromSupportsLive",
        ),
        "go/internal/query/supply/chain/impact/aggregates_supports_live_test.go": (
            "TestSupportsAggregatesEqualTheListAndLegacyLive",
        ),
        "go/internal/query/supply/chain/impact/aggregates_winners_failclosed_live_test.go": (
            "TestAggregatesWinnersFailClosedLive",
            "TestAggregatesWinnersConcurrentResweepReadLive",
            "TestWinnersReadDefaultEnvServesMaintainedModelWithoutLegacyFactsLive",
        ),
        "go/internal/query/supply/chain/impact/aggregates_winners_parity_live_test.go": (
            "TestAggregatesWinnersParityLive",
        ),
        "go/internal/query/supply/chain/impact/blank_repository_grant_live_test.go": (
            "TestBlankRepositoryGrantMatchesLegacyLive",
        ),
        "go/internal/query/supply/chain/impact/domain_family_pruning_live_test.go": (
            "TestImpactDomainFamilyPartitionPruningLive",
        ),
        "go/internal/query/supply/chain/impact/explain_decide_first_live_test.go": (
            "TestExplainUngrantedDecideFirstEqualsLegacyLive",
            "TestExplainSelectorJITOffRevertsAfterTheExplainLive",
        ),
        "go/internal/query/supply/chain/impact/explain_identity_first_live_test.go": (
            "TestExplainIdentityFirstEqualsLegacyLive",
            "TestIdentityFirstPlanDescendsThroughIdentityIndexesLive",
        ),
        "go/internal/query/supply/chain/impact/explain_supports_live_test.go": (
            "TestExplainFromSupportsLive",
            "TestExplainFromSupportsSelectorAndPublicIDLive",
        ),
        "go/internal/query/supply/chain/impact/explain_unscoped_live_test.go": (
            "TestExplainUnscopedEqualsLegacyLive",
            "TestExplainRoundTripFromAnUnscopedPreciseListLive",
            "TestCollapsedKeyCVEFilterLive",
        ),
        "go/internal/query/supply/chain/impact/findings_source_advisory_live_test.go": (
            "TestSourceAdvisoryFilterWideningLive",
            "TestSourceAdvisoryShippedQueryPlanLive",
        ),
        "go/internal/query/supply/chain/impact/findings_winners_parity_live_test.go": (
            "TestFindingsWinnersPayloadParityLive",
            "TestFindingsWinnersPayloadBackfillServesWithoutResweepLive",
            "TestRouteWinnersCompositeIndexAndGenericPlanLive",
        ),
        "go/internal/query/supply/chain/impact/grouped_inventory_postgres_live_test.go": (
            "TestGroupedInventoryStoreWinnersLive",
        ),
        "go/internal/query/supply/chain/impact/grouped_inventory_supports_live_test.go": (
            "TestGroupedInventorySupportsServesGrantsLive",
            "TestGroupedInventorySupportsEqualsTheCountRouteLive",
        ),
        "go/internal/query/supply/chain/impact/jit_scope_live_test.go": (
            "TestJITOffScopeIsTransactionLocalLive",
            "TestReadinessStoreJITOffIsTransactionLocalLive",
        ),
        "go/internal/query/supply/chain/impact/k8s_namespace_readmodel_live_test.go": (
            "TestK8sNamespaceReadModelDifferentialLive",
        ),
        "go/internal/query/supply/chain/impact/multi_support_parity_live_test.go": (
            "TestMultiSupportWinnersRecordsEverySupport",
            "TestMultiSupportScopedGrantDivergenceLive",
            "TestMultiSupportUnscopedRankFilterDivergenceLive",
            "TestMultiSupportProfileDivergenceLive",
        ),
        "go/internal/query/supply/chain/impact/readiness_both_anchor_plan_live_test.go": (
            "TestSupplyChainImpactReadinessBothAnchorPlanAndParityLive",
        ),
        "go/internal/query/supply/chain/impact/readiness_central_pin_live_test.go": (
            "TestReadinessExcludesCentralVersionPinsLive",
        ),
        "go/internal/query/supply/chain/impact/readiness_constraints_pin_live_test.go": (
            "TestReadinessExcludesConstraintsPinsFromGapLive",
        ),
        "go/internal/query/supply/chain/impact/readiness_container_identity_live_test.go": (
            "TestSupplyChainImpactReadinessMutableRefIncludesEveryCurrentDigestLive",
        ),
        "go/internal/query/supply/chain/impact/readiness_decomposed_parity_live_test.go": (
            "TestSupplyChainImpactReadinessDecomposedParityAndPlanLive",
        ),
        "go/internal/query/supply/chain/impact/readiness_exploitability_anchor_live_test.go": (
            "TestSupplyChainImpactReadinessExploitabilitySnapshotParityLive",
        ),
        "go/internal/query/supply/chain/impact/readiness_fetch_recency_live_test.go": (
            "TestReadinessAdvisoryFreshAfterSkippedUnchangedFetchLive",
            "TestReadinessAdvisoryStaleWhenNeverRefetchedLive",
            "TestReadinessKeepsAdvisorySourcesForARefusedShrinkFromTheExtractedCollectorLive",
            "TestReadinessGlobalLayoutWithoutLocalClaimColumnsUsesLegacyLive",
        ),
        "go/internal/query/supply/chain/impact/readiness_govulncheck_source_live_test.go": (
            "TestReadinessReportsGovulncheckSourceStateLive",
            "TestReadinessScopesGovulncheckWarningToItsModuleLive",
            "TestReadinessKeepsStoredGovulncheckSourceStateLive",
        ),
        "go/internal/query/supply/chain/impact/readiness_join_collapse_limit_live_test.go": (
            "TestReadinessJoinCollapseLimitIsTransactionLocalLive",
        ),
        "go/internal/query/supply/chain/impact/readiness_nvd_window_explain_live_test.go": (
            "TestSupplyChainImpactReadinessNVDWindowQueryPlanLive",
        ),
        "go/internal/query/supply/chain/impact/readiness_orphan_package_keys_live_test.go": (
            "TestReadinessIgnoresOrphanPackageKeysLive",
        ),
        "go/internal/query/supply/chain/impact/readiness_package_anchor_plan_live_test.go": (
            "TestSupplyChainImpactReadinessPackageAnchorLive",
        ),
        "go/internal/query/supply/chain/impact/readiness_package_consumption_scope_live_test.go": (
            "TestReadinessPackageNameFoldMatchesLowerASCIILive",
            "TestSupplyChainImpactReadinessPackageConsumptionScopeLive",
        ),
        "go/internal/query/supply/chain/impact/readiness_package_manifest_repo_scope_live_test.go": (
            "TestSupplyChainImpactReadinessPackageManifestRepoScopeQueryPlanLive",
            "TestSupplyChainImpactReadinessRepoArmScopeLive",
        ),
        "go/internal/query/supply/chain/impact/readiness_planner_skip_explain_live_test.go": (
            "TestSupplyChainImpactReadinessPlannerSkipQueryPlanLive",
        ),
        "go/internal/query/supply/chain/impact/readiness_pure_image_consumption_keys_live_test.go": (
            "TestSupplyChainImpactReadinessPureImageConsumptionKeyFenceLive",
        ),
        "go/internal/query/supply/chain/impact/readiness_release_scope_explain_live_test.go": (
            "TestSupplyChainImpactReadinessReleaseScopeQueryPlanLive",
            "TestSupplyChainImpactReadinessFleetProbePlanLive",
        ),
        "go/internal/query/supply/chain/impact/readiness_scan_tier_explain_live_test.go": (
            "TestSupplyChainImpactReadinessScanTierQueryPlanLive",
            "TestSupplyChainImpactReadinessScanTierOSPackageCountDoesNotFanOutLive",
            "TestSupplyChainImpactReadinessScanTierSupersededGenerationLive",
        ),
        "go/internal/query/supply/chain/impact/readiness_scan_tier_rescan_live_test.go": (
            "TestSupplyChainImpactReadinessScanTierRescannedScopeLive",
        ),
        "go/internal/query/supply/chain/impact/readiness_scanner_authorization_live_test.go": (
            "TestReadinessScannerSourceBindingAuthorizationLive",
        ),
        "go/internal/query/supply/chain/impact/readiness_target_resolution_os_live_test.go": (
            "TestSupplyChainImpactReadinessImageOSPackageTargetResolutionLive",
        ),
        "go/internal/query/supply/chain/impact/route_v_live_test.go": (
            "TestUnscopedExistenceFilterReadsEqualLegacyLive",
            "TestPreciseRouteIncludesTheKeyWhoseWinnerFailsPrecise",
            "TestUnscopedExistenceFilterPagesLikeLegacyLive",
            "TestUnscopedGroupedInventoryEqualsTheCountRouteLive",
            "TestPrecisePageStaysOnWinnersWhenTheSupportTableLagsLive",
            "TestWinnersEligibilityEqualsTheSupportsProbeLive",
        ),
        "go/internal/query/supply/chain/impact/route_v_plan_shape_live_test.go": (
            "TestRouteVReadsKeepTheirIndexedPlanShapeLive",
            "TestImageExplainKeepsItsIndexUnderAGenericPlanLive",
        ),
        "go/internal/query/supply/chain/impact/runtime_context_anchor_live_test.go": (
            "TestSupplyChainImpactRuntimeContextAnchoredUnionParityLive",
        ),
        "go/internal/query/supply/chain/impact/runtime_environment_store_live_test.go": (
            "TestRuntimeEnvironmentEvidenceHotDigestUsesArtifactIndexLive",
            "TestRuntimeEnvironmentEvidenceCurrentAuthorizedTruthMatrixLive",
            "TestRuntimeEnvironmentEvidenceManyPairsStayFactFirstLive",
        ),
        "go/internal/query/supply/chain/impact/runtime_filter_prune_live_test.go": (
            "TestSupplyChainImpactRuntimeFilterPruningIsBehaviorIdenticalLive",
            "TestSupplyChainImpactRuntimeFilterEnvPruneDifferentialLive",
        ),
        "go/internal/query/supply/chain/impact/supplement_kev_prefill_live_test.go": (
            "TestSupplementProbeKEVPreFillPickLive",
            "TestGroupedInventoryNullAndOmittedKEVSortLastLive",
        ),
        "go/internal/query/supply/chain/impact/supports_equality_live_test.go": (
            "TestSupportsCandidateListEqualsLegacyLive",
            "TestSupportsStoreServesGrantedListLive",
        ),
        "go/internal/query/supply/chain/impact/supports_plan_shape_live_test.go": (
            "TestSupportsCandidatePlanDrivesFromTheGrantLive",
        ),
        "go/internal/query/supply/chain/impact/suppression_paths_performance_live_test.go": (
            "TestSupplyChainSuppressionPathsPerformanceLive",
        ),
    },
}

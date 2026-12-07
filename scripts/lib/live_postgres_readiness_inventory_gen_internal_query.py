#!/usr/bin/env python3
"""Readiness enrollment for ./internal/query (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate-live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/query": {
        "go/internal/query/active_generation_dependency_count_live_test.go": (
            "TestRepositoryDependencyCountActiveGenerationLive",
            "TestRepositoryDependencyCountPlanLive",
            "TestRepositoryDependencyCountAcrossScopesLive",
        ),
        "go/internal/query/advisory_catalog_filtered_rollup_live_test.go": (
            "TestSupplyChainAdvisoryCatalogFilteredRollupMatchesLive",
        ),
        "go/internal/query/advisory_catalog_ghsa_newest_copy_live_test.go": (
            "TestSupplyChainAdvisoryCatalogServesNewestGHSACopyLive",
            "TestSupplyChainAdvisoryCatalogKeepsSupersededPackagesForPackagelessWinnerLive",
            "TestSupplyChainAdvisoryCatalogKeepsPackageOnlyScopePackagesLive",
        ),
        "go/internal/query/advisory_catalog_rollup_concurrency_explain_live_test.go": (
            "TestAdvisoryCatalogRollupConcurrencyAndExplainLive",
        ),
        "go/internal/query/advisory_catalog_rollup_live_test.go": (
            "TestAdvisoryCatalogRollupParityLive",
            "TestAdvisoryCatalogRollupTriggersAndDirtyDrainLive",
        ),
        "go/internal/query/aws_service_slice_isolation_live_test.go": (
            "TestAWSServiceSlicesMultiGenerationIsolationLive",
        ),
        "go/internal/query/cloud_resource_extended_summary_origin_live_test.go": (
            "TestCloudResourceExtendedEnrichmentSummaryOriginAndEXPLAINLive",
        ),
        "go/internal/query/cloud_resource_legacy_keys_postgres_live_test.go": (
            "TestCloudResourceListSuppressesHistoricalAppSyncKeysLive",
        ),
        "go/internal/query/code_topic_entity_name_first_live_test.go": (
            "TestInvestigateCodeTopicEntityNameFirstPostgresLive",
        ),
        "go/internal/query/code_topic_fleet_endpoint_live_test.go": (
            "TestCodeTopicFleetCapacityEndpointPostgresLive",
        ),
        "go/internal/query/code_topic_snapshot_export_endpoint_live_test.go": (
            "TestCodeTopicSnapshotExportQualificationEndpointPostgresLive",
        ),
        "go/internal/query/content_reader_dead_code_incoming_bound_live_test.go": (
            "TestDeadCodeIncomingEntityIDsActiveRunBoundLive",
            "TestCrossRepoDeadCodeConsumerCoverageLive",
        ),
        "go/internal/query/content_reader_dead_code_refresh_probe_live_test.go": (
            "TestCrossRepoDeadCodeConsumerCoverageRefreshIntentLive",
        ),
        "go/internal/query/content_reader_dead_code_root_paths_live_test.go": (
            "TestCrossRepoDeadCodeConsumerRootPathsLive",
        ),
        "go/internal/query/content_reader_entity_metadata_by_ids_live_test.go": (
            "TestEntityMetadataByIDsLive",
        ),
        "go/internal/query/content_reader_entity_search_unscoped_live_test.go": (
            "TestSearchEntitiesUnscopedMatchesOldStatementLive",
            "TestEntityUnscopedSearchPlanShapesLive",
            "TestSearchEntitiesUnscopedEdgeRowsAreExactLive",
        ),
        "go/internal/query/content_reader_file_contents_live_test.go": (
            "TestGetFileContentsMatchesSingleReadsLive",
            "TestGetFileContentsPlanUsesAnIndexLive",
        ),
        "go/internal/query/content_reader_nonblank_live_test.go": (
            "TestNonBlankRepoFilePathsMatchesTrimSpaceLive",
            "TestNonBlankSpaceSetMatchesGoOverEveryRuneLive",
        ),
        "go/internal/query/content_reader_php_config_live_test.go": (
            "TestPHPConfigKeysetLive",
        ),
        "go/internal/query/content_reader_repository_catalog_live_test.go": (
            "TestMatchRepositoriesByIDsLive",
            "TestMatchRepositoriesByIDsPlanLive",
        ),
        "go/internal/query/content_reader_search_like_escape_live_test.go": (
            "TestLikeEscapeDifferentialLive",
        ),
        "go/internal/query/content_reader_search_scoped_bitmap_probe_live_test.go": (
            "TestRareEmptySingleScopeBitmapInvestigationLive",
        ),
        "go/internal/query/content_reader_search_scoped_workbound_live_test.go": (
            "TestScopedSearchShippedDerivationGuard",
            "TestScopedSearchCustomGenericEquivalenceLive",
        ),
        "go/internal/query/content_reader_search_snippet_live_test.go": (
            "TestScopedSnippetMatchesOracle",
            "TestScopedSnippetFoldRowsExact",
            "TestScopedSnippetPosZeroOmitsWithoutError",
            "TestScopedSnippetLineFallbackBoundary",
            "TestScopedSnippetFoldLengthMatchesDeployedCollation",
            "TestScopedSearchSnippetPlanShape",
        ),
        "go/internal/query/content_reader_search_snippet_shapeb_live_test.go": (
            "TestSnippetReReadEnrichesExactHits",
            "TestSnippetReReadOmitsStaleKeys",
            "TestSnippetReReadTimeoutKeepsRows",
            "TestScopedSnippetMultiOutlierLimit200Within2s",
            "TestUnscopedSnippetEndToEnd",
        ),
        "go/internal/query/content_reader_search_unscoped_live_test.go": (
            "TestSearchFilesUnscopedMatchesOldStatementLive",
            "TestSearchFilesUnscopedCancelledTailResumesToExactAnswerLive",
            "TestUnscopedSearchPlanShapesLive",
            "TestSearchFilesUnscopedEdgeRowsAreExactLive",
            "TestSearchFilesUnscopedTailFilledPageKeepsMoreLive",
        ),
        "go/internal/query/content_reader_wide_window_live_test.go": (
            "TestWideWindowChunkPlansUseAnIndexLive",
            "TestWideWindowReadsMatchSingleReadsLive",
        ),
        "go/internal/query/documentation_facts_union_live_test.go": (
            "TestDocumentationFactsUnionMatchesLegacyAndUsesIndexesLive",
        ),
        "go/internal/query/readiness_committed_coverage_live_test.go": (
            "TestSupplyChainImpactReadinessAdvisoryDoesNotCertifyUncommittedCoverageLive",
            "TestSupplyChainImpactReadinessCommittedCoverageEdgesLive",
            "TestSupplyChainImpactReadinessCommittedCoverageSurvivesSkippedFetchLive",
            "TestSupplyChainImpactReadinessRolledBackGenerationCannotCertifyZeroLive",
        ),
        "go/internal/query/readiness_derived_release_fleet_live_test.go": (
            "TestSupplyChainImpactReadinessDerivedReleaseFleetLive",
        ),
        "go/internal/query/readiness_derived_release_scope_live_test.go": (
            "TestSupplyChainImpactReadinessDerivedReleaseCoverageLive",
        ),
        "go/internal/query/readiness_derived_skip_live_test.go": (
            "TestSupplyChainImpactReadinessPlannerSkippedPackageReportsSkipLive",
        ),
        "go/internal/query/readiness_derived_slice_live_test.go": (
            "TestSupplyChainImpactReadinessDerivedStateOnlyRulesLive",
        ),
        "go/internal/query/readiness_derived_source_keys_live_test.go": (
            "TestSupplyChainImpactReadinessDerivedRepositoryAcrossBatchScopesLive",
            "TestSupplyChainImpactReadinessDerivedKeyNormalizationLive",
            "TestSupplyChainImpactReadinessDerivedLegacyStateWithoutKeysLive",
            "TestSupplyChainImpactReadinessDerivedCVEAffectedPackagesDoNotOverflowLive",
        ),
        "go/internal/query/readiness_derived_source_live_test.go": (
            "TestSupplyChainImpactReadinessDerivedUnrelatedScopesDoNotOverflowLive",
            "TestSupplyChainImpactReadinessDerivedMissingScopeReadsPendingLive",
            "TestSupplyChainImpactReadinessDerivedNewestStateWinsLive",
            "TestSupplyChainImpactReadinessConfiguredOSVOverflowStillRefusesLive",
        ),
        "go/internal/query/readiness_derived_swift_os_live_test.go": (
            "TestSupplyChainImpactReadinessDerivedSwiftScopeMatchesLive",
            "TestSupplyChainImpactReadinessDerivedDistroScopeMatchesLive",
        ),
        "go/internal/query/readiness_ghsa_target_live_test.go": (
            "TestSupplyChainImpactReadinessGHSATargetKeepsUnrelatedCVEReadLive",
        ),
        "go/internal/query/readiness_ghsa_window_live_test.go": (
            "TestSupplyChainImpactReadinessGHSAWindowFreshnessLive",
        ),
        "go/internal/query/readiness_known_cve_coverage_live_test.go": (
            "TestSupplyChainImpactReadinessKnownCVECoverageLive",
            "TestSupplyChainImpactReadinessStaticWindowStaysHealthOnlyLive",
            "TestSupplyChainImpactReadinessLowercaseConfiguredCVELive",
        ),
        "go/internal/query/readiness_multi_cve_live_test.go": (
            "TestSupplyChainImpactReadinessMultiCVETargetSaysSoLive",
        ),
        "go/internal/query/readiness_nvd_window_live_test.go": (
            "TestSupplyChainImpactReadinessRollingWindowCoveredLive",
            "TestSupplyChainImpactReadinessRollingWindowAnchorSupersededLive",
        ),
        "go/internal/query/readiness_source_reconfiguration_live_test.go": (
            "TestSupplyChainImpactReadinessReconfiguredExactSelectorRefusesOldSuccessLive",
            "TestSupplyChainImpactReadinessMalformedCVEElementsRefuseCleanZeroLive",
            "TestSupplyChainImpactReadinessConflictingDuplicateScopeUnavailableLive",
            "TestSupplyChainImpactReadinessNVDConfiguredFallbackIdentityLive",
        ),
        "go/internal/query/readiness_source_scopes_live_test.go": (
            "TestSupplyChainImpactReadinessConfiguredSourceScopesLive",
            "TestSupplyChainImpactReadinessSelectorAndPendingScopeLive",
            "TestSupplyChainImpactReadinessScopeOverflowLive",
            "TestSupplyChainImpactReadinessGLADSnapshotKeepsEcosystemBoundaryLive",
            "TestSupplyChainImpactReadinessOSVEcosystemBoundaryLive",
            "TestSupplyChainImpactReadinessSnapshotRequiresSourceMatchLive",
            "TestSupplyChainImpactReadinessCoverageEligibilityLive",
            "TestSupplyChainImpactReadinessSuccessWithoutCommittedSnapshotLive",
            "TestSupplyChainImpactReadinessSuccessExpiresAtReadTimeLive",
            "TestSupplyChainImpactReadinessIncompleteSnapshotLive",
            "TestSupplyChainImpactReadinessTrimmedConfiguredSelectorLive",
            "TestSupplyChainImpactReadinessDerivedOnlyNullTargetsLive",
            "TestSupplyChainImpactReadinessMalformedSelectorRefusesCleanZeroLive",
            "TestSupplyChainImpactReadinessMalformedConfiguredTargetRefusesCleanZeroLive",
        ),
        "go/internal/query/readiness_source_snapshot_concurrent_live_test.go": (
            "TestSupplyChainImpactReadinessConcurrentReconfigurationUsesOneSnapshotLive",
        ),
        "go/internal/query/security_alert_collection_state_postgres_live_test.go": (
            "TestSecurityAlertCollectionStateSemanticsLive",
            "TestSecurityAlertCollectionStateBoundsLive",
            "TestSecurityAlertCollectionStatePlanLive",
        ),
        "go/internal/query/security_alert_reconciliation_queue_postgres_live_test.go": (
            "TestSecurityAlertReconciliationQueueStatesLive",
            "TestSecurityAlertReconciliationQueuePlanLive",
        ),
        "go/internal/query/security_alert_target_set_postgres_live_test.go": (
            "TestSecurityAlertTargetSetAllowlistChangeLive",
            "TestSecurityAlertTargetSetLegacyAndEmptyLive",
        ),
        "go/internal/query/security_alert_unread_state_postgres_live_test.go": (
            "TestSecurityAlertUnreadRepositoriesLive",
            "TestSecurityAlertUnreadRepositoriesPlanLive",
        ),
        "go/internal/query/state_resource_browse_live_test.go": (
            "TestIaCStateResourceLiveCassetteAndSharedAddressPagination",
        ),
        "go/internal/query/status_terraform_selection_live_test.go": (
            "TestStatusRoutesTerraformSelectionLive",
        ),
    },
}

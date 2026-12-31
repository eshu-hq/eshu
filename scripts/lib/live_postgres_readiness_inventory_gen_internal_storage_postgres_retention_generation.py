#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/retention/generation (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate/live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/retention/generation": {
        "go/internal/storage/postgres/retention/generation/batch_predrain_live_test.go": (
            "TestGenerationRetentionBatchPredrainKeepsScopeLockBoundedLive",
            "TestGenerationRetentionBatchPredrainCrashResumeKeepsExactCountsLive",
            "TestGenerationRetentionBatchPredrainDeltaFlipExcludesLive",
            "TestGenerationRetentionBatchPredrainConcurrentPassDefersLive",
        ),
        "go/internal/storage/postgres/retention/generation/chain_live_test.go": (
            "TestGenerationRetentionKeepsCumulativeDeltaBaseLive",
        ),
        "go/internal/storage/postgres/retention/generation/chunk_insert_wait_live_test.go": (
            "TestGenerationRetentionChunkPredrainConcurrentInsertLive",
        ),
        "go/internal/storage/postgres/retention/generation/chunk_live_test.go": (
            "TestGenerationRetentionChunkedDrainLive",
            "TestGenerationRetentionChunkStatementsRollBackLive",
            "TestGenerationRetentionChunkLockMissDropsSilentlyLive",
            "TestGenerationRetentionChunkPredrainEligibilityFlipStopsLive",
        ),
        "go/internal/storage/postgres/retention/generation/credential_payloads_live_test.go": (
            "TestGenerationRetentionPrunesCredentialCopiesByDefaultLive",
        ),
        "go/internal/storage/postgres/retention/generation/delta_base_live_test.go": (
            "TestGenerationRetentionDeltaBaseLive",
            "TestGenerationRetentionDeltaBaseSkipsUnactivatedNewerFullLive",
        ),
        "go/internal/storage/postgres/retention/generation/delta_base_relock_live_test.go": (
            "TestGenerationRetentionRelockKeepsFlippedDeltaChainLive",
        ),
        "go/internal/storage/postgres/retention/generation/fact_keys_live_test.go": (
            "TestGenerationRetentionNormalPruneLeavesNoOrphanFactKeysLive",
            "TestGenerationRetentionChunkDrainLeavesNoOrphanFactKeysLive",
            "TestGenerationRetentionRefusesWithoutValidFactKeyIndexLive",
        ),
        "go/internal/storage/postgres/retention/generation/fact_keys_plan_live_test.go": (
            "TestGenerationRetentionFactKeyStatementsPrepareLive",
            "TestGenerationRetentionFactKeyPlansStayOnPartitionIndexLive",
        ),
        "go/internal/storage/postgres/retention/generation/hard_ceiling_live_test.go": (
            "TestGenerationRetentionHardCeilingLive",
        ),
        "go/internal/storage/postgres/retention/generation/large_fixture_live_test.go": (
            "TestGenerationRetentionStoreLargeFixtureLive",
        ),
        "go/internal/storage/postgres/retention/generation/relock_live_test.go": (
            "TestGenerationRetentionPrescreenChunksOverFactGenerationsLive",
            "TestGenerationRetentionPrescreenProbesFactIndexLive",
            "TestGenerationRetentionTargetedLockPlanShapeLive",
            "TestGenerationRetentionTargetedLockEvalPlanQualDropsRacedMembersLive",
        ),
        "go/internal/storage/postgres/retention/generation/relock_uncovered_live_test.go": (
            "TestGenerationRetentionRelockDropsNewlyUncoveredWriterLive",
        ),
        "go/internal/storage/postgres/retention/generation/row_counts_10512_live_test.go": (
            "TestGenerationRetentionRowCountPlansStayOnGenerationIndexesLive",
            "TestGenerationRetentionPackageKeyCountsMatchFactJoinOnCleanKeysLive",
            "TestGenerationRetentionRefusesWithoutValidIntentsGenerationIndexLive",
        ),
        "go/internal/storage/postgres/retention/generation/row_counts_10525_live_test.go": (
            "TestGenerationRetentionWorkItemsPlansStayOnGenerationIndexLive",
            "TestGenerationRetentionWorkCountsMatchCascadeEnvelopeLive",
            "TestGenerationRetentionRefusesWithoutValidWorkItemsGenerationIndexLive",
            "TestGenerationRetentionWorkIndexCycleIgnoresHeldForeignWorkLockLive",
        ),
        "go/internal/storage/postgres/retention/generation/samesha_live_test.go": (
            "TestGenerationRetentionSameSHALockstepLive",
            "TestGenerationRetentionSameSHAPrunesOldestKeepsNewestLive",
            "TestGenerationRetentionCoveredNeverActivatedPrunesPastCeilingLive",
        ),
        "go/internal/storage/postgres/retention/generation/search_index_live_test.go": (
            "TestGenerationRetentionPredeletesSearchIndexBeforeTheScopeLockLive",
            "TestGenerationRetentionAdmitsOnlyDrainedGenerationsLive",
            "TestGenerationRetentionAdmitSkipsAGenerationWhoseLockIsHeldLive",
            "TestGenerationRetentionPruneLeavesAGenerationWhoseLockIsHeldBeforeThePassLive",
            "TestGenerationRetentionCandidateReadQueryPreparesLive",
            "TestGenerationFreshnessFailsClosedForAPrunedGenerationLive",
        ),
        "go/internal/storage/postgres/retention/generation/smart_retention_live_test.go": (
            "TestGenerationRetentionSmartRetentionPlanProofLive",
            "TestGenerationRetentionSmartRetentionPerClassAndFailedLive",
            "TestGenerationRetentionSmartRetentionWinnersParityLive",
            "TestGenerationRetentionSupportsPredrainConcurrencyLive",
        ),
        "go/internal/storage/postgres/retention/generation/terms_foreign_key_live_test.go": (
            "TestGenerationRetentionPrunesWithoutTheTermsForeignKeyLive",
            "TestGenerationRetentionLateTermsWriterLeavesASweptInvisibleOrphanLive",
        ),
        "go/internal/storage/postgres/retention/generation/uncovered_writer_live_test.go": (
            "TestGenerationRetentionKeepsUncoveredWritersLive",
        ),
    },
}

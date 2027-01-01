#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate/live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres": {
        "go/internal/storage/postgres/alert_fanout_cursor_live_test.go": (
            "TestSecurityAlertFanoutCursorLive",
        ),
        "go/internal/storage/postgres/alert_read_state_commit_live_test.go": (
            "TestSecurityAlertReadStateLiveCommit",
        ),
        "go/internal/storage/postgres/alert_read_state_concurrency_live_test.go": (
            "TestSecurityAlertReadStateLiveConcurrency",
        ),
        "go/internal/storage/postgres/alert_reconciliation_partition_read_live_test.go": (
            "TestListSecurityAlertPartitionFactsParityAndPlanLive",
        ),
        "go/internal/storage/postgres/alert_shard_retirement_live_test.go": (
            "TestShardRetirementLive",
        ),
        "go/internal/storage/postgres/alert_shard_split_merge_live_test.go": (
            "TestShardSplitMergeLive",
        ),
        "go/internal/storage/postgres/blockage_holder_live_test.go": (
            "TestReducerConflictBlockageNamesHolderDomain",
            "TestActiveWorkSummaryHolderLookupScansLeasesOnce",
        ),
        "go/internal/storage/postgres/changed_since_delta_active_live_test.go": (
            "TestChangedSinceFullToDeltaActiveOverlayLive",
            "TestDeltaActiveNoRegressionExplainLive",
        ),
        "go/internal/storage/postgres/class_columns_live_test.go": (
            "TestWorkflowClaimClassColumnsRoundTrip",
            "TestWorkflowClaimClassColumnsBackfill",
        ),
        "go/internal/storage/postgres/content_files_language_covering_index_replay_live_test.go": (
            "TestContentFilesLanguageCoveringIndexReplayConvergesLive",
        ),
        "go/internal/storage/postgres/coordinator_claim_plane_live_test.go": (
            "TestCoordinatorSnapshotFromClaimPlaneLive",
        ),
        "go/internal/storage/postgres/corpus_reopen_narrow_live_test.go": (
            "TestNarrowedReopenFingerprintGateLive",
        ),
        "go/internal/storage/postgres/credential_cleanup_entity_guard_live_test.go": (
            "TestCredentialCleanupEntityUnderPostWatermarkFileLive",
        ),
        "go/internal/storage/postgres/credential_cleanup_purge_live_test.go": (
            "TestCredentialCleanupPurgeFromThePageLive",
        ),
        "go/internal/storage/postgres/credential_cleanup_purge_revision_live_test.go": (
            "TestCredentialCleanupPurgeBumpsSearchRevisionsLive",
        ),
        "go/internal/storage/postgres/credential_cleanup_race_live_test.go": (
            "TestCredentialCleanupPurgeRacesTheContentWriterLive",
            "TestCredentialCleanupPurgeABRacesTheSearchDocumentWriterLive",
            "TestCredentialCleanupPurgeABGuardRemovalDeletesRebuiltLive",
        ),
        "go/internal/storage/postgres/dead_letter_recovery_lock_order_live_test.go": (
            "TestPoisonRecoveryHeldRowRaceLive",
            "TestPoisonRecoveryDropsRowChangedBeforeItsLockLive",
            "TestPoisonRecoveryConcurrentWithReplaysNeverDeadlockLive",
        ),
        "go/internal/storage/postgres/deferred_partition_load_cost_live_test.go": (
            "TestDeferredPartitionLoadCostLive",
        ),
    },
}

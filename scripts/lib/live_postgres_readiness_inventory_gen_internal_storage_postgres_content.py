#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/content (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate/live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/content": {
        "go/internal/storage/postgres/content/guard_bench_live_test.go": (
            "TestContentFileUpsertGuardReplayBenchLive",
            "TestContentFileUpsertGuardChangedBatchBenchLive",
        ),
        "go/internal/storage/postgres/content/guard_columns_live_test.go": (
            "TestContentFileUpsertGuardColumnsLive",
            "TestContentFileUpsertGuardUnchangedReplayWritesNoRowWALLive",
        ),
        "go/internal/storage/postgres/content/guard_concurrency_live_test.go": (
            "TestContentFileUpsertGuardConcurrentWritersLive",
            "TestContentFileUpsertGuardRechecksAgainstCommittedRowLive",
        ),
        "go/internal/storage/postgres/content/guard_contract_live_test.go": (
            "TestContentWriterRejectsDuplicatePathInBatchLive",
            "TestContentFileUpsertBatchAcceptsSamePathInDifferentReposLive",
            "TestContentFileUpsertGuardSkippedStatementFiresStatementTriggersLive",
        ),
        "go/internal/storage/postgres/content/guard_live_test.go": (
            "TestContentFileUpsertGuardUnchangedReplayLeavesRowsUntouchedLive",
            "TestContentFileUpsertGuardChangedFileStillUpdatesLive",
        ),
        "go/internal/storage/postgres/content/metadata_only_hot_live_test.go": (
            "TestContentWriterMetadataOnlyRewriteIsHOTLive",
            "TestContentWriterUnobservedRewriteIsHOTLive",
            "TestContentWriterUnchangedReplayStaysHOTLive",
            "TestContentWriterObservedAndUnobservedRewriteAlikeLive",
            "TestContentWriterMetadataOnlyConcurrentNoTornRowsLive",
        ),
        "go/internal/storage/postgres/content/metadata_only_redarm_live_test.go": (
            "TestContentWriterMetadataOnlyIndexedAtMoveIsNotHOTLive",
        ),
        "go/internal/storage/postgres/content/policy_findings_live_test.go": (
            "TestContentPolicyKeepsEveryRawFindingLive",
        ),
        "go/internal/storage/postgres/content/policy_raw_rows_live_test.go": (
            "TestContentPolicyRawRowsHealsAfterTheNextGeneration",
            "TestContentPolicyRawRowsIsZeroWithoutAPolicy",
        ),
        "go/internal/storage/postgres/content/store_metadata_only_live_test.go": (
            "TestContentStoreSingleRowMetadataOnlyPreservesIndexedAtLive",
        ),
        "go/internal/storage/postgres/content/upsert_outcome_bench_live_test.go": (
            "TestContentFileUpsertOutcomePreReadCostLive",
        ),
        "go/internal/storage/postgres/content/upsert_outcome_live_test.go": (
            "TestContentFileUpsertOutcomeMatchesRowVersionsLive",
            "TestContentFileUpsertOutcomeProxyLimitLive",
            "TestContentFileOutcomePreReadTakesNoLockLive",
            "TestContentFileUpsertObserversDoNotChangeRowsLive",
            "TestContentFileUpsertOutcomeConcurrentWritersLive",
        ),
        "go/internal/storage/postgres/content/upsert_outcome_write_bench_live_test.go": (
            "TestContentFileUpsertOutcomeWriteCostLive",
        ),
    },
}

#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/collector (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate/live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/collector": {
        "go/internal/storage/postgres/collector/evidence_summary_incremental_live_test.go": (
            "TestCollectorEvidenceIncrementalRefreshMatchesFullResweepLive",
            "TestLastFullCollectorEvidenceMaterializedAtEmptyLive",
        ),
        "go/internal/storage/postgres/collector/evidence_summary_incremental_plan_live_test.go": (
            "TestCollectorEvidenceIncrementalRefreshPlanLive",
        ),
        "go/internal/storage/postgres/collector/evidence_summary_read_live_test.go": (
            "TestCollectorFactEvidenceSummaryReadMatchesLateralLive",
        ),
        "go/internal/storage/postgres/collector/instance_canonical_configuration_live_test.go": (
            "TestCanonicalConfigurationMatchesPostgresJSONBLive",
        ),
        "go/internal/storage/postgres/collector/instance_projection_list_live_test.go": (
            "TestCollectorInstanceProjectionTerminalFailureListEqualsCoreLive",
        ),
        "go/internal/storage/postgres/collector/instance_projection_live_test.go": (
            "TestCollectorInstanceProjectionReaderGrantAndSetEqualityLive",
            "TestCollectorInstanceProjectionUpsertConflictBranchLive",
            "TestCollectorInstanceProjectionMigrationRewriteTimingLive",
        ),
        "go/internal/storage/postgres/collector/terminal_failure_ack_live_test.go": (
            "TestTerminalFailureAckStoreRefusalsLive",
            "TestTerminalFailureAckStoreRecordsAndSuppressesLive",
            "TestTerminalFailureAckStoreConcurrentLive",
            "TestTerminalFailureAckStoreRacesFailureWritesLive",
        ),
        "go/internal/storage/postgres/collector/terminal_failure_list_live_test.go": (
            "TestTerminalFailureListSemanticsLive",
            "TestTerminalFailureListPagesAreDisjointLive",
            "TestTerminalFailureListNeverCarriesMessageOrReasonLive",
            "TestTerminalFailureListUsesTheWindowIndexLive",
            "TestCollectorFailureDiscoveryAcknowledgeLoopLive",
        ),
        "go/internal/storage/postgres/collector/terminal_failure_projected_live_test.go": (
            "TestProjectedTerminalFailureStoreEqualsCoreLive",
            "TestProjectedTerminalFailureStoreFailsClosedLive",
        ),
    },
}

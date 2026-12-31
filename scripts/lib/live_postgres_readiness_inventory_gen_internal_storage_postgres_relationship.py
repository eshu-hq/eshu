#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/relationship (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate/live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/relationship": {
        "go/internal/storage/postgres/relationship/activation_wake_live_test.go": (
            "TestReplayOfDeadLetteredProductionItemIsNotACollisionLive",
            "TestActivationWakesOwnGateConsumersLive",
        ),
        "go/internal/storage/postgres/relationship/activation_wake_race_live_test.go": (
            "TestActivationWaitsForAnInflightFinalFailLive",
            "TestFinalFailAfterTheActivationLockIsWokenLive",
            "TestActivationLockTimeoutFailsRetryablyLive",
        ),
        "go/internal/storage/postgres/relationship/generations_active_idx_live_test.go": (
            "TestRelationshipGenerationsActiveIdxLive",
        ),
        "go/internal/storage/postgres/relationship/resolved_retention_fingerprint_live_test.go": (
            "TestResolvedRelationshipsRetentionFingerprintLive",
        ),
        "go/internal/storage/postgres/relationship/store_completion_wake_11875_live_test.go": (
            "TestCompletionWakeConcurrentWorkloadOverlapAndUnfingerprintedLive",
            "TestCompletionWakeContentionBoundedNonCountingToStaleDeadLetterLive",
        ),
        "go/internal/storage/postgres/relationship/store_completion_wake_contention_live_test.go": (
            "TestCompletionWakeLockTimeoutClassifiedLive",
            "TestCompletionWakeEvalPlanQualDropsReopenedRowLive",
            "TestCompletionWakeConcurrentWithMaintenanceAndClaimLive",
            "TestCompletionWakeMetricsLive",
        ),
        "go/internal/storage/postgres/relationship/store_completion_wake_live_test.go": (
            "TestCompletionWakeFloorMissingAndUnchangedLive",
            "TestCompletionWakeRunningItemReplayBitLive",
            "TestCompletionWakeClaimedMissingFingerprintNotFlaggedLive",
            "TestCompletionWakeRetryConvergesAfterLostWakeLive",
        ),
        "go/internal/storage/postgres/relationship/store_restricted_fence_live_test.go": (
            "TestRestrictedFenceBlockingScopesLive",
            "TestRestrictedFenceReadMatchesGlobalLive",
            "TestRestrictedFenceEliminatesDuplicateSubplanAndPreservesEquivalenceLive",
        ),
    },
}

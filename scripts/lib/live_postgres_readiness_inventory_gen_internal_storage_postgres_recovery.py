#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/recovery (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate/live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/recovery": {
        "go/internal/storage/postgres/recovery/refinalize_delta_active_fence_live_test.go": (
            "TestRefinalizeDeltaActiveRollsBackReindexWithTheTransaction",
            "TestRefinalizeDeltaActiveReindexLockContention",
        ),
        "go/internal/storage/postgres/recovery/refinalize_delta_active_live_test.go": (
            "TestRefinalizeDeltaActiveRequestsFullReindex",
            "TestRefinalizeDeltaActiveConvergesAcrossTwoCalls",
        ),
        "go/internal/storage/postgres/recovery/refinalize_fence_admission_live_test.go": (
            "TestRefinalizeFenceAdmissionDeadlineStopsAfterFenceAcquire",
            "TestRefinalizeFenceAdmissionPersistentHolderExhaustsWithoutConvoy",
            "TestRefinalizeFenceAdmissionBoundsRetryBegin",
            "TestRefinalizeFenceAdmissionCallerCancellation",
            "TestRefinalizeFenceAdmissionWriteAndCommitFailuresKeepTheirCauses",
        ),
        "go/internal/storage/postgres/recovery/refinalize_lock_convoy_live_test.go": (
            "TestRefinalizeFenceDoesNotConvoyUnrelatedQueueWrite",
            "TestRefinalizeFenceRetryBudgetIncludesReducerDrain",
        ),
        "go/internal/storage/postgres/recovery/replay_lock_order_interleave_live_test.go": (
            "TestRecoveryReplayTwoSessionsBlockOneWayLive",
            "TestRecoveryReplayHeldRowRaceLive",
            "TestRecoveryReplayDropsRowChangedBeforeItsLockLive",
        ),
        "go/internal/storage/postgres/recovery/replay_lock_order_live_test.go": (
            "TestRecoveryReplayConcurrentReplaysNeverDeadlockLive",
        ),
        "go/internal/storage/postgres/recovery/row_fence_concurrency_live_test.go": (
            "TestRowFenceConcurrencyAllowsUnrelatedScopesAndFencesTargetLive",
            "TestRowFenceExpiredProjectorHeartbeatRejectsAfterSupersedeLive",
            "TestRowFencePhantomReducerEnqueueRestartsAndConvergesLive",
            "TestRowFenceExplainAtScaleLive",
            "TestRowFenceRetirementAdvisoryBlocksTargetEnqueueAllowsUnrelatedLive",
            "TestRowFenceRefinalizeAdvisoryBlocksTargetEnqueueAllowsUnrelatedLive",
            "TestRowFenceRollingUpgradePhantomLiveLeaseCaughtByBothFencesLive",
        ),
    },
}

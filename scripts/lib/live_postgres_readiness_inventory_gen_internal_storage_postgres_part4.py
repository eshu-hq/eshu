#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate/live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres": {
        "go/internal/storage/postgres/recovery_replay_lock_order_interleave_live_test.go": (
            "TestRecoveryReplayTwoSessionsBlockOneWayLive",
            "TestRecoveryReplayHeldRowRaceLive",
            "TestRecoveryReplayDropsRowChangedBeforeItsLockLive",
        ),
        "go/internal/storage/postgres/recovery_replay_lock_order_live_test.go": (
            "TestRecoveryReplayConcurrentReplaysNeverDeadlockLive",
        ),
        "go/internal/storage/postgres/recovery_row_fence_concurrency_live_test.go": (
            "TestRowFenceConcurrencyAllowsUnrelatedScopesAndFencesTargetLive",
            "TestRowFenceExpiredProjectorHeartbeatRejectsAfterSupersedeLive",
            "TestRowFencePhantomReducerEnqueueRestartsAndConvergesLive",
            "TestRowFenceExplainAtScaleLive",
            "TestRowFenceRetirementAdvisoryBlocksTargetEnqueueAllowsUnrelatedLive",
            "TestRowFenceRefinalizeAdvisoryBlocksTargetEnqueueAllowsUnrelatedLive",
            "TestRowFenceRollingUpgradePhantomLiveLeaseCaughtByBothFencesLive",
        ),
        "go/internal/storage/postgres/reducer_claim_sweep_lock_order_live_test.go": (
            "TestReducerClaimSweepAndReplayBlockOneWayLive",
            "TestReducerClaimSweepHeldRowRaceLive",
            "TestReducerClaimSweepConcurrentWithReplaysNeverDeadlockLive",
            "TestReducerClaimSweepKeepsActiveGenerationRowsLive",
            "TestReducerClaimSweepDropsRowClaimedBeforeItsLockLive",
        ),
        "go/internal/storage/postgres/reducer_fact_owner_live_test.go": (
            "TestReducerFactStatementsRefuseAForeignScopeRowLive",
            "TestReducerFactOwnerRaceTwoScopesLive",
            "TestEnqueueRefusesAForeignIntentWorkItemIDLive",
        ),
        "go/internal/storage/postgres/reducer_fact_owner_plan_live_test.go": (
            "TestReducerOwnerLegPreStatementsAreDerived",
            "TestReducerOwnerLegCostLive",
        ),
        "go/internal/storage/postgres/reducer_superseded_null_active_11703_live_test.go": (
            "TestReducerSupersededNullActiveClaimAndSweepLive",
            "TestReducerSupersededNullActiveEvalPlanQualAndConcurrencyLive",
            "TestActiveFactWorkItemsNullActiveSupersededParityLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_backward_evidence_contention_live_test.go": (
            "TestBackwardEvidenceWakeContentionLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_backward_evidence_live_test.go": (
            "TestBackwardEvidenceParkThenPublishWakesLive",
            "TestBackwardEvidencePublishThenParkReopensLive",
            "TestBackwardEvidenceUnrelatedPublishesStayParkedLive",
            "TestBackwardEvidenceOverlapPostCommitRewakeLive",
            "TestBackwardEvidenceMissedWakeAuditReopensLive",
            "TestBackwardEvidenceWokenRowConvergesLive",
            "TestBackwardEvidenceOverlapWithoutRewakeStrandsUntilAuditLive",
            "TestBackwardEvidenceDeferralMarkerRoundTripLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_narrow_interleave_live_test.go": (
            "TestWaitParkDuringInFlightActivationIsWokenLive",
        ),
        "go/internal/storage/postgres/reducer_waiting_phase_park_race_live_test.go": (
            "TestWaitingPhasePublishParkInterleaveLive",
            "TestWaitingPhasePublishParkContentionLive",
        ),
        "go/internal/storage/postgres/reducer_work_item_id_transition_live_test.go": (
            "TestReducerWorkItemIDLegacyTransitionLive",
        ),
    },
}

#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/readiness/wait (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate-live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/readiness/wait": {
        "go/internal/storage/postgres/readiness/wait/reducer_waiting_ack_contention_live_test.go": (
            "TestWaitingAckParkContentionLive",
        ),
        "go/internal/storage/postgres/readiness/wait/reducer_waiting_ack_park_race_live_test.go": (
            "TestWaitingAckParkInterleaveLive",
            "TestWaitingAckParkOrdersLive",
            "TestWaitingAckCrashResidualAuditLive",
        ),
        "go/internal/storage/postgres/readiness/wait/reducer_waiting_audit_resolved_live_test.go": (
            "TestWaitingAuditResolvedCounterLive",
        ),
        "go/internal/storage/postgres/readiness/wait/reducer_waiting_cross_scope_orders_live_test.go": (
            "TestCrossScopeProducerBothOrdersLive",
            "TestCrossScopeProducerMultiProducerLive",
            "TestCrossScopeProducerWakeNonInterferenceLive",
        ),
        "go/internal/storage/postgres/readiness/wait/reducer_waiting_cross_scope_park_live_test.go": (
            "TestCrossScopeProducerWaitParksDomainOnlyLive",
            "TestCrossScopeProducerWaitReopensOnReducerAckLive",
            "TestCrossScopeProducerWaitReopensOnProjectorActivationLive",
            "TestCrossScopeProducerAuditSatisfiesQuiescentWaitLive",
            "TestCrossScopeProducerWaitForCauseThreadsDomainsLive",
        ),
        "go/internal/storage/postgres/readiness/wait/reducer_waiting_cross_scope_race_live_test.go": (
            "TestCrossScopeProducerConcurrentWakeRaceLive",
        ),
        "go/internal/storage/postgres/readiness/wait/reducer_waiting_ec2_exact_live_test.go": (
            "TestEC2ExactWaitStaysParkedUntilEC2PhaseCommitsLive",
            "TestEC2CoarseLegacyWaitStillWakesOnPhaseUpsertLive",
            "TestStatusBlockageExemptsObservabilityOnlyIntentsLive",
            "TestSecretsIAMTargetWaitIgnoresPhasePublishLive",
        ),
        "go/internal/storage/postgres/readiness/wait/reducer_waiting_key_bound_converge_live_test.go": (
            "TestWideVerdictWaitersConvergeUnderContentionLive",
        ),
        "go/internal/storage/postgres/readiness/wait/reducer_waiting_key_bound_live_test.go": (
            "TestFailParksAWideVerdictSetLive",
            "TestServiceSurvivesAWideVerdictDeferralLive",
            "TestOldShapeWideWaitRowStillWakesAndAuditsLive",
        ),
        "go/internal/storage/postgres/readiness/wait/reducer_waiting_live_test.go": (
            "TestWaitingSetAsideParksWithBackstopLive",
            "TestWaitingBothOrdersEquivalenceLive",
            "TestWaitingAuditFindsMissedWakeLive",
        ),
        "go/internal/storage/postgres/readiness/wait/reducer_waiting_narrow_bound_live_test.go": (
            "TestNarrowedWaitLargeFenceParksThroughFailLive",
            "TestNarrowedWaitWorstCaseKeyFitsLive",
            "TestNarrowedWaitPrefixWakeSelectivityLive",
            "TestNarrowedWaitAdversarialOrderConvergesLive",
            "TestNarrowedWaitAuditReopensClearedPrefixLive",
        ),
        "go/internal/storage/postgres/readiness/wait/reducer_waiting_narrow_cutkey_race_live_test.go": (
            "TestNarrowedWaitCutKeyRacesActivationLive",
        ),
        "go/internal/storage/postgres/readiness/wait/reducer_waiting_narrow_live_test.go": (
            "TestNarrowedWaitSelectiveWakeLive",
            "TestNarrowedWaitAuditReopensSatisfiedLive",
            "TestNarrowedWaitConcurrentConvergenceLive",
        ),
        "go/internal/storage/postgres/readiness/wait/reducer_waiting_race_live_test.go": (
            "TestWaitingConcurrentClaimAndWakeLive",
            "TestWaitingDeferShareImprovementLive",
        ),
        "go/internal/storage/postgres/readiness/wait/reducer_waiting_relationship_park_race_live_test.go": (
            "TestWaitingRelationshipActivationParkInterleaveLive",
            "TestWaitingRelationshipActivationParkContentionLive",
        ),
        "go/internal/storage/postgres/readiness/wait/reducer_waiting_rendezvous_contended_live_test.go": (
            "TestRendezvousContendedLatencyLive",
        ),
        "go/internal/storage/postgres/readiness/wait/reducer_waiting_rendezvous_live_test.go": (
            "TestParkWaitingOnOneScopeDoesNotStallAnotherScopesActivationLive",
            "TestParkWithManyBlockingScopesTakesBoundedLocksLive",
        ),
        "go/internal/storage/postgres/readiness/wait/reducer_waiting_winners_park_race_live_test.go": (
            "TestWaitingWinnersKeyedParkInterleaveLive",
            "TestWaitingWinnersShardedParkInterleaveLive",
            "TestWaitingWinnersFullRebuildParkInterleaveLive",
            "TestWaitingWinnersParkContentionLive",
        ),
        "go/internal/storage/postgres/readiness/wait/reducer_waiting_winners_wake_live_test.go": (
            "TestWinnersKeyedTickWakesParkedAdvisoryWaitLive",
            "TestWinnersAuditReopenedWaitConvergesOnNextTickLive",
        ),
    },
}

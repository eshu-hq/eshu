#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/queue/projector (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate-live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/queue/projector": {
        "go/internal/storage/postgres/queue/projector/ack_obsolete_marker_live_test.go": (
            "TestProjectorAckSeesLockTimeMarkerTruth",
            "TestProjectorAckObsoleteSkipsFencedBusyScope",
            "TestProjectorAckMarkerCommitRace",
        ),
        "go/internal/storage/postgres/queue/projector/claim_full_guard_contention_live_test.go": (
            "TestProjectorClaimFullGuardContention",
        ),
        "go/internal/storage/postgres/queue/projector/claim_full_guard_epq_live_test.go": (
            "TestProjectorClaimDropsFullHolderClaimedAfterSnapshot",
            "TestProjectorClaimFullGuardAgreesWithFenceAcrossClocks",
        ),
        "go/internal/storage/postgres/queue/projector/claim_full_guard_live_test.go": (
            "TestProjectorClaimFullSurvivesNewerDelta",
            "TestProjectorClaimFailedFullStillHoldsDelta",
            "TestProjectorClaimHoldsDeltaBehindBackoffFull",
            "TestProjectorClaimRunsDriftedFullBeforeNewerDelta",
            "TestProjectorClaimStillSupersedesFullBehindNewerFull",
            "TestProjectorClaimStillSupersedesDeltaBehindNewerDelta",
            "TestProjectorClaimClaimsDeltaBehindTerminalFull",
            "TestProjectorAckStillSupersedesFullBehindAckedDelta",
        ),
        "go/internal/storage/postgres/queue/projector/claim_full_guard_plan_live_test.go": (
            "TestProjectorClaimFullGuardPlanShape",
            "TestProjectorClaimFullGuardPlanShapeAtScale",
            "TestProjectorClaimFullGuardLockSet",
        ),
        "go/internal/storage/postgres/queue/projector/claim_marked_guard_contention_live_test.go": (
            "TestProjectorClaimMarkedGuardContention",
        ),
        "go/internal/storage/postgres/queue/projector/claim_marked_guard_epq_live_test.go": (
            "TestProjectorClaimSweepSkipsGenerationLockedByMarkerTxn",
            "TestProjectorClaimDropsHolderClaimedAfterSnapshot",
            "TestProjectorClaimGuardAgreesWithFenceAcrossClocks",
            "TestProjectorClaimMarkerSweepRace",
        ),
        "go/internal/storage/postgres/queue/projector/claim_marked_guard_interleave_live_test.go": (
            "TestProjectorClaimRetryAgainstNewerInterleave",
        ),
        "go/internal/storage/postgres/queue/projector/claim_marked_guard_live_test.go": (
            "TestProjectorClaimHoldsNewerBehindInvisibleMarkedRetry",
            "TestProjectorClaimRunsVisibleMarkedRetryBeforeNewer",
            "TestProjectorClaimStillSupersedesUnmarkedStaleGeneration",
            "TestProjectorClaimClaimsNewerBehindTerminalMarkedGeneration",
            "TestProjectorAckKeepsMarkedObsoleteGeneration",
            "TestProjectorAckStillSupersedesUnmarkedObsoleteGeneration",
        ),
        "go/internal/storage/postgres/queue/projector/claim_marked_guard_plan_live_test.go": (
            "TestProjectorClaimMarkedGuardPlanShape",
            "TestProjectorClaimMarkedGuardPlanShapeAtScale",
            "TestProjectorClaimMarkedGuardLockSet",
        ),
        "go/internal/storage/postgres/queue/projector/claim_marker_fence_live_test.go": (
            "TestMarkProjectionWriteStartedFenceSync",
            "TestMarkProjectionWriteStartedMissingFenceRefuses",
        ),
        "go/internal/storage/postgres/queue/projector/duplicate_enqueue_proof_live_test.go": (
            "TestProjectorEnqueueCollapsesConcurrentDuplicateWorkItems",
            "TestProjectorEnqueueAdmitsDisjointGenerationsConcurrently",
        ),
        "go/internal/storage/postgres/queue/projector/osv_slot_supersession_live_test.go": (
            "TestProjectorAckSupersedesSlotScopePredecessor",
        ),
        "go/internal/storage/postgres/queue/projector/slot_scope_ack_live_test.go": (
            "TestProjectorAckLeavesOneActiveGenerationPerSlotScope",
        ),
        "go/internal/storage/postgres/queue/projector/source_fairness_live_test.go": (
            "TestProjectorQueueClaimOrdersBySourceFairness",
            "TestProjectorQueueClaimDoesNotFillWorkersFromOneNoisySource",
            "TestReducerQueueBatchClaimOrdersBySourceFairnessWithinDomain",
            "TestReducerQueueBatchDoesNotStarveNewerSourceWithinDomain",
        ),
        "go/internal/storage/postgres/queue/projector/source_paced_live_test.go": (
            "TestProjectorQueueSourcePacedLiveCycle",
            "TestProjectorQueueSourcePacedKeepsAdmissionBudgetLive",
            "TestProjectorQueueSourcePacedMigration333AppliesLive",
            "TestProjectorQueueReplayAfterSourcePacedWaitsGivesThreeClaimsLive",
            "TestProjectorQueueSourcePacedReleaseHoldsNoWorkerLive",
        ),
        "go/internal/storage/postgres/queue/projector/zombie_heal_graph_live_test.go": (
            "TestProjectorZombieHealRestoresCanonicalNodesLive",
        ),
        "go/internal/storage/postgres/queue/projector/zombie_heal_live_test.go": (
            "TestProjectorRefusalHealsMarkedSupersededGeneration",
            "TestProjectorRepeatedRefusalsOpenOneActiveRow",
            "TestProjectorConcurrentHealsOpenOneActiveRow",
            "TestProjectorRefusalSkipsHealWithoutWriteMarker",
            "TestProjectorSupersededByNewerSkipsHeal",
            "TestProjectorRefusalSkipsHealWithoutActiveGeneration",
            "TestProjectorRefusalSkipsHealWhenActiveRowInFlight",
        ),
    },
}

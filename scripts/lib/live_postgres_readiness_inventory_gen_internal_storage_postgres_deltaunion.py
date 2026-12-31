#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/deltaunion (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate/live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/deltaunion": {
        "go/internal/storage/postgres/deltaunion/base_live_test.go": (
            "TestResolveDeltaBasesMatchesPerScopeRuleLive",
        ),
        "go/internal/storage/postgres/deltaunion/chain_live_test.go": (
            "TestChainedDeltaProjectsOverNewestFullLive",
        ),
        "go/internal/storage/postgres/deltaunion/chain_proof_live_test.go": (
            "TestChainedDeltaUnionMatchesFullAtHeadLive",
            "TestBurstDeltaRefusedThenCumulativeRediffActivatesLive",
            "TestDeltaFencedOnOlderFullRefusesLive",
            "TestChainedDeltaWithDrainedBaseFailsClosedLive",
        ),
        "go/internal/storage/postgres/deltaunion/projection_live_test.go": (
            "TestDeltaGenerationProjectsOverUnionBaseLive",
        ),
        "go/internal/storage/postgres/deltaunion/union_live_test.go": (
            "TestFactStoreListFactsDeltaUnionLive",
            "TestFactStoreListFactsDeltaBaseMissingLive",
            "TestFactStoreReadDeltaUnionActiveLive",
            "TestFactStoreListFactsPrunedBaseRefusesLive",
        ),
    },
}

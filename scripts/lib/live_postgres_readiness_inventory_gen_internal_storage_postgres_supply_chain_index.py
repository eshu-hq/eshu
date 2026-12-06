#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/supply/chain/index (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate-live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/supply/chain/index": {
        "go/internal/storage/postgres/supply/chain/index/concurrency_live_test.go": (
            "TestStage2B1ConcurrencyReplayZeroDeadlocksLive",
            "TestStage2B1KeySyncFencingRefusalOCIAndRealReopenLive",
            "TestStage2B1NoLostWakeInterleavingLive",
            "TestStage2B1BackfillAndCatalogIgnoreRetiredScopesLive",
            "TestStage2B1CutoverReadinessAndStarvationGuardsLive",
            "TestStage2B1PriorSignalActivatedAtGuardLive",
            "TestStage2B1RefusedDeltaScopeDoesNotStallBackfillLive",
            "TestStage2B1Phase1BackfillDoesNotMarkCutoverReadyBeforeAssetOwnedEvalLive",
        ),
        "go/internal/storage/postgres/supply/chain/index/cutover_bench_live_test.go": (
            "TestStage2B1CutoverThroughputAndExplainLive",
        ),
        "go/internal/storage/postgres/supply/chain/index/parity_live_test.go": (
            "TestStage2B1ExceptAllParityLive",
            "TestStage2B1NegativeAndLifecycleProofsLive",
        ),
    },
}

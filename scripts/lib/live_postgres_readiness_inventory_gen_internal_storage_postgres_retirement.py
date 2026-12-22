#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/retirement (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate-live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/retirement": {
        "go/internal/storage/postgres/retirement/store_live_test.go": (
            "TestClaimNextConcurrentDisjointLive",
            "TestClaimTakeoverRejectsStaleOwnerLive",
            "TestClaimSkipsUnfencedAndReadmittedLive",
            "TestPlanHashCASAndParkFailLive",
            "TestClaimNextScaledBacklogLatencyLive",
        ),
    },
}

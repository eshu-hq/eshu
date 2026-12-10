#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/freshness/aws (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate-live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/freshness/aws": {
        "go/internal/storage/postgres/freshness/aws/defer_live_test.go": (
            "TestAWSFreshnessStoreDeferredTriggerWaitsForNotBeforeLive",
            "TestAWSFreshnessStoreStaleHolderCannotDeferReapedClaimLive",
        ),
    },
}

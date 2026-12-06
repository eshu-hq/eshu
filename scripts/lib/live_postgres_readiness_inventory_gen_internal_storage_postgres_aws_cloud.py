#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/aws/cloud (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate-live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/aws/cloud": {
        "go/internal/storage/postgres/aws/cloud/store_live_test.go": (
            "TestMain",
            "TestECSTfstateStoreLiveRealParseAndSupersededGenerations",
            "TestAWSCloudStoreLiveScaledExplainAndLatency",
            "TestAWSCloudStoreLiveConcurrentContentionAndReads",
        ),
    },
}

#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/aws/drift (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate-live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/aws/drift": {
        "go/internal/storage/postgres/aws/drift/state_arn_differential_live_test.go": (
            "TestAWSCloudRuntimeDriftStateARNJoinMatchesReferenceLive",
        ),
        "go/internal/storage/postgres/aws/drift/state_arn_plan_live_test.go": (
            "TestAWSCloudRuntimeDriftStateARNJoinProbesARNIndexLive",
        ),
    },
}

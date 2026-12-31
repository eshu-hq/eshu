#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/cicd (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate/live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/cicd": {
        "go/internal/storage/postgres/cicd/run_watermark_guard_live_test.go": (
            "TestCICDRunWatermarkGuardAcrossGenerationsLive",
            "TestCICDRunWatermarkConcurrentGenerationsKeepTheNewestRunLive",
        ),
    },
}

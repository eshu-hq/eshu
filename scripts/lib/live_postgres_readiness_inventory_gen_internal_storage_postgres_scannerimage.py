#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/scannerimage (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate-live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/scannerimage": {
        "go/internal/storage/postgres/scannerimage/store_live_test.go": (
            "TestScannerImageWorkflowV1CoreStoreLive",
        ),
        "go/internal/storage/postgres/scannerimage/worker_producer_live_test.go": (
            "TestScannerImageProducerAndWorkerSplitPlaneLive",
        ),
    },
}

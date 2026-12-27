#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/collectorcursor (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate-live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/collectorcursor": {
        "go/internal/storage/postgres/collectorcursor/store_live_test.go": (
            "TestCollectorScopeCursorCheckBoundsLive",
            "TestCollectorScopeCursorExplainUsesPKIndexScanLive",
            "TestCollectorScopeCursorConcurrentCASRacesAndRollbackLive",
            "TestCollectorScopeCursorTouchUnchangedLive",
        ),
    },
}

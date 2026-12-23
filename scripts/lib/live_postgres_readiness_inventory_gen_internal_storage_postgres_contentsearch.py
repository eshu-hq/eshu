#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/contentsearch (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate-live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/contentsearch": {
        "go/internal/storage/postgres/contentsearch/finalizer_live_test.go": (
            "TestMain",
            "TestFinalizerPublishesDeferredIndexesReadyLive",
            "TestFinalizerIgnoresTerminalNonSucceededWorkItemsLive",
            "TestFinalizerConcurrentWithEnsureLive",
            "TestFinalizerTwoReplicasSingleBuildLive",
        ),
    },
}

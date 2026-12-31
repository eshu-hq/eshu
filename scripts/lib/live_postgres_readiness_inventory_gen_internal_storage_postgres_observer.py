#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/observer (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate/live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/observer": {
        "go/internal/storage/postgres/observer/corpus_fence_live_test.go": (
            "TestQueueObserverStoreCorpusFenceCountsRunOnPostgres",
        ),
        "go/internal/storage/postgres/observer/queue_source_live_test.go": (
            "TestQueueObserverStoreSourceQueriesRunOnPostgres",
        ),
        "go/internal/storage/postgres/observer/reducer_claimed_expired_live_test.go": (
            "TestReducerClaimedExpiredCountsLive",
        ),
    },
}

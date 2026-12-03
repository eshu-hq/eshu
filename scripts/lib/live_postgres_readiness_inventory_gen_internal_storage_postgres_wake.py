#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/wake (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate-live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/wake": {
        "go/internal/storage/postgres/wake/listener_live_test.go": (
            "TestWorkWakeListenerLiveCommitRollbackReconnectAndTeardown",
            "TestWorkWakeListenerLiveMultiChannelReducerDomainsCommitAndRollback",
        ),
    },
}

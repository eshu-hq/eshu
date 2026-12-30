#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/coordination (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate-live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/coordination": {
        "go/internal/storage/postgres/coordination/fact_key_foreign_key_drop_live_test.go": (
            "TestBootstrapDropsEveryFactRecordsForeignKeyLive",
            "TestFactKeyForeignKeyDropMigrationsAreDeadlockFreeLive",
        ),
    },
}

#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/retirement/store (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate/live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/retirement/store": {
        "go/internal/storage/postgres/retirement/store/census_live_test.go": (
            "TestRetirementPurgeCensus2eTablesLive",
            "TestRetirementCensusCascadeChildrenAreForeignKeyed",
            "TestRetirementConfigArtifactVersionRowIsRecreatedAtCommitLive",
        ),
        "go/internal/storage/postgres/retirement/store/purge_lockbusy_live_test.go": (
            "TestRetirementPurgeDeriveLockBusyLive",
            "TestPurgeDeriveLockBudgetRestoresLockTimeoutLive",
        ),
        "go/internal/storage/postgres/retirement/store/purge_requestbudget_live_test.go": (
            "TestRetirementPurgeRequestDeriveLockBudgetLive",
        ),
    },
}

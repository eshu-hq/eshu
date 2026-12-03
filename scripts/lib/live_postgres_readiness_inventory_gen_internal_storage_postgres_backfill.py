#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/backfill (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate-live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/backfill": {
        "go/internal/storage/postgres/backfill/argocd_scope_index_live_test.go": (
            "TestArgoCDManifestScopeIndexLiveProof",
        ),
        "go/internal/storage/postgres/backfill/bounded_pages_live_test.go": (
            "TestBackfillBoundsLiveProof",
        ),
        "go/internal/storage/postgres/backfill/memo_stall_live_test.go": (
            "TestBackfillMemoProbeAndAdvisoryLockStallLiveProof",
        ),
        "go/internal/storage/postgres/backfill/scoped_partitions_live_test.go": (
            "TestBackfillScopeKindFilterAndArgoCDConfigScopeLiveProof",
        ),
    },
}

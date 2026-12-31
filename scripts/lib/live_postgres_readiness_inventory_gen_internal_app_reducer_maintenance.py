#!/usr/bin/env python3
"""Readiness enrollment for ./internal/app/reducer/maintenance (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate/live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/app/reducer/maintenance": {
        "go/internal/app/reducer/maintenance/config_artifact_walker_live_test.go": (
            "TestConfigArtifactWalkerCycleLive",
            "TestConfigArtifactWalkerSkipsFailedRepositoriesLive",
        ),
        "go/internal/app/reducer/maintenance/package_manifest_backfill_live_test.go": (
            "TestPackageManifestBackfillOnlyOneCandidateOwnsPass",
            "TestPackageManifestBackfillDoesNotStarveSingleConnectionPool",
        ),
    },
}

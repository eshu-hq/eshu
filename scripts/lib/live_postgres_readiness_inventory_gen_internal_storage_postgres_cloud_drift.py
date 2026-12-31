#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/cloud/drift (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate/live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/cloud/drift": {
        "go/internal/storage/postgres/cloud/drift/overlay_tfstate_discovery_live_test.go": (
            "TestTerraformStateDiscoveryOverlayReadsLive",
        ),
        "go/internal/storage/postgres/cloud/drift/overlay_tfstate_live_test.go": (
            "TestTerraformDriftOverlayReadsLive",
            "TestTerraformDriftOverlayConfigRejectsStaleAnchor",
            "TestTerraformDriftOverlayConfigRejectsStaleFullAnchor",
            "TestAWSRuntimeDriftEvidenceOverlaidAnchorSeesBaseConfigLive",
        ),
    },
}

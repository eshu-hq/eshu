#!/usr/bin/env python3
"""Readiness enrollment for ./cmd/reducer (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate-live-postgres-readiness.py`.
"""

TABLE = {
    "./cmd/reducer": {
        "go/cmd/reducer/config_artifact_walker_live_test.go": (
            "TestConfigArtifactWalkerCycleLive",
            "TestConfigArtifactWalkerSkipsFailedRepositoriesLive",
        ),
        "go/cmd/reducer/infra_inventory_backfill_live_test.go": (
            "TestInfraInventoryBackfillRunnerRecordsTheMarkerLive",
        ),
        "go/cmd/reducer/package_manifest_backfill_live_test.go": (
            "TestPackageManifestBackfillOnlyOneCandidateOwnsPass",
            "TestPackageManifestBackfillDoesNotStarveSingleConnectionPool",
        ),
        "go/cmd/reducer/relationship_reference_key_backfill_live_test.go": (
            "TestRelationshipReferenceKeyBackfillLeadershipContentionAndDrainLive",
            "TestStartGeneralMaintenanceLoopsRunsRelationshipReferenceKeyBackfillLive",
        ),
        "go/cmd/reducer/security_alert_key_backfill_live_test.go": (
            "TestSecurityAlertKeyBackfillLeadershipContentionAndDrainLive",
            "TestStartGeneralMaintenanceLoopsRunsSecurityAlertKeyBackfillLive",
        ),
    },
}

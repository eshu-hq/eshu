#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/ownedpackage (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate/live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/ownedpackage": {
        "go/internal/storage/postgres/ownedpackage/resolver_live_test.go": (
            "TestResolveOwnedPackageNamesDifferentialLive",
            "TestResolveOwnedPackageNamesMatchesTheFeedLive",
            "TestResolveOwnedPackageNamesFindsEverySwiftURLNameLive",
            "TestResolveOwnedPackageNamesFollowsThePlannerRulesLive",
            "TestResolveOwnedPackageNamesChunksLongBatchesLive",
            "TestResolveOwnedPackageNamesSpanLive",
        ),
        "go/internal/storage/postgres/ownedpackage/target_slot_progress_interval_live_test.go": (
            "TestOwnedTargetSlotProgressSurvivesScanIntervalChangeLive",
        ),
        "go/internal/storage/postgres/ownedpackage/target_slot_progress_live_test.go": (
            "TestOwnedTargetSlotProgressLive",
            "TestOwnedTargetSlotProgressSurvivesPFlipLive",
        ),
        "go/internal/storage/postgres/ownedpackage/targets_alias_live_test.go": (
            "TestListOwnedPackageDependencyTargetsAliasesLive",
        ),
        "go/internal/storage/postgres/ownedpackage/targets_key_hash_live_test.go": (
            "TestListOwnedPackageDependencyTargetsReportsKeyHashLive",
            "TestListOwnedPackageDependencyTargetsDeltaOverlayLive",
        ),
        "go/internal/storage/postgres/ownedpackage/targets_slot_live_test.go": (
            "TestListOwnedPackageDependencyTargetsSlotCoverageLive",
            "TestListOwnedPackageDependencyTargetsSlotWindowStatsLive",
            "TestListOwnedPackageDependencyTargetsSlotDifferentialLive",
        ),
    },
}

#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/supply/advisory (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate/live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/supply/advisory": {
        "go/internal/storage/postgres/supply/advisory/known_exploited_fill_live_test.go": (
            "TestSupplyChainImpactSupportsKnownExploitedFillLive",
            "TestSupplyChainImpactWinnersKeyedTop1PreFillKEVPickLive",
        ),
        "go/internal/storage/postgres/supply/advisory/osv_delta_changed_names_live_test.go": (
            "TestListVulnerabilityChangedNamesLive",
            "TestListVulnerabilityChangedNamesMalformedWithdrawnRidesLive",
        ),
        "go/internal/storage/postgres/supply/advisory/osv_delta_replan_burst_live_test.go": (
            "TestOSVDeltaReplanBurstDrainsWithoutLossLive",
        ),
        "go/internal/storage/postgres/supply/advisory/osv_delta_replan_live_test.go": (
            "TestOSVDeltaReplanFoldingDifferentialLive",
        ),
        "go/internal/storage/postgres/supply/advisory/stored_names_live_test.go": (
            "TestListStoredAdvisoryPackageNamesReturnsDroppedNameLive",
            "TestListStoredAdvisoryPackageNamesChunksTheIDListLive",
        ),
    },
}

#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/supply/fanout (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate-live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/supply/fanout": {
        "go/internal/storage/postgres/supply/fanout/first_seen_11031_live_test.go": (
            "TestSupplyChainImpactFirstSeenStamp11031Live",
        ),
        "go/internal/storage/postgres/supply/fanout/supply_chain_impact_holder_10643_live_test.go": (
            "TestSupplyChainImpactSupportsHolderMassShortCircuitLive",
            "TestSupplyChainImpactSupportsHolderLooseIndexScanLive",
        ),
    },
}

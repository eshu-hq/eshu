#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/supply/evidence (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate-live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/supply/evidence": {
        "go/internal/storage/postgres/supply/evidence/advisory_groups_synthetic_seed_live_test.go": (
            "TestAdvisoryGroupsSyntheticSeedLive",
        ),
        "go/internal/storage/postgres/supply/evidence/supply_chain_impact_sbom_product_holders_live_test.go": (
            "TestFindSBOMProductHolderCandidatesAndReopenLive",
        ),
    },
}

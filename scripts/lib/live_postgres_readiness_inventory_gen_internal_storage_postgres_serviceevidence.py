#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/serviceevidence (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate/live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/serviceevidence": {
        "go/internal/storage/postgres/serviceevidence/ecs_binding_declaration_census_live_test.go": (
            "TestECSBindingCensusReadsActiveDeclarationsLive",
            "TestECSBindingCensusCeilingReportsIncompleteLive",
            "TestECSBindingCensusReadsFilteredClosureLive",
            "TestECSBindingCensusPlanIsIndexBackedLive",
            "TestECSBindingVetoThroughRealStoreLive",
            "TestECSBindingCensusEntityTypesMatchSQL",
        ),
    },
}

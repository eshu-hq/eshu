#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/facts/active (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate-live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/facts/active": {
        "go/internal/storage/postgres/facts/active/supply_chain_impact_cve_chunks_live_test.go": (
            "TestSupplyChainImpactCVEChunksMatchTheWholeStatementLive",
            "TestSupplyChainImpactCVEChunkPlansStayOnAnchorLive",
            "TestSupplyChainImpactCVEChunksShareOneCachedStatementLive",
            "TestSupplyChainImpactCVEChunkCostLive",
        ),
        "go/internal/storage/postgres/facts/active/supply_chain_impact_cve_chunks_walk_live_test.go": (
            "TestSupplyChainImpactCVEBoundStaysBelowTheWalkLive",
        ),
        "go/internal/storage/postgres/facts/active/supply_chain_impact_cve_stats_live_test.go": (
            "TestSupplyChainImpactCVEStatsHoldProbePastTheWalkLive",
            "TestSupplyChainImpactSecurityAlertCVEProbeBeforeAfterStatsLive",
        ),
        "go/internal/storage/postgres/facts/active/supply_chain_impact_evidence_live_test.go": (
            "TestSupplyChainImpactActiveEvidenceMatchesRetiredStatementLive",
            "TestSupplyChainImpactActiveEvidenceBufferBudgetLive",
            "TestSupplyChainImpactPackageBoundRebindsLive",
        ),
        "go/internal/storage/postgres/facts/active/supply_chain_impact_evidence_plan_live_test.go": (
            "TestSupplyChainImpactBranchPlansStayOnAnchorsLive",
            "TestSupplyChainImpactNewIndexInsertCostLive",
            "TestSupplyChainImpactUpstreamPlanHoldsAtEveryChunkSizeLive",
            "TestSupplyChainImpactUpstreamListReadsOnlySignalsLive",
        ),
        "go/internal/storage/postgres/facts/active/supply_chain_impact_upstream_nvd_widen_live_test.go": (
            "TestSupplyChainImpactUpstreamWidenedProbeHoldsNVDScaleLive",
        ),
    },
}

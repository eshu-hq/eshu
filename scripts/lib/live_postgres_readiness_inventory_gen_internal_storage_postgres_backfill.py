#!/usr/bin/env python3
"""Readiness enrollment for ./internal/storage/postgres/backfill (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate/live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/storage/postgres/backfill": {
        "go/internal/storage/postgres/backfill/bounded_pages_live_test.go": (
            "TestBackfillBoundsLiveProof",
            "TestBackfillPartitionStreamParityAndExplainLiveProof",
        ),
        "go/internal/storage/postgres/backfill/deferred_sidecar_live_test.go": (
            "TestDeferredScopedQueryLoadsStructuredSaltViaSidecarUnion",
            "TestDeferredScopedQueryLoadsStructuredArgoCDViaSidecarUnion",
        ),
        "go/internal/storage/postgres/backfill/deferred_structured_iac_live_test.go": (
            "TestDeferredScopedQueryLoadsStructuredCrossplaneAndCloudFormationViaSidecarUnion",
        ),
        "go/internal/storage/postgres/backfill/memo_stall_live_test.go": (
            "TestBackfillMemoProbeAndAdvisoryLockStallLiveProof",
        ),
        "go/internal/storage/postgres/backfill/repository_catalog_projection_live_test.go": (
            "TestLoadRepositoryCatalogProjectionMatchesWholePayloadDecode",
            "TestLoadRepositoryCatalogExcludesNonGitRepositoryFacts",
        ),
        "go/internal/storage/postgres/backfill/scoped_load_park_live_test.go": (
            "TestPerPartitionParkPublishesHealthySiblingsLive",
        ),
        "go/internal/storage/postgres/backfill/scoped_partition_keys_live_test.go": (
            "TestBackfillPartitionKeysSinglePassLiveProof",
            "TestLoadAnchorScopedRelationshipFactsKeyedBudgetSinglePassLiveProof",
        ),
        "go/internal/storage/postgres/backfill/scoped_partitions_live_test.go": (
            "TestBackfillScopeKindFilterAndArgoCDConfigScopeLiveProof",
        ),
        "go/internal/storage/postgres/backfill/tombstone_filter_live_test.go": (
            "TestBackfillOpenTombstoneSourceFilterLiveProof",
        ),
    },
}

#!/usr/bin/env python3
"""Readiness enrollment for ./internal/core/admin/mutation (generated, data only).

Do not edit by hand; regenerate with
`python3 scripts/generate-live-postgres-readiness.py`.
"""

TABLE = {
    "./internal/core/admin/mutation": {
        "go/internal/core/admin/mutation/acknowledge_live_test.go": (
            "TestCollectorFailuresAcknowledgeLeastPrivilegeLive",
        ),
        "go/internal/core/admin/mutation/audit_append_live_test.go": (
            "TestAuditAppendLeastPrivilegeLive",
        ),
        "go/internal/core/admin/mutation/backfill_live_test.go": (
            "TestBackfillLeastPrivilegeLive",
        ),
        "go/internal/core/admin/mutation/dead_letter_live_test.go": (
            "TestDeadLetterLeastPrivilegeLive",
        ),
        "go/internal/core/admin/mutation/nvd_baseline_trip_close_live_test.go": (
            "TestNVDBaselineTripCloseLeastPrivilegeLive",
        ),
        "go/internal/core/admin/mutation/probe_function_live_test.go": (
            "TestSchemaProbeFunctionRowLive",
        ),
        "go/internal/core/admin/mutation/probe_live_test.go": (
            "TestSchemaProbeLive",
        ),
        "go/internal/core/admin/mutation/reader_live_test.go": (
            "TestCollectorFailureReadLeastPrivilegeLive",
        ),
        "go/internal/core/admin/mutation/recover_generations_live_test.go": (
            "TestRecoverGenerationsLeastPrivilegeLive",
        ),
        "go/internal/core/admin/mutation/refinalize_live_test.go": (
            "TestRefinalizeLeastPrivilegeLive",
        ),
        "go/internal/core/admin/mutation/reindex_live_test.go": (
            "TestReindexLeastPrivilegeLive",
        ),
        "go/internal/core/admin/mutation/reopen_live_test.go": (
            "TestReopenLeastPrivilegeLive",
        ),
        "go/internal/core/admin/mutation/replay_flag_consumption_live_test.go": (
            "TestAdminReplayConsumesCrossScopeFlagLive",
        ),
        "go/internal/core/admin/mutation/replay_live_test.go": (
            "TestReplayLeastPrivilegeLive",
        ),
        "go/internal/core/admin/mutation/repository_retirements_live_test.go": (
            "TestRepositoryRetirementsLeastPrivilegeLive",
        ),
        "go/internal/core/admin/mutation/retire_unclaimed_live_test.go": (
            "TestWorkflowRetireUnclaimedLeastPrivilegeLive",
        ),
        "go/internal/core/admin/mutation/scope_retirements_live_test.go": (
            "TestScopeRetirementsLeastPrivilegeLive",
        ),
        "go/internal/core/admin/mutation/shapes_live_test.go": (
            "TestRelationShapesRegenerateLive",
        ),
        "go/internal/core/admin/mutation/skip_live_test.go": (
            "TestSkipLeastPrivilegeLive",
        ),
    },
}

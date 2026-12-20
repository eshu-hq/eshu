#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""disposable_query PR-path checks for scripts/lib/postgres_scheduled_contract.py.

Split from test-postgres-scheduled-contract.py by responsibility to keep both
files under the 500-line tooling cap.
"""

import json
import pathlib
import sys
import unittest

ROOT = pathlib.Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "scripts" / "lib"))

import postgres_scheduled_contract as CONTRACT  # noqa: E402


class PostgresScheduledDisposableQueryContractTests(unittest.TestCase):
    def test_cloud_and_iac_disposable_query_paths_enrolled_in_pr_paths(self) -> None:
        for target in (
            "go/internal/query/cloud_inventory_appsync_attributes.go",
            "go/internal/query/cloud_resource_explain_helpers_test.go",
            "go/internal/query/cloud_resource_forwarders.go",
            "go/internal/query/cloud_resource_list_store.go",
            "go/internal/query/cloud_resource_owner_backfill.go",
            "go/internal/query/cloud_resources.go",
            "go/internal/query/cloud_resources_params.go",
            "go/internal/query/cloud_runtime_drift_aggregate.go",
            "go/internal/query/cloud_runtime_drift_store.go",
            "go/internal/query/resource_enrichment_sql.go",
            "go/internal/query/resource_list_provider_page.go",
            "go/internal/query/resource_types.go",
            "go/internal/query/resource_types_catalog.go",
            "go/internal/query/resource_types_store.go",
            "go/internal/query/summary_origin_stamped.go",
            "go/internal/query/iac/inventory.go",
            "go/internal/query/iac/inventory_extended.go",
            "go/internal/query/iac/inventory_postgres.go",
            "go/internal/query/iac/inventory_summary_extended.go",
            "go/internal/query/iac/resources.go",
            "go/internal/query/iac/resources_scope.go",
            "go/internal/query/iac/search_admission.go",
        ):
            self.assertIn(target, CONTRACT.PR_PATHS)
            self.assertTrue((ROOT / target).is_file(), f"missing file: {target}")
        disposable_query = json.loads(
            (ROOT / "scripts" / "lib" / "postgres_scheduled_inventory.d" / "disposable_query.json").read_text(encoding="utf-8")
        )
        self.assertIn("go/internal/query/resource_list_stage_profile_live_test.go", disposable_query)
        self.assertTrue((ROOT / "go/internal/query/resource_list_stage_profile_live_test.go").is_file())
        self.assertIn("go/internal/query/resource_types_postgres_live_test.go", disposable_query)
        self.assertTrue((ROOT / "go/internal/query/resource_types_postgres_live_test.go").is_file())

    def test_winners_route_disposable_query_paths_enrolled_in_pr_paths(self) -> None:
        for target in (
            "go/internal/query/supply/chain/impact/findings.go",
            "go/internal/query/supply/chain/impact/findings_queries.go",
            "go/internal/query/supply/chain/impact/findings_supplement_queries.go",
            "go/internal/query/supply/chain/impact/findings_winners_parity_live_test.go",
            "go/internal/query/supply/chain/impact/jit_off.go",
        ):
            self.assertIn(target, CONTRACT.PR_PATHS)
            self.assertTrue((ROOT / target).is_file(), f"missing file: {target}")
        disposable_query = json.loads(
            (ROOT / "scripts" / "lib" / "postgres_scheduled_inventory.d" / "disposable_query.json").read_text(encoding="utf-8")
        )
        self.assertIn("go/internal/query/findings_winners_route_live_test.go", disposable_query)
        self.assertTrue((ROOT / "go/internal/query/findings_winners_route_live_test.go").is_file())

    def test_content_search_fastpath_paths_enrolled_in_pr_paths(self) -> None:
        for target in (
            "go/internal/query/content_reader_search_fastpath_live_test.go",
            "go/internal/query/content_reader_search_source_partial_live_test.go",
            "go/internal/query/content_reader_search_page.go",
            "go/internal/query/content_reader_search_snippets.go",
            "go/internal/query/contentread/content_handler.go",
            "go/internal/query/contentread/rank_walk.go",
            "go/internal/query/contentread/search_request.go",
            "go/internal/query/contentread/unscoped_search.go",
            "go/internal/query/querycontract/paged_content_searcher.go",
            "go/internal/query/search/unscoped/extension.go",
            "go/internal/query/search/unscoped/files.go",
            "go/internal/query/search/unscoped/files_fastpath.go",
            "go/internal/query/search/unscoped/shape.go",
            "go/internal/query/search/unscoped/walk.go",
        ):
            self.assertIn(target, CONTRACT.PR_PATHS)
            self.assertTrue((ROOT / target).is_file(), f"missing file: {target}")
        disposable_query = json.loads(
            (ROOT / "scripts" / "lib" / "postgres_scheduled_inventory.d" / "disposable_query.json").read_text(encoding="utf-8")
        )
        self.assertIn("go/internal/query/content_reader_search_source_partial_live_test.go", disposable_query)

    def test_collector_readiness_disposable_query_paths_enrolled_in_pr_paths(self) -> None:
        for target in (
            "go/internal/query/security/collector_readiness.go",
            "go/internal/storage/postgres/status/collectors/readiness.go",
        ):
            self.assertIn(target, CONTRACT.PR_PATHS)
            self.assertTrue((ROOT / target).is_file(), f"missing file: {target}")
        disposable_query = json.loads(
            (ROOT / "scripts" / "lib" / "postgres_scheduled_inventory.d" / "disposable_query.json").read_text(encoding="utf-8")
        )
        self.assertIn("go/internal/query/collector_readiness_live_test.go", disposable_query)
        self.assertTrue((ROOT / "go/internal/query/collector_readiness_live_test.go").is_file())

    def test_findings_coverage_disposable_query_paths_enrolled_in_pr_paths(self) -> None:
        workflow_spec = (ROOT / "specs" / "ci-pr-workflows.d" / "postgres-scheduled-live.yml").read_text(encoding="utf-8")
        for target in (
            "go/internal/query/security/findings_coverage.go",
            "go/internal/storage/postgres/security/coverage/classify.go",
            "go/internal/storage/postgres/security/coverage/store.go",
        ):
            self.assertIn(target, CONTRACT.PR_PATHS)
            self.assertIn(f"  - {target}\n", workflow_spec)
            self.assertTrue((ROOT / target).is_file(), f"missing file: {target}")
        disposable_query = json.loads(
            (ROOT / "scripts" / "lib" / "postgres_scheduled_inventory.d" / "disposable_query.json").read_text(encoding="utf-8")
        )
        self.assertIn("go/internal/query/findings_coverage_live_test.go", disposable_query)
        self.assertTrue((ROOT / "go/internal/query/findings_coverage_live_test.go").is_file())

    def test_partition_backfill_group_retired_after_531(self) -> None:
        # #12920 Wave 47B-1 retired the partitionbackfill package and its
        # scheduled group after migration 531 dropped the cutover scaffolding.
        self.assertNotIn("partition_backfill", CONTRACT.PACKAGES)
        self.assertNotIn("partition_backfill", CONTRACT.DSNS)
        self.assertNotIn("partition_backfill", CONTRACT.MIN_GROUP_COUNTS)
        self.assertFalse(
            (ROOT / "scripts/lib/postgres_scheduled_inventory.d/partition_backfill.json").exists()
        )
        self.assertFalse(any("partitionbackfill" in path for path in CONTRACT.PR_PATHS))


if __name__ == "__main__":
    unittest.main()

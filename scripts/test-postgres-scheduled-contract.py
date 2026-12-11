#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Focused contract checks for scripts/lib/postgres_scheduled_contract.py."""

import json
import pathlib
import sys
import unittest

ROOT = pathlib.Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "scripts" / "lib"))

import postgres_scheduled_contract as CONTRACT  # noqa: E402


class PostgresScheduledContractTests(unittest.TestCase):
    def test_repository_freshness_sql_enrolled_in_pr_paths(self) -> None:
        target = "go/internal/storage/postgres/repository_freshness_sql.go"
        self.assertIn(target, CONTRACT.PR_PATHS)
        self.assertTrue((ROOT / target).is_file())

    def test_generation_retention_globs_enrolled_in_pr_paths(self) -> None:
        for pattern in (
            "go/internal/storage/postgres/generation_retention*.go",
            "go/internal/storage/postgres/retention/statements/*.go",
            "go/internal/storage/postgres/search/index/retention/*.go",
        ):
            self.assertIn(pattern, CONTRACT.PR_PATHS)
            self.assertTrue(list(ROOT.glob(pattern)), f"pattern matched no files: {pattern}")

    def test_aws_freshness_sources_enrolled_in_pr_paths(self) -> None:
        for pattern in (
            "go/internal/storage/postgres/freshness/aws/*.go",
            "go/internal/storage/postgres/status_aws_freshness.go",
        ):
            self.assertIn(pattern, CONTRACT.PR_PATHS)
            self.assertTrue(list(ROOT.glob(pattern)), f"pattern matched no files: {pattern}")

    def test_non_glob_pr_paths_exist_in_repository(self) -> None:
        missing = sorted(
            p for p in CONTRACT.PR_PATHS
            if "*" not in p and not (ROOT / p).exists()
        )
        self.assertEqual(missing, [])

    def test_supply_chain_index_group_and_contract_entries(self) -> None:
        self.assertEqual(
            CONTRACT.PACKAGES["supply_chain_index"],
            "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/chain/index",
        )
        self.assertEqual(CONTRACT.DSNS["supply_chain_index"], "ESHU_POSTGRES_DSN")
        self.assertEqual(
            CONTRACT.DATABASES["supply_chain_index"],
            "eshu_supply_chain_index_scheduled",
        )
        self.assertEqual(CONTRACT.MIN_GROUP_COUNTS["supply_chain_index"], (3, 11))
        self.assertIn("disposable_storage", CONTRACT.STORAGE_GROUPS)
        pattern = "go/internal/storage/postgres/supply/chain/index/*.go"
        self.assertIn(pattern, CONTRACT.PR_PATHS)
        self.assertTrue(list(ROOT.glob(pattern)), f"pattern matched no files: {pattern}")

    def test_search_index_retention_group_and_contract_entries(self) -> None:
        self.assertEqual(
            CONTRACT.PACKAGES["search_index_retention"],
            "github.com/eshu-hq/eshu/go/internal/storage/postgres/search/index/retention",
        )
        self.assertEqual(CONTRACT.DSNS["search_index_retention"], "ESHU_POSTGRES_DSN")
        self.assertEqual(
            CONTRACT.DATABASES["search_index_retention"],
            "eshu_search_index_retention_scheduled",
        )
        self.assertEqual(CONTRACT.MIN_GROUP_COUNTS["search_index_retention"], (1, 4))
        pattern = "go/internal/storage/postgres/search/index/retention/*.go"
        self.assertIn(pattern, CONTRACT.PR_PATHS)
        self.assertTrue(list(ROOT.glob(pattern)), f"pattern matched no files: {pattern}")

    def test_stage2b_backstop_and_targeted_pr_paths_enrolled(self) -> None:
        for path in (
            "go/internal/storage/postgres/relationship_backstop_store.go",
            "go/internal/storage/postgres/relationship_store_completion_wake.go",
        ):
            self.assertIn(path, CONTRACT.PR_PATHS)
            self.assertTrue((ROOT / path).is_file(), f"missing file: {path}")
        for pattern in (
            "go/internal/reducer/crossrepo/*.go",
            "go/internal/reducer/maintenance/backstop/*.go",
            "go/internal/storage/postgres/backfill/argocd_scope_index*.go",
            "go/internal/storage/postgres/backfill/targeted/*.go",
        ):
            self.assertIn(pattern, CONTRACT.PR_PATHS)
            self.assertTrue(list(ROOT.glob(pattern)), f"pattern matched no files: {pattern}")

    def test_aws_carry_forward_store_enrolled_in_pr_paths(self) -> None:
        # The carry live proofs run the store, the awscarry carrier they
        # import, and the shared harness files; a change to any of them must
        # wake the readiness group.
        for pattern in (
            "go/internal/storage/postgres/facts/carry/*.go",
            "go/internal/collector/extensionhost/awscarry/*.go",
            "go/internal/storage/postgres/transient_carry_*harness_test.go",
        ):
            self.assertIn(pattern, CONTRACT.PR_PATHS)
            self.assertTrue(list(ROOT.glob(pattern)), f"pattern matched no files: {pattern}")

    def test_aws_carry_forward_live_proofs_run_in_the_readiness_group(self) -> None:
        inventory = json.loads(
            (ROOT / "scripts/lib/postgres_scheduled_inventory.d/readiness.json").read_text(encoding="utf-8")
        )
        for name in (
            "transient_carry_expiry_live_test.go",
            "transient_carry_for_share_live_test.go",
            "transient_carry_live_test.go",
            "transient_carry_relationship_live_test.go",
        ):
            row = inventory[f"go/internal/storage/postgres/{name}"]
            self.assertEqual(row["group"], "readiness")
            self.assertTrue(row["tests"], f"no tests enrolled for {name}")

    def test_drift_repo_reopen_trigger_perf_live_helpers_enrolled_in_pr_paths(self) -> None:
        target = "go/internal/storage/postgres/drift_repo_reopen_trigger_perf_live_helpers_test.go"
        self.assertIn(target, CONTRACT.PR_PATHS)
        self.assertTrue((ROOT / target).is_file())

    def test_aws_freshness_deferred_trigger_proofs_run_in_the_readiness_group(self) -> None:
        # The contention proof's audit replay and stale-holder helpers and the
        # scale proof's plan matcher live outside the _live_test files; a change
        # to any of them alone must still wake the readiness group (#12470).
        for helper in (
            "go/internal/storage/postgres/deferred_trigger_contention_audit_helpers_test.go",
            "go/internal/storage/postgres/deferred_trigger_scale_plan_test.go",
            "go/internal/storage/postgres/deferred_trigger_stale_holder_test.go",
        ):
            self.assertIn(helper, CONTRACT.PR_PATHS)
            self.assertTrue((ROOT / helper).is_file(), f"missing file: {helper}")
        inventory = json.loads(
            (ROOT / "scripts/lib/postgres_scheduled_inventory.d/readiness.json").read_text(encoding="utf-8")
        )
        for name in (
            "deferred_trigger_contention_live_test.go",
            "deferred_trigger_scale_live_test.go",
        ):
            self.assertIn(f"go/internal/storage/postgres/{name}", inventory)

    def test_inventory_tfstate_origins_paths_enrolled_in_pr_paths(self) -> None:
        for target in (
            "go/internal/storage/postgres/aws_cloud_runtime_drift_evidence.go",
            "go/internal/storage/postgres/cloud_inventory_evidence_sql.go",
            "go/internal/storage/postgres/cloud_inventory_identity_decode.go",
            "go/internal/storage/postgres/inventory_tfstate_origins_live_helpers_test.go",
            "go/internal/storage/postgres/multi_cloud_runtime_drift_evidence_sql.go",
        ):
            self.assertIn(target, CONTRACT.PR_PATHS)
            self.assertTrue((ROOT / target).is_file(), f"missing file: {target}")

    def test_tfstate_backend_uid_paths_enrolled_in_pr_paths(self) -> None:
        target = "go/internal/storage/postgres/tfstate/backend_canonical.go"
        self.assertIn(target, CONTRACT.PR_PATHS)
        self.assertTrue((ROOT / target).is_file(), f"missing file: {target}")

    def test_tfstate_group_and_contract_entries(self) -> None:
        self.assertEqual(
            CONTRACT.PACKAGES["tfstate"],
            "github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate",
        )
        self.assertEqual(CONTRACT.DSNS["tfstate"], "ESHU_POSTGRES_DSN")
        self.assertEqual(
            CONTRACT.DATABASES["tfstate"],
            "eshu_tfstate_scheduled",
        )
        self.assertEqual(CONTRACT.MIN_GROUP_COUNTS["tfstate"], (2, 2))
        workflow_text = (ROOT / "specs" / "ci-pr-workflows.d" / "postgres-scheduled-live.yml").read_text(encoding="utf-8")
        for target in (
            "go/internal/storage/postgres/tfstate/cross_stack_lookup.go",
            "go/internal/storage/postgres/tfstate/cross_stack_lookup_helpers.go",
            "go/internal/storage/postgres/tfstate/cross_stack_lookup_live_test.go",
            "go/internal/storage/postgres/tfstate/cross_stack_lookup_producer_test.go",
            "go/internal/storage/postgres/tfstate/cross_stack_lookup_sql.go",
            "go/internal/storage/postgres/tfstate/cross_stack_remote_state.go",
            "go/internal/storage/postgres/tfstate/drift_evidence.go",
            "go/internal/storage/postgres/tfstate/drift_evidence_sql.go",
        ):
            self.assertIn(target, CONTRACT.PR_PATHS)
            self.assertIn(target, workflow_text)
            self.assertTrue((ROOT / target).is_file(), f"missing file: {target}")

    def test_aws_cloud_group_and_contract_entries(self) -> None:
        self.assertEqual(
            CONTRACT.PACKAGES["aws_cloud"],
            "github.com/eshu-hq/eshu/go/internal/storage/postgres/aws/cloud",
        )
        self.assertEqual(CONTRACT.DSNS["aws_cloud"], "ESHU_AWS_CLOUD_STORE_PROOF_DSN")
        self.assertEqual(
            CONTRACT.DATABASES["aws_cloud"],
            "eshu_aws_cloud_scheduled",
        )
        self.assertEqual(CONTRACT.MIN_GROUP_COUNTS["aws_cloud"], (1, 3))
        pattern = "go/internal/storage/postgres/aws/cloud/*.go"
        self.assertIn(pattern, CONTRACT.PR_PATHS)
        self.assertTrue(list(ROOT.glob(pattern)), f"pattern matched no files: {pattern}")

    def test_readiness_shape_a_and_workflow_control_paths_enrolled_in_pr_paths(self) -> None:
        for target in (
            "go/internal/query/supply/chain/impact/readiness_package_consumption_query.go",
            "go/internal/query/supply/chain/impact/readiness_postgres_query.go",
            "go/internal/query/supply/chain/impact/readiness_postgres_query_source.go",
            "go/internal/query/supply/chain/impact/readiness_postgres_query_source_scantier.go",
            "go/internal/storage/postgres/workflow_control_schema_sql.go",
        ):
            self.assertIn(target, CONTRACT.PR_PATHS)
            self.assertTrue((ROOT / target).is_file(), f"missing file: {target}")

    def test_delta_union_admin_env_enrolled_in_disposable_storage(self) -> None:
        """Keep the delta-union proof on the existing disposable storage leg."""
        prefixes = CONTRACT.ADMIN_ENVS["disposable_storage"]
        self.assertIn("ESHU_TEST_DELTA_UNION_POSTGRES", prefixes)
        expanded = {f"{prefix}_DSN" for prefix in prefixes} | {
            f"{prefix}_DISPOSABLE" for prefix in prefixes
        }
        self.assertIn("ESHU_TEST_DELTA_UNION_POSTGRES_DSN", expanded)
        self.assertIn("ESHU_TEST_DELTA_UNION_POSTGRES_DISPOSABLE", expanded)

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

    def test_clouddns_group_and_contract_entries(self) -> None:
        self.assertEqual(
            CONTRACT.PACKAGES["clouddns"],
            "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/dns",
        )
        self.assertEqual(CONTRACT.DSNS["clouddns"], "ESHU_CLOUD_DNS_STORE_PROOF_DSN")
        self.assertEqual(
            CONTRACT.DATABASES["clouddns"],
            "eshu_clouddns_scheduled",
        )
        self.assertEqual(CONTRACT.MIN_GROUP_COUNTS["clouddns"], (1, 2))
        pattern = "go/internal/storage/postgres/cloud/dns/*.go"
        self.assertIn(pattern, CONTRACT.PR_PATHS)
        self.assertTrue(list(ROOT.glob(pattern)), f"pattern matched no files: {pattern}")

    def test_cloudflare_group_and_contract_entries(self) -> None:
        self.assertEqual(
            CONTRACT.PACKAGES["cloudflare"],
            "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudflare",
        )
        self.assertEqual(CONTRACT.DSNS["cloudflare"], "ESHU_CLOUDFLARE_STORE_PROOF_DSN")
        self.assertEqual(
            CONTRACT.DATABASES["cloudflare"],
            "eshu_cloudflare_scheduled",
        )
        self.assertEqual(CONTRACT.MIN_GROUP_COUNTS["cloudflare"], (1, 2))
        pattern = "go/internal/storage/postgres/cloudflare/*.go"
        self.assertIn(pattern, CONTRACT.PR_PATHS)
        self.assertTrue(list(ROOT.glob(pattern)), f"pattern matched no files: {pattern}")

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

    def test_terraform_catalog_group_and_contract_entries(self) -> None:
        self.assertEqual(
            CONTRACT.PACKAGES["terraform_catalog"],
            "github.com/eshu-hq/eshu/go/internal/storage/postgres/terraform/catalog",
        )
        self.assertEqual(CONTRACT.DSNS["terraform_catalog"], "ESHU_TERRAFORM_CATALOG_PROOF_DSN")
        self.assertEqual(
            CONTRACT.DATABASES["terraform_catalog"],
            "eshu_terraform_catalog_scheduled",
        )
        self.assertEqual(CONTRACT.MIN_GROUP_COUNTS["terraform_catalog"], (1, 3))
        pattern = "go/internal/storage/postgres/terraform/catalog/*.go"
        self.assertIn(pattern, CONTRACT.PR_PATHS)
        self.assertTrue(list(ROOT.glob(pattern)), f"pattern matched no files: {pattern}")

    def test_deploy_config_group_and_contract_entries(self) -> None:
        self.assertEqual(
            CONTRACT.PACKAGES["deploy_config"],
            "github.com/eshu-hq/eshu/go/internal/storage/postgres/deploy/config",
        )
        self.assertEqual(CONTRACT.DSNS["deploy_config"], "ESHU_POSTGRES_TEST_DSN")
        self.assertEqual(
            CONTRACT.DATABASES["deploy_config"],
            "eshu_deploy_config_scheduled",
        )
        self.assertEqual(CONTRACT.MIN_GROUP_COUNTS["deploy_config"], (1, 2))
        pattern = "go/internal/storage/postgres/deploy/config/*.go"
        self.assertIn(pattern, CONTRACT.PR_PATHS)
        self.assertTrue(list(ROOT.glob(pattern)), f"pattern matched no files: {pattern}")

    def test_kubernetes_objects_group_and_contract_entries(self) -> None:
        self.assertEqual(
            CONTRACT.PACKAGES["kubernetes_objects"],
            "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes",
        )
        self.assertEqual(
            CONTRACT.DSNS["kubernetes_objects"],
            "ESHU_KUBERNETES_LIVE_OBJECTS_STORE_PROOF_DSN",
        )
        self.assertEqual(
            CONTRACT.DATABASES["kubernetes_objects"],
            "eshu_kubernetes_objects_scheduled",
        )
        self.assertEqual(CONTRACT.MIN_GROUP_COUNTS["kubernetes_objects"], (1, 7))
        pattern = "go/internal/storage/postgres/kubernetes/*.go"
        self.assertIn(pattern, CONTRACT.PR_PATHS)
        self.assertTrue(list(ROOT.glob(pattern)), f"pattern matched no files: {pattern}")

    def test_observability_assets_group_and_contract_entries(self) -> None:
        self.assertEqual(
            CONTRACT.PACKAGES["observability_assets"],
            "github.com/eshu-hq/eshu/go/internal/storage/postgres/observabilityassets",
        )
        self.assertEqual(
            CONTRACT.DSNS["observability_assets"],
            "ESHU_OBSERVABILITY_ASSETS_STORE_PROOF_DSN",
        )
        self.assertEqual(
            CONTRACT.DATABASES["observability_assets"],
            "eshu_observability_assets_scheduled",
        )
        self.assertEqual(CONTRACT.MIN_GROUP_COUNTS["observability_assets"], (1, 3))
        pattern = "go/internal/storage/postgres/observabilityassets/*.go"
        self.assertIn(pattern, CONTRACT.PR_PATHS)
        self.assertTrue(list(ROOT.glob(pattern)), f"pattern matched no files: {pattern}")

    def test_pagerduty_entities_group_and_contract_entries(self) -> None:
        self.assertEqual(
            CONTRACT.PACKAGES["pagerduty_entities"],
            "github.com/eshu-hq/eshu/go/internal/storage/postgres/pagerdutyentities",
        )
        self.assertEqual(
            CONTRACT.DSNS["pagerduty_entities"],
            "ESHU_PAGERDUTY_ENTITIES_STORE_PROOF_DSN",
        )
        self.assertEqual(
            CONTRACT.DATABASES["pagerduty_entities"],
            "eshu_pagerduty_entities_scheduled",
        )
        self.assertEqual(CONTRACT.MIN_GROUP_COUNTS["pagerduty_entities"], (1, 2))
        pattern = "go/internal/storage/postgres/pagerdutyentities/*.go"
        self.assertIn(pattern, CONTRACT.PR_PATHS)
        self.assertTrue(list(ROOT.glob(pattern)), f"pattern matched no files: {pattern}")

    def test_cloud_posture_group_and_contract_entries(self) -> None:
        self.assertEqual(
            CONTRACT.PACKAGES["cloud_posture"],
            "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture",
        )
        self.assertEqual(
            CONTRACT.DSNS["cloud_posture"],
            "ESHU_CLOUD_POSTURE_STORE_PROOF_DSN",
        )
        self.assertEqual(
            CONTRACT.DATABASES["cloud_posture"],
            "eshu_cloud_posture_scheduled",
        )
        self.assertEqual(CONTRACT.MIN_GROUP_COUNTS["cloud_posture"], (1, 2))
        pattern = "go/internal/storage/postgres/cloudposture/*.go"
        self.assertIn(pattern, CONTRACT.PR_PATHS)
        self.assertTrue(list(ROOT.glob(pattern)), f"pattern matched no files: {pattern}")

    def test_coordinator_group_and_contract_entries(self) -> None:
        self.assertEqual(
            CONTRACT.PACKAGES["coordinator"],
            "github.com/eshu-hq/eshu/go/internal/coordinator",
        )
        self.assertNotIn("coordinator", CONTRACT.DSNS)
        self.assertEqual(
            CONTRACT.ADMIN_ENVS["coordinator"],
            ("ESHU_TEST_COORDINATOR_POSTGRES",),
        )
        self.assertEqual(CONTRACT.MIN_GROUP_COUNTS["coordinator"], (1, 2))
        for pattern in (
            "go/internal/coordinator/aws/freshness/*.go",
            "go/internal/coordinator/component/activation/*.go",
            "go/internal/coordinator/component_extension_service.go",
            "go/internal/coordinator/planner/aws/freshness/*.go",
            "go/internal/coordinator/planner/component/extension/*.go",
            "go/internal/coordinator/schedule/*.go",
            "go/internal/coordinator/scheduled_work.go",
            "go/internal/coordinator/service_aws_freshness.go",
            "go/internal/coordinator/service_aws_freshness_component.go",
            "go/internal/coordinator/service_maintenance.go",
            "go/internal/storage/postgres/workflow_control_open_targets.go",
            # Production dependencies of the two coordinator live proofs: the
            # run lookup and run insert (workflow_control.go), admission
            # (owned_target_slot_progress.go), inserted-scope and coordinator
            # state storage, and the service wiring and configuration.
            "go/internal/coordinator/component_activation_config.go",
            "go/internal/coordinator/config.go",
            "go/internal/coordinator/in_tree_schedulers.go",
            "go/internal/coordinator/owned_target_slot_progress.go",
            "go/internal/coordinator/service.go",
            "go/internal/storage/postgres/inserted_scopes.go",
            "go/internal/storage/postgres/workflow_control.go",
            "go/internal/storage/postgres/workflow_coordinator_state.go",
        ):
            self.assertIn(pattern, CONTRACT.PR_PATHS)
            self.assertTrue(list(ROOT.glob(pattern)), f"pattern matched no files: {pattern}")
        self.assertEqual(list(CONTRACT.PACKAGES)[-1], "coordinator")

    def test_ssmhost_group_and_contract_entries(self) -> None:
        self.assertEqual(
            CONTRACT.PACKAGES["ssmhost"],
            "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/ssmhost",
        )
        self.assertEqual(CONTRACT.DSNS["ssmhost"], "ESHU_SSM_HOST_STORE_PROOF_DSN")
        self.assertEqual(
            CONTRACT.DATABASES["ssmhost"],
            "eshu_ssmhost_scheduled",
        )
        self.assertEqual(CONTRACT.MIN_GROUP_COUNTS["ssmhost"], (1, 1))
        pattern = "go/internal/storage/postgres/facts/ssmhost/*.go"
        self.assertIn(pattern, CONTRACT.PR_PATHS)
        self.assertTrue(list(ROOT.glob(pattern)), f"pattern matched no files: {pattern}")

    def test_reducer_lock_session_group_and_contract_entries(self) -> None:
        group, source = "reducer_lock_session", "go/cmd/reducer/package_manifest_backfill.go"
        proof = "go/cmd/reducer/package_manifest_backfill_cancel_live_test.go"
        self.assertEqual(CONTRACT.PACKAGES[group], "github.com/eshu-hq/eshu/go/cmd/reducer")
        self.assertEqual(CONTRACT.ADMIN_ENVS[group], ("ESHU_TEST_REDUCER_LOCK_SESSION_POSTGRES",))
        self.assertEqual(CONTRACT.MIN_GROUP_COUNTS[group], (1, 1))
        fragment = ROOT / f"scripts/lib/postgres_scheduled_inventory.d/{group}.json"
        row = json.loads(fragment.read_text(encoding="utf-8"))[proof]
        self.assertEqual(row["tests"], ["TestLeaderSessionCancelKeepsAdvisoryUnlockLive"])
        # A pull request that changes the lock session or its proof runs it.
        self.assertIn(source, CONTRACT.PR_PATHS)
        spec = (ROOT / "specs/ci-pr-workflows.d/postgres-scheduled-live.yml").read_text(encoding="utf-8")
        for target in (source, proof):
            self.assertIn(f"  - {target}\n", spec)
            self.assertTrue((ROOT / target).is_file(), f"missing file: {target}")

    def test_aws_warning_readback_paths_enrolled_in_pr_paths(self) -> None:
        for target in (
            "go/internal/storage/postgres/generation_lifecycle.go",
            "go/internal/storage/postgres/generation_lifecycle_sql.go",
            "go/internal/storage/postgres/status_aws_cloud.go",
        ):
            self.assertIn(target, CONTRACT.PR_PATHS)
            self.assertTrue((ROOT / target).is_file(), f"missing file: {target}")
        readiness = json.loads(
            (ROOT / "scripts" / "lib" / "postgres_scheduled_inventory.d" / "readiness.json").read_text(encoding="utf-8")
        )
        self.assertIn("go/internal/storage/postgres/generation_warning_readback_live_test.go", readiness)
        self.assertTrue((ROOT / "go/internal/storage/postgres/generation_warning_readback_live_test.go").is_file())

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


if __name__ == "__main__":
    unittest.main()

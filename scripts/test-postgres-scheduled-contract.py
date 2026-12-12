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


def readiness_rows() -> dict[str, dict[str, object]]:
    """Return the enrolled rows of both readiness halves (#12599)."""
    rows: dict[str, dict[str, object]] = {}
    for group in CONTRACT.READINESS_GROUPS:
        path = ROOT / "scripts/lib/postgres_scheduled_inventory.d" / f"{group}.json"
        rows.update(json.loads(path.read_text(encoding="utf-8")))
    return rows


class PostgresScheduledContractTests(unittest.TestCase):
    def assert_enrolled_globs(self, *patterns: str) -> None:
        for pattern in patterns:
            self.assertIn(pattern, CONTRACT.PR_PATHS)
            self.assertTrue(list(ROOT.glob(pattern)), f"pattern matched no files: {pattern}")

    def test_repository_freshness_sql_enrolled_in_pr_paths(self) -> None:
        target = "go/internal/storage/postgres/repository_freshness_sql.go"
        self.assertIn(target, CONTRACT.PR_PATHS)
        self.assertTrue((ROOT / target).is_file())

    def test_generation_retention_globs_enrolled_in_pr_paths(self) -> None:
        self.assert_enrolled_globs(
            "go/internal/storage/postgres/generation_retention*.go",
            "go/internal/storage/postgres/retention/statements/*.go",
            "go/internal/storage/postgres/search/index/retention/*.go",
        )

    def test_aws_freshness_sources_enrolled_in_pr_paths(self) -> None:
        self.assert_enrolled_globs(
            "go/internal/storage/postgres/freshness/aws/*.go",
            "go/internal/storage/postgres/status_aws_freshness.go",
        )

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
        self.assert_enrolled_globs("go/internal/storage/postgres/supply/chain/index/*.go")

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
        self.assert_enrolled_globs("go/internal/storage/postgres/search/index/retention/*.go")

    def test_stage2b_backstop_and_targeted_pr_paths_enrolled(self) -> None:
        for path in (
            "go/internal/storage/postgres/relationship_backstop_store.go",
            "go/internal/storage/postgres/relationship_store_completion_wake.go",
        ):
            self.assertIn(path, CONTRACT.PR_PATHS)
            self.assertTrue((ROOT / path).is_file(), f"missing file: {path}")
        self.assert_enrolled_globs(
            "go/internal/reducer/crossrepo/*.go",
            "go/internal/reducer/maintenance/backstop/*.go",
            "go/internal/storage/postgres/backfill/argocd_scope_index*.go",
            "go/internal/storage/postgres/backfill/targeted/*.go",
        )

    def test_aws_carry_forward_store_enrolled_in_pr_paths(self) -> None:
        # The carry live proofs run the store, the awscarry carrier they
        # import, and the shared harness files; a change to any of them must
        # wake the readiness group.
        self.assert_enrolled_globs(
            "go/internal/storage/postgres/facts/carry/*.go",
            "go/internal/collector/extensionhost/awscarry/*.go",
            "go/internal/storage/postgres/transient_carry_*harness_test.go",
        )

    def test_aws_carry_forward_live_proofs_run_in_the_readiness_group(self) -> None:
        inventory = readiness_rows()
        for name in (
            "transient_carry_expiry_live_test.go",
            "transient_carry_for_share_live_test.go",
            "transient_carry_live_test.go",
            "transient_carry_posture_live_test.go",
            "transient_carry_relationship_live_test.go",
            "transient_carry_ssm_host_live_test.go",
        ):
            row = inventory[f"go/internal/storage/postgres/{name}"]
            self.assertIn(row["group"], CONTRACT.READINESS_GROUPS)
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
        inventory = readiness_rows()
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
        self.assert_enrolled_globs("go/internal/storage/postgres/aws/cloud/*.go")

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

    def test_secrets_iam_expansion_admin_env_enrolled_in_disposable_storage(self) -> None:
        """Keep the #12614 planner proof on the disposable storage leg."""
        prefixes = CONTRACT.ADMIN_ENVS["disposable_storage"]
        self.assertIn("ESHU_TEST_SECRETS_IAM_EXPANSION_POSTGRES", prefixes)
        expanded = {f"{prefix}_DSN" for prefix in prefixes} | {
            f"{prefix}_DISPOSABLE" for prefix in prefixes
        }
        self.assertIn("ESHU_TEST_SECRETS_IAM_EXPANSION_POSTGRES_DSN", expanded)
        self.assertIn("ESHU_TEST_SECRETS_IAM_EXPANSION_POSTGRES_DISPOSABLE", expanded)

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
        self.assert_enrolled_globs("go/internal/storage/postgres/cloud/dns/*.go")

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
        self.assert_enrolled_globs("go/internal/storage/postgres/cloudflare/*.go")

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
        self.assert_enrolled_globs("go/internal/storage/postgres/terraform/catalog/*.go")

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
        self.assert_enrolled_globs("go/internal/storage/postgres/deploy/config/*.go")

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
        self.assert_enrolled_globs("go/internal/storage/postgres/kubernetes/*.go")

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
        self.assert_enrolled_globs("go/internal/storage/postgres/observabilityassets/*.go")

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
        self.assert_enrolled_globs("go/internal/storage/postgres/pagerdutyentities/*.go")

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
        self.assert_enrolled_globs("go/internal/storage/postgres/cloudposture/*.go")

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
        self.assert_enrolled_globs("go/internal/storage/postgres/facts/ssmhost/*.go")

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

    def test_partition_lease_release_ordering_proof_runs_in_the_claim_group(self) -> None:
        # #12508: the release-ordering proof reads the claim group's DSN, so
        # the storage leg runs it instead of skipping it, and a pull request
        # that changes the lease SQL or the proof wakes the group.
        group, source = "claim", "go/internal/storage/postgres/shared_intents_lease.go"
        proof = "go/internal/storage/postgres/shared_projection_lease_release_queue_live_test.go"
        fragment = ROOT / f"scripts/lib/postgres_scheduled_inventory.d/{group}.json"
        row = json.loads(fragment.read_text(encoding="utf-8"))[proof]
        self.assertEqual(row["group"], group)
        self.assertEqual(
            row["tests"],
            [
                "TestReleasePartitionLeaseCommitHonorsCallerDeadlineAgainstPostgres",
                "TestReleasePartitionLeaseQueuesBehindBlockedClaimAgainstPostgres",
            ],
        )
        self.assertIn(f'os.Getenv("{CONTRACT.DSNS[group]}")', (ROOT / proof).read_text(encoding="utf-8"))
        self.assertIn(source, CONTRACT.PR_PATHS)
        spec = (ROOT / "specs/ci-pr-workflows.d/postgres-scheduled-live.yml").read_text(encoding="utf-8")
        for target in (source, proof):
            self.assertIn(f"  - {target}\n", spec)
            self.assertTrue((ROOT / target).is_file(), f"missing file: {target}")

    def test_partition_lease_proofs_run_in_the_claim_group(self) -> None:
        # #12568: the count-fence proof and the batch one-flush, mid-batch
        # error, cancel and simple_protocol fail-closed proofs read the claim
        # group's DSN, so the storage leg runs them instead of skipping them,
        # and a PR changing the lease SQL, batch adapter or a proof wakes it.
        group = "claim"
        sources = (
            "go/internal/storage/postgres/shared_intents_lease.go",
            "go/internal/storage/postgres/adapters_locked_write_batch.go",
            "go/internal/storage/postgres/instrumented_locked_write_batch.go",
        )
        proofs = {
            "go/internal/storage/postgres/shared_projection_lease_count_fence_live_test.go": [
                "TestClaimPartitionLeaseCountFenceAfterDomainLockAgainstPostgres",
            ],
            "go/internal/storage/postgres/shared_projection_lease_batch_live_test.go": [
                "TestPartitionLeaseBatchCancelDuringLockWaitAgainstPostgres",
                "TestPartitionLeaseBatchMidBatchErrorLeavesPoolCleanAgainstPostgres",
                "TestPartitionLeaseBatchSendsOneFlushAgainstPostgres",
            ],
            "go/internal/storage/postgres/shared_projection_lease_batch_exec_mode_live_test.go": [
                "TestPartitionLeaseBatchSimpleProtocolFailsClosedAgainstPostgres",
            ],
        }
        fragment = ROOT / f"scripts/lib/postgres_scheduled_inventory.d/{group}.json"
        rows = json.loads(fragment.read_text(encoding="utf-8"))
        spec = (ROOT / "specs/ci-pr-workflows.d/postgres-scheduled-live.yml").read_text(encoding="utf-8")
        for source in sources:
            self.assertIn(source, CONTRACT.PR_PATHS)
        for proof, tests in proofs.items():
            self.assertIn(proof, rows)
            self.assertEqual(rows[proof]["group"], group)
            self.assertEqual(rows[proof]["tests"], tests)
            self.assertIn(f'os.Getenv("{CONTRACT.DSNS[group]}")', (ROOT / proof).read_text(encoding="utf-8"))
        for target in (*sources, *proofs):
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
        readiness = readiness_rows()
        self.assertIn("go/internal/storage/postgres/generation_warning_readback_live_test.go", readiness)
        self.assertTrue((ROOT / "go/internal/storage/postgres/generation_warning_readback_live_test.go").is_file())

    def test_partition_lease_blocked_claim_expiry_proofs_run_in_the_claim_group(self) -> None:
        # #12585: both blocked-claim expiry proofs read the claim group's DSN,
        # not a variable no workflow sets, so the storage leg runs them and a
        # pull request that changes either file wakes the group.
        group = "claim"
        proof = "go/internal/storage/postgres/shared_projection_lease_blocked_claim_expiry_proof_test.go"
        fragment = ROOT / f"scripts/lib/postgres_scheduled_inventory.d/{group}.json"
        row = json.loads(fragment.read_text(encoding="utf-8"))[proof]
        self.assertEqual(row["group"], group)
        self.assertEqual(row["package"], CONTRACT.PACKAGES[group])
        self.assertEqual(row["tests"], [
            "TestClaimPartitionLeaseBlockedClaimKeepsFullTTLAgainstPostgres",
            "TestClaimPartitionLeaseBlockedClaimTakesExpiredRivalAgainstPostgres",
        ])
        source = (ROOT / proof).read_text(encoding="utf-8")
        self.assertEqual(source.count(f'os.Getenv("{CONTRACT.DSNS[group]}")'), 2)
        self.assertNotIn("ESHU_SHARED_PROJECTION_CLAIM_EXPIRY_PROOF_DSN", source)
        spec = (ROOT / "specs/ci-pr-workflows.d/postgres-scheduled-live.yml").read_text(encoding="utf-8")
        self.assertIn(f"  - {proof}\n", spec)

if __name__ == "__main__":
    unittest.main()

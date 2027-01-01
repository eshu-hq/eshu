#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Focused contract checks for scripts/lib/postgres_scheduled_contract.py."""

import json
import pathlib
import sys
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts" / "lib"))

import postgres_scheduled_contract as CONTRACT  # noqa: E402
import postgres_scheduled_preambles as PREAMBLES  # noqa: E402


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
        target = "go/internal/storage/postgres/freshness/repository_sql.go"
        self.assertIn(target, CONTRACT.PR_PATHS)
        self.assertTrue((ROOT / target).is_file())

    def test_generation_retention_globs_enrolled_in_pr_paths(self) -> None:
        self.assert_enrolled_globs(
            "go/internal/storage/postgres/generation_retention*.go",
            "go/internal/storage/postgres/retention/generation/*.go",
            "go/internal/storage/postgres/retention/statements/*.go",
            "go/internal/storage/postgres/search/index/retention/*.go",
        )

    def test_non_glob_pr_paths_exist_in_repository(self) -> None:
        missing = sorted(p for p in CONTRACT.PR_PATHS if "*" not in p and not (ROOT / p).exists())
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
            "go/internal/storage/postgres/relationship/backstop_store.go",
            "go/internal/storage/postgres/relationship/completion_wake.go",
        ):
            self.assertIn(path, CONTRACT.PR_PATHS)
            self.assertTrue((ROOT / path).is_file(), f"missing file: {path}")
        self.assert_enrolled_globs(
            "go/internal/reducer/workload/cross/repo/*.go",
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

    def test_readiness_live_helpers_enrolled_in_pr_paths(self) -> None:
        for target in ("go/internal/storage/postgres/cloud/drift/repo_reopen_trigger_perf_live_helpers_test.go",
                       "go/internal/storage/postgres/fact_records_stop_write_backfill_live_helpers_test.go"):
            self.assertIn(target, CONTRACT.PR_PATHS)
            self.assertTrue((ROOT / target).is_file(), target)

    def test_inventory_tfstate_origins_paths_enrolled_in_pr_paths(self) -> None:
        self.assert_enrolled_globs("go/internal/storage/postgres/aws/drift/*.go")
        for target in (
            "go/internal/storage/postgres/cloud/evidence/inventory_sql.go",
            "go/internal/storage/postgres/cloud/evidence/inventory_identity_decode.go",
            "go/internal/storage/postgres/cloud/evidence/inventory_tfstate_origins_live_helpers_test.go",
            "go/internal/storage/postgres/cloud/drift/multi_cloud_runtime_evidence_sql.go",
        ):
            self.assertIn(target, CONTRACT.PR_PATHS)
            self.assertTrue((ROOT / target).is_file(), f"missing file: {target}")

    def test_tfstate_backend_uid_paths_enrolled_in_pr_paths(self) -> None:
        target = "go/internal/storage/postgres/tfstate/backend_canonical.go"
        self.assertIn(target, CONTRACT.PR_PATHS)
        self.assertTrue((ROOT / target).is_file(), f"missing file: {target}")

    def test_tfstate_group_and_contract_entries(self) -> None:
        self.assertEqual(CONTRACT.PACKAGES["tfstate"], "github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate")
        self.assertEqual(CONTRACT.DSNS["tfstate"], "ESHU_POSTGRES_DSN")
        self.assertEqual(CONTRACT.DATABASES["tfstate"], "eshu_tfstate_scheduled")
        self.assertEqual(CONTRACT.MIN_GROUP_COUNTS["tfstate"], (2, 2))
        workflow_text = (ROOT / "specs" / "ci" / "pr-workflows.d" / "postgres-and-concurrency.yml").read_text(encoding="utf-8")
        for target in (
            "go/internal/storage/postgres/tfstate/cross_stack_lookup.go",
            "go/internal/storage/postgres/tfstate/cross_stack_lookup_helpers.go",
            "go/internal/storage/postgres/tfstate/cross_stack_lookup_live_test.go",
            "go/internal/storage/postgres/tfstate/cross_stack_lookup_producer_test.go",
            "go/internal/storage/postgres/tfstate/cross_stack_lookup_sql.go",
            "go/internal/storage/postgres/tfstate/cross_stack_remote_state.go",
            "go/internal/storage/postgres/tfstate/cross_stack_remote_state_context.go",
            "go/internal/storage/postgres/tfstate/cross_stack_remote_state_fallback.go",
            "go/internal/storage/postgres/tfstate/cross_stack_remote_state_select.go",
            "go/internal/storage/postgres/tfstate/drift_evidence.go",
            "go/internal/storage/postgres/tfstate/drift_evidence_sql.go",
        ):
            self.assertIn(target, CONTRACT.PR_PATHS)
            self.assertIn(target, workflow_text)
            self.assertTrue((ROOT / target).is_file(), f"missing file: {target}")

    # Isolated-database groups: (group, package path under go/internal/,
    # proof DSN env, MIN_GROUP_COUNTS). Each group's database is
    # eshu_<group>_scheduled and its package files are enrolled by glob.
    ISOLATED_DATABASE_GROUPS = (
        ("aws_cloud", "storage/postgres/aws/cloud",
         "ESHU_AWS_CLOUD_STORE_PROOF_DSN", (1, 3)),
        ("clouddns", "storage/postgres/cloud/dns",
         "ESHU_CLOUD_DNS_STORE_PROOF_DSN", (1, 2)),
        ("cloudflare", "storage/postgres/cloudflare",
         "ESHU_CLOUDFLARE_STORE_PROOF_DSN", (1, 2)),
        ("terraform_catalog", "storage/postgres/terraform/catalog",
         "ESHU_TERRAFORM_CATALOG_PROOF_DSN", (1, 2)),
        ("kubernetes_objects", "storage/postgres/kubernetes",
         "ESHU_KUBERNETES_LIVE_OBJECTS_STORE_PROOF_DSN", (1, 7)),
        ("observability_assets", "storage/postgres/observabilityassets",
         "ESHU_OBSERVABILITY_ASSETS_STORE_PROOF_DSN", (1, 3)),
        ("pagerduty_entities", "storage/postgres/pagerdutyentities",
         "ESHU_PAGERDUTY_ENTITIES_STORE_PROOF_DSN", (1, 2)),
        ("cloud_posture", "storage/postgres/cloudposture",
         "ESHU_CLOUD_POSTURE_STORE_PROOF_DSN", (1, 2)),
        ("supply_readmodel", "storage/postgres/supply/readmodel", "ESHU_SUPPLY_CHAIN_READ_MODELS_STORE_PROOF_DSN", (2, 5)),
        ("supply_fanout", "storage/postgres/supply/fanout", "ESHU_POSTGRES_DSN", (2, 3)),
        ("supply_evidence", "storage/postgres/supply/evidence", "ESHU_POSTGRES_DSN", (2, 7)),
        ("ssmhost", "storage/postgres/facts/ssmhost", "ESHU_SSM_HOST_STORE_PROOF_DSN", (1, 1)),
        ("retirement_claim", "storage/postgres/retirement", "ESHU_POSTGRES_DSN", (3, 8)),
    )

    def test_isolated_database_group_and_contract_entries(self) -> None:
        for group, package, dsn, counts in self.ISOLATED_DATABASE_GROUPS:
            with self.subTest(group=group):
                self.assertEqual(
                    CONTRACT.PACKAGES[group], f"github.com/eshu-hq/eshu/go/internal/{package}"
                )
                self.assertEqual(CONTRACT.DSNS[group], dsn)
                self.assertEqual(CONTRACT.DATABASES[group], f"eshu_{group}_scheduled")
                self.assertEqual(CONTRACT.MIN_GROUP_COUNTS[group], counts)
                self.assert_enrolled_globs(f"go/internal/{package}/*.go")

    def test_readiness_shape_a_and_workflow_control_paths_enrolled_in_pr_paths(self) -> None:
        for target in (
            "go/internal/storage/postgres/workflow/control/schema_sql.go",
        ):
            self.assertIn(target, CONTRACT.PR_PATHS)
            self.assertTrue((ROOT / target).is_file(), f"missing file: {target}")
        for glob in (
            "go/internal/storage/postgres/supply/advisory/*.go",
            "go/internal/storage/postgres/supply/impact/*.go",
            "go/internal/storage/postgres/supply/suppression/*.go",
        ):
            self.assert_enrolled_globs(glob)

    def test_disposable_storage_admin_envs(self) -> None:
        """Keep delta-union on disposable_deltaunion, secrets/IAM on trustchain, and workload probe on serviceevidence."""
        self.assertIn("ESHU_TEST_DELTA_UNION_POSTGRES", CONTRACT.ADMIN_ENVS["disposable_deltaunion"])
        self.assertIn("ESHU_TEST_SECRETS_IAM_EXPANSION_POSTGRES", CONTRACT.ADMIN_ENVS["trustchain"])
        self.assertIn("ESHU_TEST_WORKLOAD_PROBE_POSTGRES", CONTRACT.ADMIN_ENVS["serviceevidence"])

    def test_secrets_iam_scale_helpers_enrolled_in_pr_paths(self) -> None:
        """Keep the #12614 proofs triggering on the SQL they measure and their helpers.

        The scaled test file itself is enrolled through the
        disposable_storage inventory fragment and reuses the expansion
        admin env pair. The loader SQL, the anchor decoder and the three
        helper files carry no live test, so they must be named in
        PR_PATHS to stay in the frozen PR trigger.
        """
        for target in (
            "go/internal/storage/postgres/secret/trustchain/anchor_decode.go",
            "go/internal/storage/postgres/secret/trustchain/evidence_loader.go",
            "go/internal/storage/postgres/secret/trustchain/scale_explain_test.go",
            "go/internal/storage/postgres/secret/trustchain/scale_plan_test.go",
            "go/internal/storage/postgres/secret/trustchain/scale_seed_test.go",
        ):
            self.assertIn(target, CONTRACT.PR_PATHS)
            self.assertTrue((ROOT / target).is_file(), f"missing file: {target}")

    def test_coordinator_group_retired_with_in_tree_service(self) -> None:
        # #8875: the in-tree workflow-coordinator service and its only
        # scheduled live proof moved to the satellite, so the coordinator
        # group no longer exists in the scheduled contract. The surviving
        # pure planners under internal/coordinator remain PR trigger paths.
        self.assertNotIn("coordinator", CONTRACT.PACKAGES)
        self.assertNotIn("coordinator", CONTRACT.ADMIN_ENVS)
        self.assertNotIn("coordinator", CONTRACT.MIN_GROUP_COUNTS)
        self.assertNotIn("coordinator", CONTRACT.DSNS)
        self.assertFalse(
            (ROOT / "scripts/lib/postgres_scheduled_inventory.d/coordinator.json").exists()
        )
        for pattern in (
            "go/internal/runtime/freshness/aws/*.go",
            "go/internal/workflow/component/activation/*.go",
            "go/internal/workflow/component/extension/*.go",
            "go/internal/runtime/schedule/*.go",
            "go/internal/storage/postgres/workflow/control/inserted_scopes.go",
            "go/internal/storage/postgres/workflow/control/store.go",
            "go/internal/storage/postgres/workflow/control/open_targets.go",
            "go/internal/storage/postgres/workflow/control/coordinator_state.go",
        ):
            self.assertIn(pattern, CONTRACT.PR_PATHS)
            self.assertTrue(list(ROOT.glob(pattern)), f"pattern matched no files: {pattern}")

    def test_reducer_lock_session_group_and_contract_entries(self) -> None:
        group, source = "reducer_lock_session", "go/internal/app/reducer/maintenance/package_manifest_backfill.go"
        proof = "go/internal/app/reducer/maintenance/package_manifest_backfill_cancel_live_test.go"
        self.assertEqual(CONTRACT.PACKAGES[group], "github.com/eshu-hq/eshu/go/internal/app/reducer/maintenance")
        self.assertEqual(CONTRACT.ADMIN_ENVS[group], ("ESHU_TEST_REDUCER_LOCK_SESSION_POSTGRES",))
        self.assertEqual(CONTRACT.MIN_GROUP_COUNTS[group], (1, 1))
        fragment = ROOT / f"scripts/lib/postgres_scheduled_inventory.d/{group}.json"
        row = json.loads(fragment.read_text(encoding="utf-8"))[proof]
        self.assertEqual(row["tests"], ["TestLeaderSessionCancelKeepsAdvisoryUnlockLive"])
        # A pull request that changes the lock session or its proof runs it.
        self.assertIn(source, CONTRACT.PR_PATHS)
        spec = (ROOT / "specs/ci/pr-workflows.d/postgres-and-concurrency.yml").read_text(encoding="utf-8")
        for target in (source, proof):
            self.assertIn(f"  - {target}\n", spec)
            self.assertTrue((ROOT / target).is_file(), f"missing file: {target}")

    def test_partition_lease_release_ordering_proof_runs_in_the_claim_group(self) -> None:
        # #12508: the release-ordering proof reads the claim group's DSN, so
        # the storage leg runs it instead of skipping it, and a pull request
        # that changes the lease SQL or the proof wakes the group.
        group, source = "claim", "go/internal/storage/postgres/intents/lease.go"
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
        spec = (ROOT / "specs/ci/pr-workflows.d/postgres-and-concurrency.yml").read_text(encoding="utf-8")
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
            "go/internal/storage/postgres/intents/lease.go",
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
        spec = (ROOT / "specs/ci/pr-workflows.d/postgres-and-concurrency.yml").read_text(encoding="utf-8")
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
        self.assert_enrolled_globs("go/internal/storage/postgres/status/store/*.go")
        for target in ("go/internal/storage/postgres/status/store/generation_lifecycle.go", "go/internal/storage/postgres/status/store/generation_lifecycle_sql.go", "go/internal/storage/postgres/status/store/aws_cloud.go"):
            self.assertTrue((ROOT / target).is_file(), f"missing file: {target}")
        for target in ("go/internal/storage/postgres/liveness/generation_pair_facts.go", "go/internal/reducer/facts/load/loader.go", "go/internal/reducer/supplychain/core/scanner_analysis_load.go"):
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
        spec = (ROOT / "specs/ci/pr-workflows.d/postgres-and-concurrency.yml").read_text(encoding="utf-8")
        self.assertIn(f"  - {proof}\n", spec)

    def test_issue_12593_proof_files_run_in_their_scheduled_groups(self) -> None:
        # #12593: four DSN-gated storage proof files enrolled in readiness_c,
        # fanout, and claim with exact DSN env and helper PR_PATHS wiring.
        expected = {
            "go/internal/storage/postgres/facts/store/active_work_qa_shape_proof_test.go": (
                "readiness_facts_store", ["TestStatusActiveWorkSummaryQAShapePlan"]),
            "go/internal/storage/postgres/relationship_family_binary_proof_test.go": (
                "readiness_c", ["TestRelationshipFamilyRetainedFullBackfillBinaryProof"]),
            "go/internal/storage/postgres/ingestion/correlation_reopen_cost_proof_test.go": (
                "fanout_ingestion", ["TestCorrelationReopenPerDrainCostProof"]),
            "go/internal/storage/postgres/shared_projection_lease_heartbeat_proof_test.go": (
                "claim", [
                    "TestCodeCallProjectionRunnerReleasesIdleLeaseAgainstPostgres",
                    "TestProcessPartitionOnceHeartbeatKeepsLeaseAliveAgainstPostgres",
                    "TestProcessPartitionOnceReleasesLeaseRowAfterNormalCycleAgainstPostgres",
                ]),
        }
        spec = (ROOT / "specs/ci/pr-workflows.d/postgres-and-concurrency.yml").read_text(encoding="utf-8")
        readiness_action = (ROOT / ".github/actions/postgres-scheduled-readiness/action.yml").read_text(encoding="utf-8")
        storage_action = (ROOT / ".github/actions/postgres-scheduled-storage/action.yml").read_text(encoding="utf-8")
        for proof, (group, tests) in expected.items():
            with self.subTest(proof=proof):
                fragment = ROOT / f"scripts/lib/postgres_scheduled_inventory.d/{group}.json"
                row = json.loads(fragment.read_text(encoding="utf-8"))[proof]
                self.assertEqual(row["group"], group)
                self.assertEqual(row["package"], CONTRACT.PACKAGES[group])
                self.assertEqual(row["tests"], tests)
                self.assertTrue((ROOT / proof).is_file())
                self.assertIn(f"  - {proof}\n", spec)
        self.assertEqual(CONTRACT.DATABASES["readiness_c"], "ifa_relationship_family_proof")
        self.assertEqual(CONTRACT.MIN_GROUP_COUNTS["readiness_c"], (1, 1))
        # Wave 4B moved 2 ACK files / 5 tests to ack_family_facts_store.
        self.assertGreaterEqual(CONTRACT.MIN_GROUP_COUNTS["ack_family"], (15, 31))
        self.assertEqual(CONTRACT.MIN_GROUP_COUNTS["ack_family_reducer"], (2, 6))
        self.assertEqual(CONTRACT.MIN_GROUP_COUNTS["ack_family_facts_store"], (2, 5))
        ack_rows = json.loads((ROOT / "scripts/lib/postgres_scheduled_inventory.d/ack_family.json").read_text(encoding="utf-8"))
        ack_store_rows = json.loads((ROOT / "scripts/lib/postgres_scheduled_inventory.d/ack_family_facts_store.json").read_text(encoding="utf-8"))
        self.assertIn("TestAckProofSchemaCacheResetMatchesFreshBootstrapLive", ack_rows["go/internal/storage/postgres/container_image_identity_ack_capability_live_test.go"]["tests"])
        self.assertIn("go/internal/storage/postgres/alert_reconciliation_keyed_live_test.go", ack_rows)
        self.assertIn(f"  - go/internal/storage/postgres/alert_reconciliation_keyed_live_test.go\n", spec)
        proof = "go/internal/storage/postgres/facts/store/container_image_identity_support_snapshot_cutover_postgres_live_test.go"
        self.assertIn(proof, ack_store_rows)
        self.assertIn(f"  - {proof}\n", spec)
        for src in (
            "go/internal/storage/postgres/facts/store/active_reads.go",
            "go/internal/storage/postgres/facts/keys/security_alert_reconciliation.go",
            "go/internal/storage/postgres/facts/active/*.go",
            "go/internal/storage/postgres/facts/overlay/*.go",
            "go/internal/storage/postgres/identity/*.go",
        ):
            self.assertIn(src, CONTRACT.PR_PATHS)
            self.assertIn(f"  - {src}\n", spec)
        self.assert_enrolled_globs("go/internal/storage/postgres/facts/active/*.go")
        self.assert_enrolled_globs("go/internal/storage/postgres/facts/overlay/*.go")
        self.assert_enrolled_globs("go/internal/storage/postgres/identity/*.go")
        family_source = (ROOT / "go/internal/storage/postgres/relationship_family_odu_proof_helpers_test.go").read_text(encoding="utf-8")
        self.assertIn('relationshipFamilyProofDatabase    = "ifa_relationship_family_proof"', family_source)
        self.assertIn("ESHU_RELATIONSHIP_FAMILY_INDEX_PROOF_DSN: postgres://eshu:change-me@localhost:15432/ifa_relationship_family_proof?sslmode=disable", readiness_action)
        self.assertIn("ESHU_CORRELATION_REOPEN_COST_PROOF_DSN: postgres://eshu:change-me@localhost:15432/eshu_fanout_scheduled?sslmode=disable", storage_action)
        self.assertIn("ESHU_SHARED_PROJECTION_HEARTBEAT_PROOF_DSN: postgres://eshu:change-me@localhost:15432/eshu_claim_scheduled?sslmode=disable", storage_action)
        for helper in (
            "go/internal/storage/postgres/deferred_facts_hoist_compare_test.go",
            "go/internal/storage/postgres/ingestion/backfill_partition_integration_test.go",
            "go/internal/storage/postgres/ingestion/backfill_span_attributes_test.go",
            "go/internal/storage/postgres/ingestion/partition_memo_gate_reopen_integration_test.go",
            "go/internal/storage/postgres/queue/reducer/claim_bench_live_test.go",
            "go/internal/storage/postgres/queue/reducer/minimal_claim_schema_test.go",
            "go/internal/storage/postgres/relationship_family_binary_proof_helpers_test.go",
            "go/internal/storage/postgres/relationship_family_binary_proof_inputs_test.go",
            "go/internal/storage/postgres/relationship_family_binary_proof_manifest_test.go",
            "go/internal/storage/postgres/relationship_family_odu_proof_helpers_test.go",
            "go/internal/storage/postgres/facts/store/active_generation_index_bench_live_test.go",
            "go/internal/storage/postgres/status/store/status_active_work_plan_states_test.go",
            "go/internal/storage/postgres/status/store/status_active_work_plan_test.go",
            "go/internal/storage/postgres/testfixtures/deferred_partition.go",
        ):
            with self.subTest(helper=helper):
                self.assertIn(helper, CONTRACT.PR_PATHS)
                self.assertIn(f"  - {helper}\n", spec)

    def test_infra_inventory_min_group_counts(self) -> None:
        self.assertEqual(CONTRACT.MIN_GROUP_COUNTS["infra_inventory"], (17, 30))

    def test_group_preambles_reexport_and_pr_paths(self) -> None:
        self.assertIs(CONTRACT.GROUP_PREAMBLES, PREAMBLES.GROUP_PREAMBLES)
        for path in ("scripts/lib/postgres_scheduled_preambles.py", "scripts/tests/test-postgres-scheduled-preambles.py"):
            self.assertIn(path, CONTRACT.PR_PATHS)

    def test_issue_12364_supports_reader_pr_live_enrolled(self) -> None:
        proof = "go/internal/storage/postgres/impact_supports_reader_pr_live_test.go"
        row = json.loads((ROOT / "scripts/lib/postgres_scheduled_inventory.d/fanout.json").read_text(encoding="utf-8"))[proof]
        self.assertEqual(row["group"], "fanout")
        self.assertEqual(row["tests"], ["TestSecurityAlertReconciliationAndAdvisoryLoadersEqualFactReadsPRLive"])
        spec = (ROOT / "specs/ci/pr-workflows.d/postgres-and-concurrency.yml").read_text(encoding="utf-8")
        for target in ("go/internal/storage/postgres/facts/active/security_alert_reconciliation.go",
                       "go/internal/storage/postgres/code/valueflow/python_reachability_fold.go",
                       "go/internal/storage/postgres/supply/fanout/supports_page.go", proof):
            self.assertIn(target, CONTRACT.PR_PATHS)
            self.assertIn(f"  - {target}\n", spec)
            self.assertTrue((ROOT / target).is_file(), f"missing file: {target}")

    def test_search_group_package_and_pr_paths(self) -> None:
        self.assertEqual(
            CONTRACT.PACKAGES["search"],
            "github.com/eshu-hq/eshu/go/internal/storage/postgres/search",
        )
        spec = (ROOT / "specs/ci/pr-workflows.d/postgres-and-concurrency.yml").read_text(encoding="utf-8")
        for target in (
            "go/internal/storage/postgres/search/bm25_partition_live_test.go",
            "go/internal/storage/postgres/search/partition_live_test.go",
        ):
            self.assertIn(f"  - {target}\n", spec)
            self.assertTrue((ROOT / target).is_file(), f"missing file: {target}")

    def test_retirement_store_pr_path_enrolled(self) -> None:
        self.assertIn("go/internal/storage/postgres/retirement/store/*.go", CONTRACT.PR_PATHS)
        self.assert_enrolled_globs("go/internal/storage/postgres/supply/winners/*.go")

    def test_alert_reconciliation_readmodel_group_enrolled(self) -> None:
        self.assertIn("alert_reconciliation_readmodel", CONTRACT.READ_MODEL_PROOF_GROUPS)
        self.assertEqual(
            CONTRACT.PACKAGES["alert_reconciliation_readmodel"],
            "github.com/eshu-hq/eshu/go/internal/storage/postgres/security/alerts/reconciliation",
        )
        self.assertIn(
            "go/internal/storage/postgres/security/alerts/reconciliation/*.go",
            CONTRACT.PR_PATHS,
        )


if __name__ == "__main__":
    unittest.main()

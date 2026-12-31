#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Focused unit checks for scripts/lib/postgres_scheduled_workflow.py."""

import ast
import pathlib
import re
import sys
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts" / "lib"))

import postgres_scheduled_contract as CONTRACT  # noqa: E402
import postgres_scheduled_workflow as WORKFLOW  # noqa: E402
from postgres_scheduled_actions import expand_action  # noqa: E402

WORKFLOW_PATH = ROOT / ".github" / "workflows" / "live-postgres.yml"


class PostgresScheduledWorkflowTests(unittest.TestCase):
    def _setup_steps(self, text: str) -> list[str]:
        setup_job = WORKFLOW.job_blocks(text)["scheduled-setup"]
        return re.split(r"(?m)^      - name:", setup_job)

    def test_live_workflow_setup_steps_pass(self) -> None:
        WORKFLOW.verify_setup_steps(self._setup_steps(WORKFLOW_PATH.read_text()))

    def test_missing_contract_or_workflow_harness_fails_closed(self) -> None:
        base = WORKFLOW_PATH.read_text()
        for cmd in (
            "          python3 scripts/tests/test-postgres-scheduled-contract.py\n",
            "          python3 scripts/tests/test-postgres-scheduled-workflow.py\n",
        ):
            self.assertIn(cmd, base)
            mutated = base.replace(cmd, "", 1)
            with self.assertRaisesRegex(ValueError, "scheduled runner harness command missing or altered"):
                WORKFLOW.verify_setup_steps(self._setup_steps(mutated))

    def test_scheduled_bulk_enrolls_supply_chain_index_steps(self) -> None:
        bulk_steps = WORKFLOW.JOB_STEPS["scheduled-bulk"]
        self.assertIn("Create fresh supply_chain_index database", bulk_steps)
        self.assertIn("Run supply_chain_index proofs", bulk_steps)
        self.assertLess(
            bulk_steps.index("Create fresh supply_chain_index database"),
            bulk_steps.index("Run supply_chain_index proofs"),
        )
        self.assertLess(
            bulk_steps.index("Run supply_chain_index proofs"),
            bulk_steps.index("Upload bulk proof streams"),
        )

    def test_scheduled_bulk_enrolls_search_index_retention_steps(self) -> None:
        bulk_steps = WORKFLOW.JOB_STEPS["scheduled-bulk"]
        self.assertIn("Create fresh search_index_retention database", bulk_steps)
        self.assertIn("Run search_index_retention proofs", bulk_steps)
        self.assertLess(
            bulk_steps.index("Create fresh search_index_retention database"),
            bulk_steps.index("Run search_index_retention proofs"),
        )
        self.assertLess(
            bulk_steps.index("Run search_index_retention proofs"),
            bulk_steps.index("Upload bulk proof streams"),
        )

    def test_scheduled_bulk_enrolls_retirement_claim_steps(self) -> None:
        bulk_steps = WORKFLOW.JOB_STEPS["scheduled-bulk"]
        self.assertIn("Create fresh retirement_claim database", bulk_steps)
        self.assertIn("Run retirement_claim proofs", bulk_steps)
        self.assertLess(
            bulk_steps.index("Create fresh retirement_claim database"),
            bulk_steps.index("Run retirement_claim proofs"),
        )
        self.assertLess(
            bulk_steps.index("Run retirement_claim proofs"),
            bulk_steps.index("Upload bulk proof streams"),
        )

    def test_scheduled_bulk_enrolls_aws_cloud_steps(self) -> None:
        bulk_steps = WORKFLOW.JOB_STEPS["scheduled-bulk"]
        self.assertIn("Create fresh aws_cloud database", bulk_steps)
        self.assertIn("Run aws_cloud proofs", bulk_steps)
        self.assertLess(
            bulk_steps.index("Create fresh aws_cloud database"),
            bulk_steps.index("Run aws_cloud proofs"),
        )
        self.assertLess(
            bulk_steps.index("Run aws_cloud proofs"),
            bulk_steps.index("Upload bulk proof streams"),
        )

    def test_scheduled_bulk_enrolls_clouddns_steps(self) -> None:
        bulk_steps = WORKFLOW.JOB_STEPS["scheduled-bulk"]
        self.assertIn("Create fresh clouddns database", bulk_steps)
        self.assertIn("Run clouddns proofs", bulk_steps)
        self.assertLess(
            bulk_steps.index("Create fresh clouddns database"),
            bulk_steps.index("Run clouddns proofs"),
        )
        self.assertLess(
            bulk_steps.index("Run clouddns proofs"),
            bulk_steps.index("Upload bulk proof streams"),
        )

    def test_scheduled_bulk_enrolls_cloudflare_steps(self) -> None:
        bulk_steps = WORKFLOW.JOB_STEPS["scheduled-bulk"]
        self.assertIn("Create fresh cloudflare database", bulk_steps)
        self.assertIn("Run cloudflare proofs", bulk_steps)
        self.assertLess(
            bulk_steps.index("Create fresh cloudflare database"),
            bulk_steps.index("Run cloudflare proofs"),
        )
        self.assertLess(
            bulk_steps.index("Run cloudflare proofs"),
            bulk_steps.index("Upload bulk proof streams"),
        )

    def test_scheduled_bulk_enrolls_tfstate_steps(self) -> None:
        bulk_steps = WORKFLOW.JOB_STEPS["scheduled-bulk"]
        self.assertIn("Create fresh tfstate database", bulk_steps)
        self.assertIn("Run tfstate proofs", bulk_steps)
        self.assertLess(
            bulk_steps.index("Create fresh tfstate database"),
            bulk_steps.index("Run tfstate proofs"),
        )
        self.assertLess(
            bulk_steps.index("Run tfstate proofs"),
            bulk_steps.index("Upload bulk proof streams"),
        )

    def test_scheduled_bulk_enrolls_terraform_catalog_steps(self) -> None:
        bulk_steps = WORKFLOW.JOB_STEPS["scheduled-bulk"]
        self.assertIn("Create fresh terraform_catalog database", bulk_steps)
        self.assertIn("Run terraform_catalog proofs", bulk_steps)
        self.assertLess(
            bulk_steps.index("Create fresh terraform_catalog database"),
            bulk_steps.index("Run terraform_catalog proofs"),
        )
        self.assertLess(
            bulk_steps.index("Run terraform_catalog proofs"),
            bulk_steps.index("Upload bulk proof streams"),
        )

    def test_scheduled_bulk_enrolls_kubernetes_objects_steps(self) -> None:
        bulk_steps = WORKFLOW.JOB_STEPS["scheduled-bulk"]
        self.assertLess(
            bulk_steps.index("Create fresh kubernetes_objects database"),
            bulk_steps.index("Run kubernetes_objects proofs"),
        )
        self.assertLess(
            bulk_steps.index("Run kubernetes_objects proofs"),
            bulk_steps.index("Upload bulk proof streams"),
        )

    def test_scheduled_bulk_enrolls_ssmhost_steps(self) -> None:
        bulk_steps = WORKFLOW.JOB_STEPS["scheduled-bulk"]
        self.assertIn("Create fresh ssmhost database", bulk_steps)
        self.assertIn("Run ssmhost proofs", bulk_steps)
        self.assertLess(
            bulk_steps.index("Create fresh ssmhost database"),
            bulk_steps.index("Run ssmhost proofs"),
        )
        self.assertLess(
            bulk_steps.index("Run ssmhost proofs"),
            bulk_steps.index("Upload bulk proof streams"),
        )

    def test_scheduled_bulk_enrolls_observability_assets_steps(self) -> None:
        bulk_steps = WORKFLOW.JOB_STEPS["scheduled-bulk"]
        self.assertIn("Create fresh observability_assets database", bulk_steps)
        self.assertIn("Run observability_assets proofs", bulk_steps)
        self.assertLess(
            bulk_steps.index("Create fresh observability_assets database"),
            bulk_steps.index("Run observability_assets proofs"),
        )
        self.assertLess(
            bulk_steps.index("Run observability_assets proofs"),
            bulk_steps.index("Upload bulk proof streams"),
        )

    def test_scheduled_bulk_enrolls_pagerduty_entities_steps(self) -> None:
        bulk_steps = WORKFLOW.JOB_STEPS["scheduled-bulk"]
        self.assertIn("Create fresh pagerduty_entities database", bulk_steps)
        self.assertIn("Run pagerduty_entities proofs", bulk_steps)
        self.assertLess(
            bulk_steps.index("Create fresh pagerduty_entities database"),
            bulk_steps.index("Run pagerduty_entities proofs"),
        )
        self.assertLess(
            bulk_steps.index("Run pagerduty_entities proofs"),
            bulk_steps.index("Upload bulk proof streams"),
        )

    def test_scheduled_bulk_enrolls_cloud_posture_steps(self) -> None:
        bulk_steps = WORKFLOW.JOB_STEPS["scheduled-bulk"]
        self.assertIn("Create fresh cloud_posture database", bulk_steps)
        self.assertIn("Run cloud_posture proofs", bulk_steps)
        self.assertLess(
            bulk_steps.index("Create fresh cloud_posture database"),
            bulk_steps.index("Run cloud_posture proofs"),
        )
        self.assertLess(
            bulk_steps.index("Run cloud_posture proofs"),
            bulk_steps.index("Upload bulk proof streams"),
        )

    def test_scheduled_bulk_enrolls_supply_readmodel_steps(self) -> None:
        bulk_steps = WORKFLOW.JOB_STEPS["scheduled-bulk"]
        self.assertLess(
            bulk_steps.index("Create fresh supply_readmodel database"),
            bulk_steps.index("Run supply_readmodel proofs"),
        )
        self.assertLess(
            bulk_steps.index("Run supply_readmodel proofs"),
            bulk_steps.index("Upload bulk proof streams"),
        )

    def test_scheduled_bulk_retires_coordinator_step(self) -> None:
        # #8875: the coordinator group retired with the in-tree service,
        # so the bulk leg runs no coordinator proof step.
        bulk_steps = WORKFLOW.JOB_STEPS["scheduled-bulk"]
        self.assertNotIn("Run coordinator proofs", bulk_steps)
        self.assertNotIn("Create fresh coordinator database", bulk_steps)
        self.assertLess(
            bulk_steps.index("Run cloud_posture proofs"),
            bulk_steps.index("Upload bulk proof streams"),
        )

    def test_aws_cloud_step_must_raise_the_receive_buffer_limit(self) -> None:
        # #12583: the aws_cloud latency proof fails under -race on a hosted
        # runner's default net.core.rmem_max, so the raise is part of the step.
        action = ROOT / ".github/actions/postgres-scheduled-bulk/action.yml"
        expanded = expand_action(WORKFLOW_PATH.read_text(), action.read_text(), "bulk")
        job = WORKFLOW.job_blocks(expanded)["scheduled-bulk"]
        step = next(
            part for part in re.split(r"(?m)^(?=      - name: )", job)
            if part.startswith("      - name: Run aws_cloud proofs\n")
        )
        raise_line = "          sudo sysctl -w net.core.rmem_max=4194304\n"
        self.assertIn(raise_line, step)

        def verify(text: str) -> None:
            WORKFLOW.verify_proof_step_exact(
                "aws_cloud", text, "./internal/storage/postgres/aws/cloud", "6m", "",
                CONTRACT.DSNS, CONTRACT.DATABASES, {},
            )

        verify(step)
        with self.assertRaisesRegex(ValueError, "command body for aws_cloud"):
            verify(step.replace(raise_line, ""))

    def _freshness_scale_proof_step(self) -> str:
        job = WORKFLOW.job_blocks(WORKFLOW_PATH.read_text())["scheduled-freshness-scale"]
        return next(
            part for part in re.split(r"(?m)^(?=      - name: )", job)
            if part.startswith("      - name: Run freshness scale proofs\n")
        )

    def _verify_freshness_scale(self, step: str) -> None:
        WORKFLOW.verify_proof_step_exact(
            "freshness_links_scale", step,
            "./internal/storage/postgres/freshness/links", "30m", "",
            CONTRACT.DSNS, CONTRACT.DATABASES, {},
        )

    def test_freshness_scale_concatenates_group_preamble(self) -> None:
        step = self._freshness_scale_proof_step()
        extra = "          sudo sysctl -w net.core.rmem_max=4194304"
        tuning = WORKFLOW.GROUP_PREAMBLES["freshness_links_scale"]
        anchor = tuning[-1] + "\n"
        with_extra = step.replace(anchor, anchor + extra + "\n", 1)
        original = WORKFLOW.GROUP_PREAMBLES
        try:
            WORKFLOW.GROUP_PREAMBLES = {
                **original, "freshness_links_scale": (*tuning, extra),
            }
            self._verify_freshness_scale(with_extra)
            with self.assertRaisesRegex(ValueError, "command body for freshness_links_scale"):
                self._verify_freshness_scale(step)
        finally:
            WORKFLOW.GROUP_PREAMBLES = original

    def test_freshness_scale_tuning_lines_are_required(self) -> None:
        # #13159: every WAL/autovacuum tuning line, the reload, and each
        # fail-closed SHOW assertion is part of the reviewed step. Independently
        # pin the Arbiter Decision 3 GUCs and forbidden durability flags so a
        # coupled preambles+workflow edit cannot silently drift.
        step = self._freshness_scale_proof_step()
        self._verify_freshness_scale(step)
        for name, set_val, show_val in (
            ("max_wal_size", "4GB", "4GB"),
            ("min_wal_size", "1GB", "1GB"),
            ("checkpoint_timeout", "1800s", "30min"),
            ("checkpoint_completion_target", "0.9", "0.9"),
            ("autovacuum", "off", "off"),
        ):
            self.assertIn(f"ALTER SYSTEM SET {name} = '{set_val}';", step)
            self.assertIn(f"SHOW {name}')\" = '{show_val}'", step)
        self.assertIn("SELECT pg_reload_conf();", step)
        for forbidden in ("fsync", "synchronous_commit", "full_page_writes"):
            self.assertNotIn(forbidden, step)
        tuning = WORKFLOW.GROUP_PREAMBLES["freshness_links_scale"]
        self.assertEqual(len(tuning), 11)
        for line in tuning:
            with self.subTest(line=line):
                self.assertEqual(step.count(line), 1)
                mutated = step.replace(line + "\n", "", 1)
                with self.assertRaisesRegex(ValueError, "command body for freshness_links_scale"):
                    self._verify_freshness_scale(mutated)

    def test_freshness_scale_tuning_runs_before_timing_build(self) -> None:
        # #13159: the tuning must run BEFORE the TestRetentionTimingP8
        # template build; moving it after the build fails closed.
        step = self._freshness_scale_proof_step()
        tuning = WORKFLOW.GROUP_PREAMBLES["freshness_links_scale"]
        block = "".join(line + "\n" for line in tuning)
        build = ("          ESHU_RETENTION_TIMING_MODE=build go test -race -count=1 "
                 "-timeout=10m ./internal/storage/postgres/freshness/links "
                 "-run '^TestRetentionTimingP8$'\n")
        self.assertEqual(step.count(block), 1)
        self.assertEqual(step.count(build), 1)
        self.assertLess(step.index(block), step.index(build))
        moved = step.replace(block, "", 1).replace(build, build + block, 1)
        with self.assertRaisesRegex(ValueError, "command body for freshness_links_scale"):
            self._verify_freshness_scale(moved)

    def test_freshness_scale_driver_drop_preamble_matches_workflow(self) -> None:
        # Pin the local scale driver's DROP DO block against the CI workflow
        # preamble so local and CI scale runs always measure the same store shape.
        driver_path = (
            ROOT / "go" / "internal" / "storage" / "postgres" / "freshness"
            / "links" / "testdata" / "7127-link-writer-scale.py"
        )
        tree = ast.parse(driver_path.read_text(encoding="utf-8"), filename=str(driver_path))
        driver_sql = None
        for node in tree.body:
            if isinstance(node, ast.Assign):
                for target in node.targets:
                    if isinstance(target, ast.Name) and target.id == "DROP_FACT_RECORDS_SECONDARY_INDEXES_AND_TRIGGERS_SQL":
                        driver_sql = ast.literal_eval(node.value)
        self.assertIsNotNone(driver_sql, "driver DROP SQL constant missing")
        drop_lines = [line for line in WORKFLOW.FRESHNESS_SCALE_PREAMBLE if "DO $do$" in line]
        self.assertEqual(len(drop_lines), 1, "expected exactly one DROP DO line in FRESHNESS_SCALE_PREAMBLE")
        match = re.search(r"-c '(DO \$do\$ .*? END \$do\$;)'", drop_lines[0])
        self.assertIsNotNone(match, "failed to extract DROP DO SQL from FRESHNESS_SCALE_PREAMBLE")
        def norm(s: str) -> str:
            return " ".join(s.split())
        self.assertEqual(norm(driver_sql), norm(match.group(1)))
        # Planted drift must fail the normalized equality check.
        self.assertNotEqual(norm(driver_sql.replace("DROP TRIGGER", "DROP INDEX", 1)), norm(match.group(1)))

    def test_partition_backfill_steps_retired_from_bulk_leg(self) -> None:
        steps = WORKFLOW.JOB_STEPS["scheduled-bulk"]
        self.assertNotIn("Create fresh partition_backfill database", steps)
        self.assertNotIn("Run partition_backfill proofs", steps)

    def test_scheduled_bulk_enrolls_supply_fanout_and_evidence_steps(self) -> None:
        bulk_steps = WORKFLOW.JOB_STEPS["scheduled-bulk"]
        for group in ("supply_fanout", "supply_evidence"):
            create = f"Create fresh {group} database"
            run = f"Run {group} proofs"
            self.assertIn(create, bulk_steps)
            self.assertIn(run, bulk_steps)
            self.assertLess(bulk_steps.index(create), bulk_steps.index(run))
            self.assertLess(bulk_steps.index(run), bulk_steps.index("Upload bulk proof streams"))

    def test_group_extra_envs_come_from_the_envs_module(self) -> None:
        import postgres_scheduled_envs as ENVS

        self.assertIs(WORKFLOW.GROUP_EXTRA_ENVS, ENVS.GROUP_EXTRA_ENVS)
        self.assertIn("supply_evidence", WORKFLOW.GROUP_EXTRA_ENVS)

    def test_scheduled_storage_and_readiness_enroll_claim_intents_and_generation_steps(self) -> None:
        storage_steps = WORKFLOW.JOB_STEPS["scheduled-storage"]
        self.assertIn("Create fresh claim intents database", storage_steps)
        self.assertIn("Run claim intents proofs", storage_steps)
        self.assertLess(
            storage_steps.index("Create fresh claim intents database"),
            storage_steps.index("Run claim intents proofs"),
        )
        self.assertLess(
            storage_steps.index("Run claim intents proofs"),
            storage_steps.index("Upload storage proof streams"),
        )
        readiness_steps = WORKFLOW.JOB_STEPS["scheduled-readiness"]
        for step in CONTRACT.GENERATION_READINESS_STEPS:
            self.assertIn(step, readiness_steps)
            self.assertLess(
                readiness_steps.index(step),
                readiness_steps.index("Upload readiness proof streams"),
            )

    def test_ingestion_split_steps_precede_artifact_uploads(self) -> None:
        storage_steps = WORKFLOW.JOB_STEPS["scheduled-storage"]
        for step in CONTRACT.INGESTION_STORAGE_STEPS:
            self.assertLess(storage_steps.index(step), storage_steps.index("Upload storage proof streams"))
        readiness_steps = WORKFLOW.JOB_STEPS["scheduled-readiness"]
        for step in ("Run readiness A ingestion proofs", "Run readiness B ingestion proofs"):
            self.assertLess(readiness_steps.index(step), readiness_steps.index("Upload readiness proof streams"))


class DeclarativeAuthWorkflowTests(unittest.TestCase):
    """The declarative_auth group retired with go/internal/auth/declarative."""

    def test_declarative_auth_steps_retired_from_bulk_leg(self) -> None:
        steps = WORKFLOW.JOB_STEPS["scheduled-bulk"]
        self.assertNotIn("Create fresh declarative_auth database", steps)
        self.assertNotIn("Run declarative_auth proofs", steps)

    def test_scheduled_storage_enrolls_trustchain_steps(self) -> None:
        storage_steps = WORKFLOW.JOB_STEPS["scheduled-storage"]
        self.assertIn("Run trustchain proofs", storage_steps)
        self.assertLess(
            storage_steps.index("Run disposable storage proofs"),
            storage_steps.index("Run trustchain proofs"),
        )
        self.assertLess(
            storage_steps.index("Run trustchain proofs"),
            storage_steps.index("Upload storage proof streams"),
        )

    def test_verify_trigger_rejects_dropped_scheduled_filter_path(self) -> None:
        import postgres_scheduled_runner as RUNNER

        inv = RUNNER.load_inventory()
        wf_text = (ROOT / ".github/workflows/live-postgres.yml").read_text(encoding="utf-8")
        frag_text = (ROOT / "specs/ci/pr-workflows.d/live-postgres.yml").read_text(encoding="utf-8")
        WORKFLOW.verify_trigger(wf_text, inv, CONTRACT.PR_PATHS, frag_text)
        needle = "              - 'go/internal/storage/postgres/tfstate/cross_stack_remote_state_select.go'\n"
        self.assertIn(needle, wf_text)
        mutated = wf_text.replace(needle, "", 1)
        with self.assertRaisesRegex(ValueError, "changes\\.filters\\.scheduled"):
            WORKFLOW.verify_trigger(mutated, inv, CONTRACT.PR_PATHS, frag_text)


if __name__ == "__main__":
    unittest.main()

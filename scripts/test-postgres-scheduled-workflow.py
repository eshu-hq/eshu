#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Focused unit checks for scripts/lib/postgres_scheduled_workflow.py."""

import pathlib
import re
import sys
import unittest

ROOT = pathlib.Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "scripts" / "lib"))

import postgres_scheduled_contract as CONTRACT  # noqa: E402
import postgres_scheduled_workflow as WORKFLOW  # noqa: E402
from postgres_scheduled_actions import expand_action  # noqa: E402

WORKFLOW_PATH = ROOT / ".github" / "workflows" / "postgres-scheduled-live.yml"


class PostgresScheduledWorkflowTests(unittest.TestCase):
    def _setup_steps(self, text: str) -> list[str]:
        setup_job = WORKFLOW.job_blocks(text)["scheduled-setup"]
        return re.split(r"(?m)^      - name:", setup_job)

    def test_live_workflow_setup_steps_pass(self) -> None:
        WORKFLOW.verify_setup_steps(self._setup_steps(WORKFLOW_PATH.read_text()))

    def test_missing_contract_or_workflow_harness_fails_closed(self) -> None:
        base = WORKFLOW_PATH.read_text()
        for cmd in (
            "          python3 scripts/test-postgres-scheduled-contract.py\n",
            "          python3 scripts/test-postgres-scheduled-contract-disposable-query.py\n",
            "          python3 scripts/test-postgres-scheduled-workflow.py\n",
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

    def test_scheduled_bulk_enrolls_deploy_config_steps(self) -> None:
        bulk_steps = WORKFLOW.JOB_STEPS["scheduled-bulk"]
        self.assertIn("Create fresh deploy_config database", bulk_steps)
        self.assertIn("Run deploy_config proofs", bulk_steps)
        self.assertLess(
            bulk_steps.index("Create fresh deploy_config database"),
            bulk_steps.index("Run deploy_config proofs"),
        )
        self.assertLess(
            bulk_steps.index("Run deploy_config proofs"),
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

    def test_scheduled_bulk_enrolls_coordinator_step(self) -> None:
        bulk_steps = WORKFLOW.JOB_STEPS["scheduled-bulk"]
        self.assertIn("Run coordinator proofs", bulk_steps)
        self.assertNotIn("Create fresh coordinator database", bulk_steps)
        self.assertLess(
            bulk_steps.index("Run cloud_posture proofs"),
            bulk_steps.index("Run coordinator proofs"),
        )
        self.assertLess(
            bulk_steps.index("Run coordinator proofs"),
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

    def test_freshness_scale_concatenates_group_preamble(self) -> None:
        job = WORKFLOW.job_blocks(WORKFLOW_PATH.read_text())["scheduled-freshness-scale"]
        step = next(
            part for part in re.split(r"(?m)^(?=      - name: )", job)
            if part.startswith("      - name: Run freshness scale proofs\n")
        )
        extra = "          sudo sysctl -w net.core.rmem_max=4194304"
        anchor = "          test -z \"$proof_status\"\n"
        with_extra = step.replace(anchor, anchor + extra + "\n", 1)
        original = WORKFLOW.GROUP_PREAMBLES
        try:
            WORKFLOW.GROUP_PREAMBLES = {**original, "freshness_links_scale": (extra,)}
            WORKFLOW.verify_proof_step_exact(
                "freshness_links_scale", with_extra,
                "./internal/storage/postgres/freshness/links", "30m", "",
                CONTRACT.DSNS, CONTRACT.DATABASES, {},
            )
            with self.assertRaisesRegex(ValueError, "command body for freshness_links_scale"):
                WORKFLOW.verify_proof_step_exact(
                    "freshness_links_scale", step,
                    "./internal/storage/postgres/freshness/links", "30m", "",
                    CONTRACT.DSNS, CONTRACT.DATABASES, {},
                )
        finally:
            WORKFLOW.GROUP_PREAMBLES = original

    def test_partition_backfill_steps_retired_from_bulk_leg(self) -> None:
        steps = WORKFLOW.JOB_STEPS["scheduled-bulk"]
        self.assertNotIn("Create fresh partition_backfill database", steps)
        self.assertNotIn("Run partition_backfill proofs", steps)


class DeclarativeAuthWorkflowTests(unittest.TestCase):
    """The declarative_auth group runs in the bulk leg, DB created first."""

    def test_declarative_auth_steps_in_bulk_leg_create_before_run(self) -> None:
        steps = WORKFLOW.JOB_STEPS["scheduled-bulk"]
        create = "Create fresh declarative_auth database"
        run = "Run declarative_auth proofs"
        self.assertIn(create, steps)
        self.assertIn(run, steps)
        self.assertLess(steps.index(create), steps.index(run))


if __name__ == "__main__":
    unittest.main()

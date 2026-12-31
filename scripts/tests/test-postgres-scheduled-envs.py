#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Focused unit checks for scripts/lib/postgres_scheduled_envs.py."""

import pathlib
import sys
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts" / "lib"))

import postgres_scheduled_contract as CONTRACT  # noqa: E402
import postgres_scheduled_envs as ENVS  # noqa: E402
import postgres_scheduled_workflow as WORKFLOW  # noqa: E402


class PostgresScheduledEnvsTests(unittest.TestCase):
    def test_supply_evidence_group_pins_disposable(self) -> None:
        self.assertEqual(
            ENVS.GROUP_EXTRA_ENVS["supply_evidence"],
            (("ESHU_POSTGRES_DISPOSABLE", "'1'"),),
        )

    def test_fanout_group_pins_its_own_database(self) -> None:
        envs = dict(ENVS.GROUP_EXTRA_ENVS["fanout"])
        self.assertEqual(
            envs["ESHU_REDUCER_FAIRNESS_PROOF_DSN"],
            "postgres://eshu:change-me@localhost:15432/eshu_fanout_scheduled?sslmode=disable",
        )
        self.assertEqual(
            envs["ESHU_CORRELATION_REOPEN_COST_PROOF_DSN"],
            "postgres://eshu:change-me@localhost:15432/eshu_fanout_scheduled?sslmode=disable",
        )

    def test_supply_readmodel_group_and_read_model_groups_carry_proof_envs(self) -> None:
        self.assertEqual(
            ENVS.GROUP_EXTRA_ENVS["supply_readmodel"],
            (("ESHU_SUPPLY_CHAIN_READ_MODELS_STORE_PROOF_DISPOSABLE", "'1'"),),
        )
        for group, envs in CONTRACT.READ_MODEL_PROOF_ENVS.items():
            self.assertEqual(ENVS.GROUP_EXTRA_ENVS[group], envs)

    def test_workflow_reexports_the_same_mapping(self) -> None:
        self.assertIs(WORKFLOW.GROUP_EXTRA_ENVS, ENVS.GROUP_EXTRA_ENVS)

    def test_generation_readiness_and_claim_intents_groups_pin_expected_envs(self) -> None:
        for group in (
            "readiness_a_generation",
            "readiness_b_generation",
            "readiness_b_facts_impact",
            "readiness_b_supply_winners",
        ):
            envs = dict(ENVS.GROUP_EXTRA_ENVS[group])
            self.assertEqual(envs["ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE"], "'1'")
            self.assertIn(f"eshu_{group}_scheduled", envs["ESHU_POSTGRES_DSN"])
        claim_intents_envs = dict(ENVS.GROUP_EXTRA_ENVS["claim_intents"])
        self.assertEqual(claim_intents_envs["ESHU_POSTGRES_DISPOSABLE"], "'1'")
        self.assertIn("eshu_claim_intents_scheduled", claim_intents_envs["ESHU_POSTGRES_TEST_DSN"])

    def test_ingestion_split_groups_pin_expected_envs(self) -> None:
        self.assertEqual(CONTRACT.DSNS["liveness_ingestion"], "ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN")
        self.assertNotIn("liveness_ingestion", ENVS.GROUP_EXTRA_ENVS)
        fanout_envs = dict(ENVS.GROUP_EXTRA_ENVS["fanout_ingestion"])
        self.assertIn("eshu_fanout_ingestion_scheduled", fanout_envs["ESHU_CORRELATION_REOPEN_COST_PROOF_DSN"])
        for group in ("readiness_a_ingestion", "readiness_b_ingestion",
                      "readiness_a_ownedpackage", "readiness_a_relationship"):
            envs = dict(ENVS.GROUP_EXTRA_ENVS[group])
            self.assertEqual(envs["ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE"], "'1'")
            self.assertIn(f"eshu_{group}_scheduled", envs["ESHU_POSTGRES_DSN"])


if __name__ == "__main__":
    unittest.main()

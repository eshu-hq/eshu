#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Focused checks for scripts/lib/postgres_scheduled_workflow.py step order."""

import pathlib
import sys
import unittest

ROOT = pathlib.Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "scripts" / "lib"))

import postgres_scheduled_workflow as WORKFLOW  # noqa: E402


class PostgresScheduledWorkflowTests(unittest.TestCase):
    def test_declarative_auth_steps_in_bulk_leg_create_before_run(self) -> None:
        steps = WORKFLOW.JOB_STEPS["scheduled-bulk"]
        create = "Create fresh declarative_auth database"
        run = "Run declarative_auth proofs"
        self.assertIn(create, steps)
        self.assertIn(run, steps)
        self.assertLess(steps.index(create), steps.index(run))


if __name__ == "__main__":
    unittest.main()

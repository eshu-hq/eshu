#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Focused unit checks for scripts/lib/live_backend_test_targets.py."""

from __future__ import annotations

from pathlib import Path
import subprocess
import sys
import unittest

ROOT = Path(__file__).resolve().parent.parent.parent
SCRIPT = ROOT / "scripts/lib/live_backend_test_targets.py"
LEDGER = ROOT / "specs/live-tests.v1.yaml"


class LiveBackendTestTargetsTests(unittest.TestCase):
    """Pin Neo4j live answer-truth target expansion in live_backend_test_targets.py."""

    def test_expands_live_targets_with_neo4j_tag(self) -> None:
        self.assertIn('EXPECTED_CI_TAG = "live_neo4j_answer_truth"', SCRIPT.read_text(encoding="utf-8"))
        proc = subprocess.run(
            [sys.executable, str(SCRIPT), str(LEDGER), str(ROOT)],
            capture_output=True,
            text=True,
            check=False,
        )
        self.assertEqual(proc.returncode, 0, proc.stderr)
        lines = [line for line in proc.stdout.splitlines() if line.strip()]
        self.assertGreater(len(lines), 0)
        self.assertNotIn("live_nornicdb_answer_truth", proc.stdout)


if __name__ == "__main__":
    unittest.main()

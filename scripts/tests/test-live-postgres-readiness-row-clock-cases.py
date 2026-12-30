#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Focused unit runner and contract assertions for live_postgres_readiness_row_clock_cases.py."""

from __future__ import annotations

from pathlib import Path
import sys
import unittest

LIB = Path(__file__).parents[1] / "lib"
REPO_ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(LIB))

from live_postgres_readiness_row_clock_cases import (  # noqa: E402,F401
    GUARD,
    RowClockAdmissionTest,
)


class RowClockGuardTargetTest(unittest.TestCase):
    def test_guard_targets_existing_projector_test(self) -> None:
        pkg, test_name = GUARD.split("|", 1)
        rel_dir = REPO_ROOT / "go" / pkg.removeprefix("./")
        self.assertTrue(rel_dir.is_dir(), f"missing package dir {rel_dir}")
        matches = [
            p for p in rel_dir.glob("*_test.go")
            if f"func {test_name}(" in p.read_text(encoding="utf-8")
        ]
        self.assertTrue(matches, f"{test_name} not defined under {rel_dir}")


if __name__ == "__main__":
    unittest.main()

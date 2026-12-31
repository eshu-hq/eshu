#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Focused checks for scripts/lib/reducer_contention_split_cases.py.

The split cases build a TestCase bound to the events verifier; this file runs
the dropped-proof case that pins the TestGoFence alternative to its shard.
"""

import importlib.util
from pathlib import Path
import sys
import unittest


LIB = Path(__file__).parents[1] / "lib"


def load(name: str, register: bool = False):
    """Load one lib module by stem; register it so the verifier imports it."""
    path = LIB / f"{name}.py"
    spec = importlib.util.spec_from_file_location(path.stem, path)
    assert spec and spec.loader
    module = importlib.util.module_from_spec(spec)
    if register:
        sys.modules[spec.name] = module
    spec.loader.exec_module(module)
    return module


MODULE = load("reducer_contention_events", register=True)
TwoJobSplitTest = load("reducer_contention_split_cases").build(MODULE)


class SplitCasesDroppedProofTest(unittest.TestCase):
    """Dropping enrolled contention proofs from their shards must be refused."""

    def test_dropped_proof_case_passes_on_the_real_workflow(self) -> None:
        case = TwoJobSplitTest("test_a_proof_dropped_from_its_shard_is_refused")
        case.test_a_proof_dropped_from_its_shard_is_refused()

    def test_overlapping_shards_case_passes_on_the_real_workflow(self) -> None:
        case = TwoJobSplitTest("test_shards_must_not_overlap")
        case.test_shards_must_not_overlap()

    def test_missing_root_shard_env_case_passes(self) -> None:
        case = TwoJobSplitTest("test_root_shard_missing_supersession_env_is_refused")
        case.test_root_shard_missing_supersession_env_is_refused()

    def test_split_cases_pin_cross_scope_completion_cicd_recovery_proof(self) -> None:
        src = (LIB / "reducer_contention_split_cases.py").read_text(encoding="utf-8")
        self.assertIn("TestReducerContentionGate|TestUncoveredProjectionWritersLive", src)
        self.assertIn("TestCrossScopeCompletionCICDBoundedAndRecovery11966Live", src)
        self.assertIn("TestServiceMaterializationActiveIndexReplayConvergesLive", src)


if __name__ == "__main__":
    unittest.main()

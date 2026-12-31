#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Focused checks for scripts/lib/reducer_contention_shard_cases.py.

Runs the stale-alternative and empty-shard-inventory failure guards built by
reducer_contention_shard_cases against the live contention shard catalog.
"""

import importlib.util
from pathlib import Path
import sys
import unittest


LIB = Path(__file__).parents[1] / "lib"


def load(name: str, register: bool = False):
    """Load one lib module by stem; register it so dependent modules resolve it."""
    path = LIB / f"{name}.py"
    spec = importlib.util.spec_from_file_location(path.stem, path)
    assert spec and spec.loader
    module = importlib.util.module_from_spec(spec)
    if register:
        sys.modules[spec.name] = module
    spec.loader.exec_module(module)
    return module


SHARDS = load("reducer_contention_shards", register=True)
EVENTS = load("reducer_contention_events", register=True)
ShardPartitionTest = load("reducer_contention_shard_cases").build(EVENTS, SHARDS)


class ShardCasesFailClosedTest(unittest.TestCase):
    """Stale alternatives and zero-inventory shards must be refused fail-closed."""

    def test_stale_alternative_guard_passes(self) -> None:
        case = ShardPartitionTest("test_a_stale_alternative_is_refused")
        case.test_a_stale_alternative_is_refused()

    def test_empty_inventory_shard_guard_passes(self) -> None:
        case = ShardPartitionTest("test_a_shard_selecting_zero_inventory_tests_is_refused")
        case.test_a_shard_selecting_zero_inventory_tests_is_refused()

    def test_stale_extra_pattern_guard_passes(self) -> None:
        case = ShardPartitionTest("test_a_stale_extra_pattern_is_refused")
        case.test_a_stale_extra_pattern_is_refused()


if __name__ == "__main__":
    unittest.main()

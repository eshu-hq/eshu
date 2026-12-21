#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Focused unit checks for scripts/lib/live_postgres_readiness_gen_render.py."""

import pathlib
import sys
import unittest

ROOT = pathlib.Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "scripts" / "lib"))

import live_postgres_readiness_gen_render as RENDER  # noqa: E402


class LivePostgresReadinessGenRenderTests(unittest.TestCase):
    def test_postgres_shard_boundaries_sort_strictly(self) -> None:
        bounds = RENDER.SHARD_BOUNDARIES["./internal/storage/postgres"]
        self.assertEqual(bounds, sorted(bounds))
        self.assertEqual(len(set(bounds)), len(bounds))
        self.assertEqual(bounds[-1], "relationship")

    def test_postgres_shard_index_routes_postcommit_rewakes_and_relationship(self) -> None:
        pkg = "./internal/storage/postgres"
        self.assertEqual(
            RENDER.shard_index(pkg, "reducer_waiting_winners_park_race_live_test.go"),
            3,
        )
        self.assertEqual(
            RENDER.shard_index(pkg, "relationship_store_resolved_live_test.go"),
            4,
        )


if __name__ == "__main__":
    unittest.main()

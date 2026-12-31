#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Focused unit checks for scripts/lib/live_postgres_readiness_gen_fragments.py."""

import pathlib
import sys
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts" / "lib"))

import live_postgres_readiness_gen_fragments as FRAGMENTS  # noqa: E402


class LivePostgresReadinessGenFragmentsTests(unittest.TestCase):
    def test_boundaries_match_fragment_names_and_sort_strictly(self) -> None:
        self.assertEqual(len(FRAGMENTS.FRAGMENT_NAMES), len(FRAGMENTS.FRAGMENT_BOUNDARIES) + 1)
        self.assertEqual(list(FRAGMENTS.FRAGMENT_BOUNDARIES), sorted(FRAGMENTS.FRAGMENT_BOUNDARIES))
        self.assertEqual(len(set(FRAGMENTS.FRAGMENT_BOUNDARIES)), len(FRAGMENTS.FRAGMENT_BOUNDARIES))

    def test_part3_boundary_tracks_delta_active_enrollments(self) -> None:
        cut = "go/internal/storage/postgres/activation/recovery_live_test.go"
        self.assertEqual(FRAGMENTS.FRAGMENT_BOUNDARIES[1], cut)
        self.assertEqual(FRAGMENTS.fragment_index(cut), 2)
        self.assertEqual(
            FRAGMENTS.fragment_index(
                "go/internal/storage/postgres/changed_since_delta_active_live_test.go"
            ),
            2,
        )
        self.assertEqual(
            FRAGMENTS.fragment_index(
                "go/internal/storage/postgres/eshu_search_document_delta_live_test.go"
            ),
            3,
        )

    def test_part5_boundary_tracks_finalizer_enrollment(self) -> None:
        cut = "go/internal/storage/postgres/ingestion/unchanged_state_live_test.go"
        self.assertEqual(FRAGMENTS.FRAGMENT_BOUNDARIES[4], cut)
        self.assertEqual(FRAGMENTS.fragment_index(cut), 5)
        for path, want in (
            ("go/internal/storage/postgres/contentsearch/finalizer_live_test.go", 3),
            ("go/internal/storage/postgres/ingestion/unchanged_state_live_test.go", 5),
            ("go/internal/storage/postgres/kev_first_explain_live_test.go", 5),
            ("go/internal/storage/postgres/supply/advisory/known_exploited_fill_live_test.go", 8),
            ("go/internal/storage/postgres/lsn_fenced_standby_routing_live_test.go", 5),
            ("go/internal/storage/postgres/maintenance/requests_live_test.go", 5),
        ):
            self.assertEqual(FRAGMENTS.fragment_index(path), want, path)

    def test_part6_boundary_tracks_postcommit_rewake_enrollments(self) -> None:
        cut = "go/internal/storage/postgres/repository_retirements_go_evidence_contention_live_test.go"
        self.assertEqual(FRAGMENTS.FRAGMENT_BOUNDARIES[7], cut)
        self.assertEqual(FRAGMENTS.fragment_index(cut), 8)
        self.assertEqual(
            FRAGMENTS.fragment_index(
                "go/internal/storage/postgres/readiness/wait/reducer_waiting_winners_park_race_live_test.go"
            ),
            7,
        )

    def test_part7_boundary_tracks_promoted_authorized_loader_removal(self) -> None:
        cut = "go/internal/storage/postgres/supply/winners/supply_chain_impact_landing_distinct_total_cost_live_test.go"
        engaged = "go/internal/storage/postgres/supply/evidence/authorized_loader_engaged_live_test.go"
        self.assertEqual(FRAGMENTS.FRAGMENT_BOUNDARIES[-1], cut)
        self.assertNotIn(engaged, FRAGMENTS.FRAGMENT_BOUNDARIES)
        self.assertEqual(FRAGMENTS.fragment_index(cut), len(FRAGMENTS.FRAGMENT_BOUNDARIES))
        self.assertEqual(FRAGMENTS.fragment_index(engaged), len(FRAGMENTS.FRAGMENT_BOUNDARIES) - 1)

    def test_part2_boundary_and_all_boundaries_exist_without_retired_query_paths(self) -> None:
        cut = "go/internal/reducer/status/summary/contention_live_test.go"
        self.assertEqual(FRAGMENTS.FRAGMENT_BOUNDARIES[0], cut)
        self.assertEqual(FRAGMENTS.fragment_index(cut), 1)
        self.assertEqual(FRAGMENTS.fragment_index("go/cmd/bootstrap-index/bootstrap_live_test.go"), 0)
        for boundary in FRAGMENTS.FRAGMENT_BOUNDARIES:
            self.assertFalse(
                boundary.startswith("go/internal/query/"),
                f"retired go/internal/query/ path in FRAGMENT_BOUNDARIES: {boundary}",
            )
            self.assertTrue(
                (ROOT / boundary).is_file(),
                f"FRAGMENT_BOUNDARIES path missing on disk: {boundary}",
            )

    def test_content_and_retirement_store_boundaries_exist(self) -> None:
        for rel in (
            "go/internal/storage/postgres/content/guard_live_test.go",
            "go/internal/storage/postgres/retirement/store/purge_lockbusy_live_test.go",
        ):
            self.assertTrue((ROOT / rel).is_file(), f"missing readiness live test: {rel}")


if __name__ == "__main__":
    unittest.main()

#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Focused unit checks for scripts/lib/live_postgres_readiness_gen_scan.py."""

import pathlib
import sys
import unittest

ROOT = pathlib.Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "scripts" / "lib"))

import live_postgres_readiness_gen_scan as SCAN  # noqa: E402


class LivePostgresReadinessGenScanTests(unittest.TestCase):
    def test_required_helper_consumers_exclude_retired_query_paths(self) -> None:
        self.assertEqual(SCAN.REQUIRED_HELPER_CONSUMERS, {})
        for helper, consumers in SCAN.REQUIRED_HELPER_CONSUMERS.items():
            self.assertFalse(helper.startswith("go/internal/query/"), helper)
            self.assertTrue((ROOT / helper).is_file(), helper)
            for consumer in consumers:
                self.assertFalse(consumer.startswith("go/internal/query/"), consumer)
                self.assertTrue((ROOT / consumer).is_file(), consumer)

    def test_child_only_file_exists_outside_retired_query_package(self) -> None:
        self.assertFalse(SCAN.CHILD_ONLY_FILE.startswith("go/internal/query/"))
        self.assertTrue((ROOT / SCAN.CHILD_ONLY_FILE).is_file(), SCAN.CHILD_ONLY_FILE)

    def test_collect_on_repo_has_no_retired_query_enrollments(self) -> None:
        enrolled, bindings = SCAN.collect(ROOT)
        self.assertTrue(enrolled)
        self.assertEqual(bindings, {})
        for rel in enrolled:
            self.assertFalse(rel.startswith("go/internal/query/"), rel)

    def test_parse_marker_validates_helpers_and_env(self) -> None:
        source = (
            "package sample\n"
            "//eshu:readiness live-postgres-readiness\n"
            "//eshu:readiness:reason proof\n"
            "//eshu:readiness:env ESHU_POSTGRES_DSN\n"
            "//eshu:readiness:helper go/a_live_test.go\n"
            "func TestSampleLive(t *testing.T) {}\n"
        )
        marker = SCAN.parse_marker("go/sample_live_test.go", source)
        self.assertIsNotNone(marker)
        assert marker is not None
        self.assertEqual(marker["env"], ["ESHU_POSTGRES_DSN"])
        self.assertEqual(marker["helpers"], ["go/a_live_test.go"])
        dup_source = source + "//eshu:readiness:helper go/a_live_test.go\n"
        with self.assertRaisesRegex(ValueError, "duplicate helper"):
            SCAN.parse_marker("go/sample_live_test.go", dup_source)


if __name__ == "__main__":
    unittest.main()
